// Package land runs `wavego land`: it reads reviewed pull requests, fixes what the reviews ask, waits for CI
// and merges what may be merged (v1.4 SPEC, INTERFACES §5).
package land

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Shmeeshmee/wavego/internal/brief"
	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/landrule"
	"github.com/Shmeeshmee/wavego/internal/notify"
	"github.com/Shmeeshmee/wavego/internal/sched"
)

// Deps are what a land needs from the outside.
type Deps struct {
	Cfg        config.Config
	Repo       core.Repo
	Store      core.Store
	Queue      core.Queue
	Launcher   core.Launcher
	Forge      core.Forge
	Mem        core.MemProbe
	Clock      core.Clock
	Runner     core.Runner
	Out        io.Writer
	Interrupts <-chan sched.Interrupt
	// Check runs one local check command in dir as `wavego check` does, ending it after timeout (v1.8). The
	// command line sets it; tests pass a fake. Nil: no local checks.
	Check func(ctx context.Context, dir string, argv []string, timeout time.Duration) (ok bool, log string)
	// Docker stops the containers local check commands started in a land worktree. Nil: nothing is stopped.
	Docker core.Docker
	// Leaser puts a land's fix sessions and local checks under the machine's queue and its guard, kind
	// "land" (v2.0 SPEC §3). Nil: the fix sessions are queued through Queue's own calls, as before v2.0.
	Leaser core.Leaser
}

// Options are a land's choices from the command line.
type Options struct {
	PRs                  []int
	All, DryRun, NoMerge bool
	Max                  int
	Budget               float64
	Reviewed             bool   // the owner's say-so: no answer on GitHub counts as "reviewed" (v1.6 SPEC §9)
	Note                 string // the owner's note, given to every fix session (v2.16 SPEC N1)
}

// The seams of the packages a land is made of; tests replace them.
var (
	decide      = landrule.Decide
	order       = landrule.Order
	landBrief   = brief.Land
	landReplies = brief.LandReplies
	sendNotify  = notify.Send
	alive       = sched.Alive
)

// The land's timings.
var (
	ciPoll = 30 * time.Second // how often the checks of a pull request are read (SPEC §4)
	// mergeablePoll and mergeableWait: just before a merge, a pull request whose mergeability the forge has
	// not worked out yet is read again this often, for up to this long (v1.8 SPEC §3).
	mergeablePoll = 10 * time.Second
	mergeableWait = time.Minute
	admitPoll     = 2 * time.Second  // how often a queued lease asks again
	samplePeriod  = 5 * time.Second  // how often a session's memory is measured
	termGrace     = 10 * time.Second // SIGTERM to SIGKILL
)

// logTail is how much of a failing check's log a fix session is given.
const logTail = 16 << 10

// The defaults when the config gives none.
const (
	defaultMax     = 3
	defaultBackoff = 15 * time.Minute
)

// runner is one land.
type runner struct {
	d       Deps
	o       Options
	ctx     context.Context
	root    string
	me      string
	remote  string
	id      string
	project string
	run     core.Run
	max     int
	budget  float64
	log     *slog.Logger
	started time.Time

	prs       []core.PullRequest // in order
	dependsOn map[int]int
	open      []core.PullRequest // every open pull request, for stacks
	decisions map[int]landrule.Decision
	checks    map[int][]core.Check // the checks as read, for the dry run

	sem    chan struct{} // at most max sessions of this land at once
	emitMu sync.Mutex
	// mainMu serialises every git command the land runs in the main checkout (inMain): fetch, worktree
	// prune, add and remove, push and the reads among them. Two at once can race on .git/config.
	mainMu    sync.Mutex
	defOnce   sync.Once
	defBranch string // the repository's default branch, "" when unknown (defaultBranch)

	partialOnce sync.Once    // the one warning that GraphQL's review requests could not be read (copilot.go)
	askedOnce   sync.Once    // askedPRs is read from the run history once
	askedPRs    map[int]bool // the pull requests whose run requested Copilot's review

	mu         sync.Mutex
	draining   bool
	stopping   bool
	drainCh    chan struct{}
	stopCh     chan struct{}
	sessions   map[core.Session]bool // running sessions; true: stopped by the second interrupt
	budgetStop string
	pgLast     time.Time      // the guard's last stop request (v2.1 SPEC §3)
	results    map[int]string // verdict by pull request number
	mergedInto map[int]string // the base each pull request of this land was merged into
	doneCh     map[int]chan struct{}
	baseMu     map[string]*sync.Mutex // one merge at a time per base branch
}

// Run lands the chosen pull requests as a run with prefix "land" and returns its id.
func Run(ctx context.Context, d Deps, o Options) (runID string, err error) {
	if d.Clock == nil {
		d.Clock = core.RealClock{}
	}
	if d.Out == nil {
		d.Out = io.Discard
	}
	if d.Runner == nil {
		d.Runner = core.ExecRunner{}
	}
	r := &runner{d: d, o: o, ctx: ctx, log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		drainCh: make(chan struct{}), stopCh: make(chan struct{}), sessions: map[core.Session]bool{},
		results: map[int]string{}, mergedInto: map[int]string{}, doneCh: map[int]chan struct{}{}, decisions: map[int]landrule.Decision{},
		checks: map[int][]core.Check{}, baseMu: map[string]*sync.Mutex{}}
	note, err := brief.LandNote(o.Note)
	if err != nil {
		return "", core.UsageErr(fmt.Errorf("land: --note: %w", err))
	}
	r.o.Note = note
	if err := r.preflight(); err != nil {
		return "", err
	}
	if err := r.choose(); err != nil {
		return "", err
	}
	if len(r.prs) == 0 {
		fmt.Fprintln(d.Out, "land: no open pull request to land; name one with --pr, or take every one of yours with --all")
		return "", nil
	}
	r.read()
	if o.DryRun {
		r.dryRun()
		return "", nil
	}
	if err := r.create(); err != nil {
		return "", err
	}
	return r.id, r.loop()
}

// preflight checks what a land needs: a signed-in gh, a remote, the main checkout, no other land running.
func (r *runner) preflight() error {
	if r.d.Forge == nil || r.d.Repo == nil {
		return errors.New("land: no forge or repository; this is a bug in wavego")
	}
	me, err := r.d.Forge.Me()
	if err != nil {
		return core.UsageErr(fmt.Errorf("land: cannot ask GitHub who is signed in: %v; sign in with `gh auth login`", err))
	}
	r.me = me
	if !r.d.Repo.HasRemote() {
		return core.UsageErr(fmt.Errorf("land: the repository %s has no remote; land works on the pull requests of a remote", r.d.Repo.Root()))
	}
	main, err := r.d.Repo.IsMainCheckout()
	if err != nil {
		return core.UsageErr(err)
	}
	if !main {
		return core.UsageErr(fmt.Errorf("land: run it in the repository's main checkout, not in %s", r.d.Repo.Root()))
	}
	r.root = r.d.Repo.Root()
	r.remote = r.remoteName()
	if r.o.DryRun {
		return nil
	}
	if r.d.Store == nil || r.d.Queue == nil || r.d.Launcher == nil {
		return errors.New("land: no store, queue or launcher; this is a bug in wavego")
	}
	if run, ok, err := r.d.Store.Active(r.root, core.LandPrefix); err == nil && ok && running(run) {
		return core.UsageErr(fmt.Errorf("land: run %s is still landing pull requests of this repository; wait for it, or stop it with `wavego stop %s`",
			run.ID(), run.ID()))
	}
	return nil
}

// running reports whether a land run has not finished and its process lives.
func running(run core.Run) bool {
	events, err := run.Events()
	if err != nil {
		return false
	}
	if st := core.Fold(events); st.Status != core.RunRunning && st.Status != core.RunDraining {
		return false
	}
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Type == core.EvRunStarted {
			var d core.RunStartedData
			if events[i].Decode(&d) == nil {
				return alive(d.PID, events[i].Time)
			}
		}
	}
	return false
}

// remoteName returns the remote pull request branches are fetched from: origin, else the first.
func (r *runner) remoteName() string {
	var out string
	var code int
	err := r.inMain(func() (err error) {
		out, _, code, err = r.d.Runner.Run(r.ctx, r.root, "git", "remote")
		return err
	})
	if err != nil || code != 0 {
		return "origin"
	}
	names := strings.Fields(out)
	for _, n := range names {
		if n == "origin" {
			return n
		}
	}
	if len(names) > 0 {
		return names[0]
	}
	return "origin"
}

var pullNumber = regexp.MustCompile(`/pull/(\d+)`)

// choose picks the pull requests: --pr, --all (the signed-in user's), else those wavego opened for this
// repository, as its history records them. They are put in order: a base before what is stacked on it.
func (r *runner) choose() error {
	open, err := r.d.Forge.Open("")
	if err != nil {
		return fmt.Errorf("land: list the open pull requests: %w", err)
	}
	r.open = open
	var chosen []core.PullRequest
	switch {
	case len(r.o.PRs) > 0:
		seen := map[int]bool{}
		for _, n := range r.o.PRs {
			if seen[n] {
				continue
			}
			seen[n] = true
			pr, err := r.d.Forge.Get(n)
			if err != nil {
				return core.UsageErr(fmt.Errorf("land: pull request #%d: %v", n, err))
			}
			chosen = append(chosen, pr)
		}
	case r.o.All:
		for _, pr := range open {
			if pr.Author == r.me {
				chosen = append(chosen, pr)
			}
		}
	default:
		mine, err := r.recorded()
		if err != nil {
			return err
		}
		for _, pr := range open {
			if mine[pr.Number] {
				chosen = append(chosen, pr)
			}
		}
	}
	r.prs, r.dependsOn = order(chosen)
	if r.dependsOn == nil {
		r.dependsOn = map[int]int{}
	}
	return nil
}

// recorded returns the numbers of the pull requests wavego's history records for this repository.
func (r *runner) recorded() (map[int]bool, error) {
	out := map[int]bool{}
	if r.d.Store == nil {
		return out, nil
	}
	runs, err := r.d.Store.Runs(core.RunFilter{Repo: r.root})
	if err != nil {
		return nil, fmt.Errorf("land: read the run history: %w", err)
	}
	for _, s := range runs {
		if m := pullNumber.FindStringSubmatch(s.Outcome.PRURL); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil {
				out[n] = true
			}
		}
	}
	return out, nil
}

// read reads every chosen pull request and decides what to do with it.
func (r *runner) read() {
	for _, pr := range r.prs {
		r.decisions[pr.Number] = r.readOne(pr)
	}
}

// readOne reads one pull request's reviews, comments, checks and last push and decides.
func (r *runner) readOne(pr core.PullRequest) landrule.Decision {
	if pr.FromFork {
		return landrule.Decision{Action: landrule.Skip, Answer: landrule.AnswerNone, Reason: "a pull request from a fork is not landed"}
	}
	in := landrule.Input{PR: pr, Me: r.me, Reviewers: r.d.Cfg.Land.Reviewers, BotComments: r.d.Cfg.Land.BotComments,
		Reviewed: r.o.Reviewed}
	var errs []string
	var err error
	if in.Reviews, err = r.d.Forge.Reviews(pr.Number); err != nil {
		errs = append(errs, "reviews: "+err.Error())
	}
	if in.Comments, err = r.d.Forge.Comments(pr.Number); err != nil {
		errs = append(errs, "comments: "+err.Error())
	}
	if in.Checks, err = r.d.Forge.Checks(pr.Number); err != nil {
		errs = append(errs, "checks: "+err.Error())
	}
	r.checks[pr.Number] = in.Checks
	if in.LastPush, err = r.d.Forge.LastPush(pr.Number); err != nil {
		errs = append(errs, "last push: "+err.Error())
	}
	if len(errs) > 0 {
		return landrule.Decision{Action: landrule.Skip, Answer: landrule.AnswerNone,
			Reason: "could not read it: " + strings.Join(errs, "; ")}
	}
	return decide(in)
}

// stackedOn returns the open pull request whose head branch is pr's base, or 0.
func (r *runner) stackedOn(pr core.PullRequest) int {
	if n := r.dependsOn[pr.Number]; n != 0 {
		return n
	}
	for _, o := range r.open {
		if o.Number != pr.Number && o.Head == pr.Base && !o.FromFork {
			return o.Number
		}
	}
	return 0
}

// hasStacked reports whether an open pull request is stacked on pr.
func (r *runner) hasStacked(pr core.PullRequest) bool {
	for _, list := range [][]core.PullRequest{r.prs, r.open} {
		for _, o := range list {
			if o.Number != pr.Number && o.Base == pr.Head {
				return true
			}
		}
	}
	for _, dep := range r.dependsOn {
		if dep == pr.Number {
			return true
		}
	}
	return false
}

// pull returns the chosen pull request with number, as it was read.
func (r *runner) pull(number int) (core.PullRequest, bool) {
	for _, p := range r.prs {
		if p.Number == number {
			return p, true
		}
	}
	return core.PullRequest{}, false
}

// chosen reports whether number is one of this land's pull requests.
func (r *runner) chosen(number int) bool {
	for _, p := range r.prs {
		if p.Number == number {
			return true
		}
	}
	return false
}

// dryRun prints, per pull request, what was read and what would be done.
func (r *runner) dryRun() {
	w := r.d.Out
	fmt.Fprintf(w, "land (dry run): %d pull request(s) of %s, signed in as %s\n", len(r.prs), r.root, r.me)
	for _, pr := range r.prs {
		dec := r.decisions[pr.Number]
		fmt.Fprintf(w, "\n#%d %s (%s -> %s)\n", pr.Number, pr.Title, pr.Head, pr.Base)
		var failing []string
		for _, c := range dec.Failing {
			failing = append(failing, c.Name)
		}
		fmt.Fprintf(w, "  answer: %s\n", landrule.AnswerText(dec.Answer))
		read := fmt.Sprintf("  read: %d comment(s) to deal with", len(dec.Fix))
		if len(dec.Suggest) > 0 {
			read += fmt.Sprintf(", %d bot suggestion(s)", len(dec.Suggest))
		}
		if len(failing) > 0 {
			read += ", failing: " + strings.Join(failing, ", ")
		}
		if pr.Mergeable == core.MergeableConflict {
			read += ", conflicts with " + pr.Base
		}
		fmt.Fprintln(w, read)
		if dec.Reason != "" {
			fmt.Fprintf(w, "  reason: %s\n", dec.Reason)
		}
		if dep := r.stackedOn(pr); dep != 0 && dec.Action != landrule.Skip {
			if lower, ok := r.pull(dep); ok {
				fmt.Fprintf(w, "  stacked on #%d: waits for it, and is skipped if it is not merged; once it is, "+
					"re-pointed from %s to %s, brought up to date and CI awaited again\n", dep, pr.Base, lower.Base)
			} else {
				fmt.Fprintf(w, "  stacked on #%d, which is not in this land: would be skipped\n", dep)
			}
		} else if dec.Action != landrule.Skip {
			if line := r.dryBelow(pr); line != "" {
				fmt.Fprintf(w, "  %s\n", line)
			}
		}
		if line := r.dryBlocked(pr, dec); line != "" {
			fmt.Fprintf(w, "  %s\n", line)
		}
		if line := r.dryCopilot(pr, dec); line != "" {
			fmt.Fprintf(w, "  %s\n", line)
		}
		fmt.Fprintf(w, "  would: %s\n", r.would(pr, dec))
		if line := r.dryMerge(pr, dec); line != "" {
			fmt.Fprintf(w, "  %s\n", line)
		}
	}
}

// dryMerge says in the dry run how pr would be merged and where the method comes from (v2.27 SPEC M2):
// "would merge #12 (merge commit, from land.merge_by_repo)"; "" when the land would not merge it.
func (r *runner) dryMerge(pr core.PullRequest, dec landrule.Decision) string {
	if r.o.NoMerge || (dec.Action != landrule.Merge && dec.Action != landrule.FixMerge) {
		return ""
	}
	method, _ := r.mergeMethod(pr)
	from := "from land.merge"
	switch {
	case r.hasStacked(pr):
		from = "others are stacked on it, so its branch is kept"
	case r.d.Cfg.Land.MergeListed(r.root):
		from = "from land.merge_by_repo"
	}
	return fmt.Sprintf("would merge #%d (%s, %s)", pr.Number, MethodText(method), from)
}

// MethodText is how a merge method reads for the owner: "merge commit" for merge, else the method itself.
func MethodText(method string) string {
	if method == "merge" {
		return "merge commit"
	}
	return method
}

// dryBlocked says in the dry run, for a pull request whose checks cannot start on the forge, what would be
// run here instead, or "" (v1.8 SPEC §4).
func (r *runner) dryBlocked(pr core.PullRequest, dec landrule.Decision) string {
	checks := r.checks[pr.Number]
	if dec.Action == landrule.Skip || dec.Action == landrule.FixWait {
		return ""
	}
	if state, _ := ciState(checks); state != core.CIBlocked {
		return ""
	}
	head := "checks blocked on the forge (" + blockedReason(checks) + "): "
	if !r.d.Cfg.Land.KeepGoing() {
		setting := "land.keep_going_billing is off"
		if r.d.Cfg.Land.KeepGoingBilling == nil {
			setting = `land.ci_blocked is "wait"` // the older key decides
		}
		return head + "would wait for you (" + setting + ")"
	}
	var cmds []string
	var source string
	err := r.inMain(func() error {
		var err error
		cmds, source, err = localCommands(func(args ...string) (string, int, error) {
			out, _, code, err := r.d.Runner.Run(r.ctx, r.root, "git", args...)
			return out, code, err
		}, r.remote, pr.Base)
		return err
	})
	switch {
	case err != nil:
		return head + "reading what would run here failed: " + err.Error()
	case source == "":
		return head + "nothing to run here, so it would wait for you; " + addChecksHint(pr.Base)
	}
	timeout := r.d.Cfg.Land.LocalTimeout
	if timeout <= 0 {
		timeout = 30 * time.Minute
	}
	return fmt.Sprintf("%swould run here, from %s on %s/%s, at most %s each: %s", head, source, r.remote, pr.Base,
		config.FormatDuration(timeout), strings.Join(cmds, "; "))
}

// baseLock returns the lock that lets one pull request of base merge at a time.
func (r *runner) baseLock(base string) *sync.Mutex {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.baseMu == nil {
		r.baseMu = map[string]*sync.Mutex{}
	}
	mu := r.baseMu[base]
	if mu == nil {
		mu = &sync.Mutex{}
		r.baseMu[base] = mu
	}
	return mu
}

// would says in words what the land would do with pr.
func (r *runner) would(pr core.PullRequest, dec landrule.Decision) string {
	var steps []string
	conflict := pr.Mergeable == core.MergeableConflict
	switch dec.Action {
	case landrule.Skip:
		return "skip"
	case landrule.Merge:
		if conflict {
			steps = append(steps, "bring "+pr.Base+" in (a fix session if that conflicts)")
		}
		steps = append(steps, "wait for CI")
	case landrule.FixMerge:
		if conflict {
			steps = append(steps, "bring "+pr.Base+" in")
		}
		steps = append(steps, "fix in a session", "push", "reply", "resolve the fixed threads", "wait for CI")
	case landrule.FixWait:
		if conflict {
			steps = append(steps, "bring "+pr.Base+" in")
		}
		steps = append(steps, "fix in a session", "push", "reply")
		who := dec.WaitFor
		if who == "" {
			who = "the reviewer"
		}
		steps = append(steps, "ask "+who+" for a new review", "not merge")
		return strings.Join(steps, ", ")
	default:
		return "skip (unknown action " + string(dec.Action) + ")"
	}
	if r.o.NoMerge {
		return strings.Join(append(steps, "not merge (--no-merge)"), ", ")
	}
	method, del := r.mergeMethod(pr)
	m := "merge (" + method
	if del {
		m += ", delete " + pr.Head
	}
	return strings.Join(append(steps, m+")"), ", ")
}

// mergeMethod returns how pr is merged: the method of the land's repository (config.Land.MergeFor, v2.27
// SPEC M2), but "merge" for a pull request others are stacked on, whose branch is then kept.
func (r *runner) mergeMethod(pr core.PullRequest) (method string, deleteBranch bool) {
	method = r.d.Cfg.Land.MergeFor(r.root)
	deleteBranch = r.d.Cfg.Land.DeleteBranch
	if r.hasStacked(pr) {
		return "merge", false
	}
	return method, deleteBranch
}

// create makes the run in the store.
func (r *runner) create() error {
	r.max = r.o.Max
	if r.max <= 0 {
		r.max = r.d.Cfg.Run.Max
	}
	if r.max <= 0 {
		r.max = defaultMax
	}
	r.budget = r.o.Budget
	if r.budget <= 0 {
		r.budget = r.d.Cfg.Run.Budget
	}
	opts := map[string]string{"all": strconv.FormatBool(r.o.All), "no_merge": strconv.FormatBool(r.o.NoMerge),
		"max": strconv.Itoa(r.max), "reviewed": strconv.FormatBool(r.o.Reviewed)}
	if len(r.o.PRs) > 0 {
		var ns []string
		for _, n := range r.o.PRs {
			ns = append(ns, strconv.Itoa(n))
		}
		opts["prs"] = strings.Join(ns, ",")
	}
	if r.o.Note != "" {
		opts["note"] = r.o.Note
	}
	run, err := r.d.Store.CreateRun(core.RunMeta{Repo: r.root, Prefix: core.LandPrefix, Options: opts})
	if err != nil {
		return err
	}
	r.run, r.id = run, run.ID()
	r.project = filepath.Base(filepath.Dir(filepath.Dir(run.Dir())))
	if err := r.d.Store.SetActive(r.root, core.LandPrefix, r.id); err != nil {
		return fmt.Errorf("land: record the active run: %w", err)
	}
	return nil
}

// loop lands every pull request: each one waits for the one it is stacked on, sessions are capped at max.
func (r *runner) loop() error {
	if f, err := os.OpenFile(filepath.Join(r.run.Dir(), "supervisor.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
		r.log = slog.New(slog.NewJSONHandler(f, nil)).With("run", r.id)
		defer f.Close()
	}
	done := make(chan struct{})
	defer close(done)
	go r.watch(done)

	ids := make([]core.PackageID, len(r.prs))
	for i, pr := range r.prs {
		ids[i] = core.LandPkg(pr.Number)
		r.doneCh[pr.Number] = make(chan struct{})
	}
	r.started = r.d.Clock.Now()
	r.emitData(core.EvRunStarted, "", core.RunStartedData{ID: r.id, Project: r.project, Repo: r.root,
		Prefix: core.LandPrefix, Max: r.max, PID: os.Getpid(), Argv: os.Args, Batches: [][]core.PackageID{ids},
		Budget: r.budget})
	var head string
	_ = r.inMain(func() (err error) { head, err = r.d.Repo.Head("HEAD"); return err })
	r.emitData(core.EvBatchStarted, "", core.BatchStartedData{Packages: ids, BaseHead: head})
	r.say("land %s: %d pull request(s), at most %d session(s) at once", r.id, len(r.prs), r.max)
	if r.budget > 0 {
		r.say("budget: $%.2f; the land drains when its cost reaches it", r.budget)
	}
	if r.o.Note != "" {
		r.say("note from the owner, given to every fix session: %s", strings.Join(strings.Fields(r.o.Note), " "))
	}
	r.sem = make(chan struct{}, r.max)

	var wg sync.WaitGroup
	for _, pr := range r.prs {
		wg.Add(1)
		go func(pr core.PullRequest) {
			defer wg.Done()
			r.land(pr)
		}(pr)
	}
	wg.Wait()
	return r.finish()
}

// finish writes run.finished, clears the active run and notifies.
func (r *runner) finish() error {
	status, reason := core.RunFinished, r.summary()
	var err error
	r.mu.Lock()
	draining, stopping, budget := r.draining, r.stopping, r.budgetStop
	r.mu.Unlock()
	switch {
	case budget != "":
		status, reason = core.RunStopped, budget
		err = fmt.Errorf("land %s stopped: %s: %w", r.id, budget, core.ErrStopped)
	case stopping:
		status, reason = core.RunStopped, "stopped"
		err = fmt.Errorf("land %s stopped: %w", r.id, core.ErrStopped)
	case draining:
		status, reason = core.RunInterrupted, "drained"
		err = fmt.Errorf("land %s interrupted: %w", r.id, core.ErrInterrupted)
	}
	r.emitData(core.EvRunFinished, "", core.RunFinishedData{Status: status, Reason: reason})
	r.say("land %s %s: %s", r.id, status, reason)
	if e := r.d.Store.ClearActive(r.root, core.LandPrefix); e != nil {
		r.log.Warn("clear the active run failed", "err", e)
	}
	r.notify(status, reason)
	r.deploy()
	return err
}

// summary counts the results, such as "2 merged, 1 waiting, 1 skipped".
func (r *runner) summary() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	count := map[string]int{}
	for _, v := range r.results {
		count[v]++
	}
	var keys []string
	for k := range count {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%d %s", count[k], k))
	}
	return fmt.Sprintf("%d pull request(s): %s", len(r.prs), strings.Join(parts, ", "))
}

// notify tells a person the land ended, as any run does.
func (r *runner) notify(status, reason string) {
	st, _ := r.run.State()
	done := 0
	for _, pr := range r.prs {
		if p := st.Pkg(core.LandPkg(pr.Number)); p != nil && (p.Status == core.PkgMerged || p.Status == core.PkgWaiting) {
			done++
		}
	}
	m := notify.Message{Kind: status, RunID: r.id, Project: r.project, Plan: core.LandPrefix, Status: status, Reason: reason,
		ReportPath: filepath.Join(r.run.Dir(), "RUN-REPORT.md"), Done: done, Total: len(r.prs),
		Cost: st.Usage().CostUSD, Duration: r.d.Clock.Since(r.started)}
	counts := st.LandCounts()
	m.Land = &counts
	for _, res := range sendNotify(context.WithoutCancel(r.ctx), r.d.Cfg.Notify, r.d.Runner, m) {
		r.emitData(core.EvNotifySent, "", core.NotifySentData{Kind: res.Kind, OK: res.OK})
	}
}

// watch turns interrupts into drain and stop until done is closed.
func (r *runner) watch(done <-chan struct{}) {
	in := r.d.Interrupts
	for {
		select {
		case <-done:
			return
		case <-r.ctx.Done():
			r.stopNow("signal")
			return
		case i, ok := <-in:
			if !ok {
				in = nil
				continue
			}
			by := i.By
			if by == "" {
				by = "signal"
			}
			if i.Now || r.isDraining() {
				r.stopNow(by)
			} else {
				r.drain(by)
			}
		}
	}
}

// drain is the first interrupt: no new session starts and nothing more is merged; running sessions finish.
func (r *runner) drain(by string) {
	r.mu.Lock()
	if r.draining {
		r.mu.Unlock()
		return
	}
	r.draining = true
	close(r.drainCh)
	r.mu.Unlock()
	r.emitData(core.EvRunDraining, "", core.ByData{By: by})
	r.say("draining: no new session starts; running sessions finish. Interrupt again (or `wavego stop --now %s`) to stop them now.", r.id)
}

// stopNow is the second interrupt: every running session is stopped.
func (r *runner) stopNow(by string) {
	r.mu.Lock()
	if r.stopping {
		r.mu.Unlock()
		return
	}
	if !r.draining {
		r.draining = true
		close(r.drainCh)
	}
	r.stopping = true
	close(r.stopCh)
	var ss []core.Session
	for s := range r.sessions {
		r.sessions[s] = true
		ss = append(ss, s)
	}
	r.mu.Unlock()
	r.emitData(core.EvRunStopping, "", core.ByData{By: by})
	r.say("stopping: the sessions of land %s are stopped now", r.id)
	for _, s := range ss {
		s.Stop(termGrace)
	}
}

func (r *runner) isDraining() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.draining
}

// checkBudget drains the land once its cost reaches the budget.
func (r *runner) checkBudget() {
	if r.budget <= 0 {
		return
	}
	st, err := r.run.State()
	if err != nil {
		return
	}
	cost := st.Usage().CostUSD
	if cost < r.budget {
		return
	}
	r.mu.Lock()
	if r.budgetStop != "" {
		r.mu.Unlock()
		return
	}
	r.budgetStop = fmt.Sprintf("the land's cost $%.2f reached its budget of $%.2f", cost, r.budget)
	r.mu.Unlock()
	r.drain("budget")
}

func (r *runner) emit(e core.Event) {
	r.emitMu.Lock()
	defer r.emitMu.Unlock()
	if e.Batch == 0 && e.Type != core.EvRunStarted && e.Type != core.EvRunFinished && e.Type != core.EvRunDraining &&
		e.Type != core.EvRunStopping && e.Type != core.EvNotifySent {
		e.Batch = 1
	}
	if err := r.run.Emit(e); err != nil {
		r.log.Error("write an event failed", "type", e.Type, "err", err)
		fmt.Fprintf(r.d.Out, "warning: writing the %s event failed: %v\n", e.Type, err)
	}
}

func (r *runner) emitData(typ string, pkg core.PackageID, data any) {
	e := core.NewEvent(typ, data)
	e.Pkg = pkg
	r.emit(e)
}

func (r *runner) warn(pkg core.PackageID, text string) {
	r.emitData(core.EvWarning, pkg, core.WarningData{Text: text})
	r.say("warning: %s", text)
}

// say prints one line to the output and to supervisor.log.
func (r *runner) say(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	r.log.Info(line)
	r.emitMu.Lock()
	fmt.Fprintf(r.d.Out, "%s %s\n", r.d.Clock.Now().Local().Format("15:04:05"), line)
	r.emitMu.Unlock()
}
