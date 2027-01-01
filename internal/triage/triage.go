// Package triage runs one read-only session for a run that ended stopped, failed or interrupted, and reads
// the diagnosis it leaves in <run>/triage.md (v2.0 SPEC §4).
package triage

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/brief"
	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/session"
)

// Result is what a triage session wrote: the cause, its kind, the next step and how sure it is. Finished is
// false when the session failed or wrote nothing; Cost is its cost in dollars.
type Result struct {
	Cause, Kind, Next, Confidence string
	Finished                      bool
	Cost                          float64
}

// Deps are what a triage session needs; the supervisor gives its own.
type Deps struct {
	Cfg      config.Config
	Repo     core.Repo
	Store    core.Store
	Queue    core.Queue
	Launcher core.Launcher
	Clock    core.Clock
	Runner   core.Runner
	// Emit writes an event to the run's log through the supervisor (triage.started, triage.finished).
	Emit func(core.Event)
	// Exec starts the session's process. Nil starts nothing: Run returns an error and writes no event, so a
	// caller that gives no Exec (a test of the supervisor) never starts a real claude. Production passes
	// Process.
	Exec Exec
}

// Exec runs argv in dir with env added to the environment, calls line with each line of its standard output
// as it comes, and returns its exit status and standard error. The end of ctx must stop the process; err is
// set only when it could not run.
type Exec func(ctx context.Context, dir string, argv, env []string, line func([]byte)) (exit int, stderr string, err error)

// The kinds of cause a diagnosis names (SPEC §4); anything else reads as KindUnknown.
const (
	KindPlan        = "plan error"
	KindCode        = "code error"
	KindFlaky       = "flaky test"
	KindEnvironment = "environment"
	KindMemory      = "memory"
	KindRateLimit   = "rate limit"
	KindUnknown     = "unknown"
)

// Kinds lists the kinds of cause in the order of SPEC §4.
var Kinds = []string{KindPlan, KindCode, KindFlaky, KindEnvironment, KindMemory, KindRateLimit, KindUnknown}

// Confidences are the values of Confidence.
var Confidences = []string{"high", "medium", "low"}

// ReadOnlyTools are the only tools a triage session has and is allowed: reading and searching files.
var ReadOnlyTools = []string{"Read", "Grep", "Glob"}

// The files of a triage in the run folder, besides core.TriageFile.
const (
	BriefFile  = "triage-brief.md"
	StreamFile = "triage.jsonl"
	StderrFile = "triage.stderr"
)

// The defaults of [triage] when the config gives none.
const (
	DefaultTimeout  = 10 * time.Minute
	DefaultMaxTurns = 25
)

// admitPoll is how often a queued triage session asks the queue again.
var admitPoll = 2 * time.Second

// Args returns the claude command line of a triage session (docs/CLAUDE_CLI.md, "Command line"): print mode
// with the stream, the run folder added for the brief, the built-in tools cut to ReadOnlyTools and only those
// allowed, permission mode plan with nobody to answer a prompt (anything else is denied), no MCP server, the
// model and effort of the run's config, a fresh session id and a name. The prompt is the last argument.
func Args(cfg config.Config, sessionID, name, runDir, prompt string) []string {
	tools := strings.Join(ReadOnlyTools, ",")
	args := []string{"-p", "--output-format", "stream-json", "--verbose",
		"--add-dir", runDir,
		"--tools", tools,
		"--allowedTools", tools,
		"--permission-mode", "plan", "--permission-prompts", "none",
		session.StrictMCPFlag}
	if cfg.Run.Model != "" {
		args = append(args, "--model", cfg.Run.Model)
	}
	if cfg.Run.Effort != "" {
		args = append(args, "--effort", cfg.Run.Effort)
	}
	args = append(args, "--session-id", sessionID, "--name", name, prompt)
	return args
}

// Run starts one read-only session for a run that just ended and returns what it wrote. It builds the brief
// from the run folder, waits for a place in the queue (kind triage), starts the session in the run checkout
// (d.Repo's root, else the run's checkout, else its main checkout; v2.11 SPEC R4)
// with the timeout and the turn limit of [triage], writes the diagnosis to <run>/triage.md, and compares the
// checkout before and after: a change is a warning naming the paths, and nothing is restored. It writes
// triage.started and triage.finished. An error means no session started.
func Run(ctx context.Context, d Deps, id string) (Result, error) {
	if d.Store == nil {
		return Result{}, errors.New("triage: no store was given")
	}
	if d.Exec == nil {
		return Result{}, errors.New("triage: no way to start a session was given; triage skipped")
	}
	run, err := d.Store.OpenRun(id)
	if err != nil {
		return Result{}, fmt.Errorf("triage: open run %s: %w", id, err)
	}
	evs, err := run.Events()
	if err != nil {
		return Result{}, fmt.Errorf("triage: read the events of run %s: %w", id, err)
	}
	st := core.Fold(evs)
	emit := d.Emit
	if emit == nil {
		emit = func(e core.Event) { _ = run.Emit(e) }
	}
	clock := d.Clock
	if clock == nil {
		clock = core.RealClock{}
	}
	tc := d.Cfg.Triage
	if tc.Timeout <= 0 {
		tc.Timeout = DefaultTimeout
	}
	if tc.MaxTurns <= 0 {
		tc.MaxTurns = DefaultMaxTurns
	}
	root := st.Checkout.Path
	if root == "" {
		root = st.Repo
	}
	// The plan folder of a repository plan is read from the main checkout, the repository's identity.
	planRoot := st.Repo
	if d.Repo != nil && d.Repo.Root() != "" {
		root = d.Repo.Root()
		if m := d.Repo.MainCheckout(); m != "" {
			planRoot = m
		}
	}
	if planRoot == "" {
		planRoot = root
	}
	if root == "" {
		return Result{}, errors.New("triage: the run names no checkout to start in")
	}
	dir := run.Dir()
	briefPath, outPath := filepath.Join(dir, BriefFile), filepath.Join(dir, core.TriageFile)

	in := Gather(st, evs, dir, planRoot)
	in.Run, in.Repo, in.BriefPath, in.OutPath = id, root, briefPath, outPath
	in.MaxTurns, in.Timeout = tc.MaxTurns, tc.Timeout
	out, err := brief.Triage(in)
	if err != nil {
		return Result{}, fmt.Errorf("triage: %w", err)
	}
	if err := os.WriteFile(briefPath, []byte(out.Brief), 0o644); err != nil {
		return Result{}, fmt.Errorf("triage: write the brief: %w", err)
	}
	// A diagnosis of an earlier end of this run is not this end's.
	_ = os.Remove(outPath)

	release, err := admit(ctx, d, clock, st, id)
	if err != nil {
		emit(core.NewEvent(core.EvWarning, core.WarningData{Text: "triage did not start: " + err.Error()}))
		return Result{}, err
	}
	defer release()

	before, berr := snapshot(d.Repo)
	sid := newUUID()
	emit(core.NewEvent(core.EvTriageStarted, core.TriageStartedData{Session: sid}))

	res, why := session1(ctx, d, tc, root, dir, sid, out.Prompt)
	if res.Finished {
		if r, text, changed := hold(res.Result, id, in.Packages); changed {
			res.Result, res.raw = r, text
		}
		if err := os.WriteFile(outPath, []byte(strings.TrimSpace(res.raw)+"\n"), 0o644); err != nil {
			res.Finished, why = false, "its diagnosis could not be written: "+err.Error()
		}
	}
	if !res.Finished {
		emit(core.NewEvent(core.EvWarning, core.WarningData{Text: "triage did not finish: " + why}))
	}

	if berr == nil {
		if after, err := snapshot(d.Repo); err == nil {
			if w := before.diff(after); w != "" {
				emit(core.NewEvent(core.EvWarning, core.WarningData{Text: w}))
			}
		}
	}

	r := res.Result
	data := core.TriageFinishedData{Finished: r.Finished, CostUSD: r.Cost}
	if r.Finished {
		data.Kind, data.Next, data.Confidence = r.Kind, Short(r.Next), r.Confidence
	}
	emit(core.NewEvent(core.EvTriageFinished, data))
	return r, nil
}

// outcome is a session's Result with the text it ended on.
type outcome struct {
	Result
	raw string
}

// errTurns ends a session that went past its turn limit.
var errTurns = errors.New("turn limit")

// session1 runs the triage session and reads its stream; why says why it did not finish.
func session1(ctx context.Context, d Deps, tc config.Triage, root, dir, sid, prompt string) (outcome, string) {
	claude := d.Cfg.Claude
	if claude == "" {
		claude = config.Claude()
	}
	argv := append([]string{claude}, Args(d.Cfg, sid, "wavego-triage", dir, prompt)...)
	env := []string{"CLAUDE_CODE_DISABLE_TERMINAL_TITLE=1"}
	if d.Cfg.Home != "" {
		env = append(env, "WAVEGO_HOME="+d.Cfg.Home)
	}
	own, err := session.ConfigEnv(dir)
	if err != nil {
		return outcome{}, "it could not start: " + err.Error()
	}
	env = session.Env(session.CacheEnv(append(env, own), d.Cfg.Run), d.Cfg.Run)

	stream, _ := os.OpenFile(filepath.Join(dir, StreamFile), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if stream != nil {
		defer stream.Close()
	}
	tctx, cancel := context.WithTimeoutCause(ctx, tc.Timeout, context.DeadlineExceeded)
	defer cancel()
	sctx, stop := context.WithCancelCause(tctx)
	defer stop(nil)

	var p Reader
	exit, stderr, err := d.Exec(sctx, root, argv, env, func(line []byte) {
		if stream != nil {
			_, _ = stream.Write(append(bytes.TrimRight(line, "\r\n"), '\n'))
		}
		if p.Line(line) > tc.MaxTurns {
			stop(errTurns)
		}
	})
	if stderr != "" {
		_ = os.WriteFile(filepath.Join(dir, StderrFile), []byte(stderr), 0o644)
	}
	o := outcome{Result: Result{Cost: p.Cost}, raw: p.Result}
	switch {
	case errors.Is(context.Cause(sctx), errTurns):
		return o, fmt.Sprintf("it reached its limit of %d turns", tc.MaxTurns)
	case errors.Is(tctx.Err(), context.DeadlineExceeded):
		return o, "it ran past its time limit of " + tc.Timeout.String()
	case ctx.Err() != nil:
		return o, "it was stopped"
	case err != nil:
		return o, "it could not start: " + err.Error()
	case p.IsError:
		return o, "it ended on an error: " + clip(p.Result, 200)
	case exit != 0 && strings.TrimSpace(p.Result) == "":
		why := fmt.Sprintf("it exited with status %d", exit)
		if s := firstLine(stderr); s != "" {
			why += ": " + clip(s, 200)
		}
		return o, why
	case strings.TrimSpace(p.Result) == "":
		return o, "it wrote no diagnosis"
	}
	r, perr := Parse([]byte(p.Result))
	r.Cost = p.Cost
	o.Result = r
	if !r.Finished {
		return o, "its diagnosis has no cause or no next step: " + errText(perr)
	}
	return o, ""
}

// Reader reads a session's stream: its main-thread turns, and from its result line the final text, whether it
// ended on an error, and the cost.
type Reader struct {
	Result  string
	IsError bool
	Cost    float64

	turns map[string]bool
	n     int
}

// Line reads one line and returns the turns seen so far: one per message of the main thread.
func (r *Reader) Line(b []byte) int {
	var l struct {
		Type            string  `json:"type"`
		ParentToolUseID *string `json:"parent_tool_use_id"`
		Message         *struct {
			ID string `json:"id"`
		} `json:"message"`
		Result       string  `json:"result"`
		IsError      bool    `json:"is_error"`
		TotalCostUSD float64 `json:"total_cost_usd"`
	}
	if json.Unmarshal(bytes.TrimSpace(b), &l) != nil {
		return r.n
	}
	switch l.Type {
	case "assistant":
		if l.ParentToolUseID != nil && *l.ParentToolUseID != "" {
			return r.n
		}
		id := ""
		if l.Message != nil {
			id = l.Message.ID
		}
		if r.turns == nil {
			r.turns = map[string]bool{}
		}
		if id == "" || !r.turns[id] {
			r.turns[id] = true
			r.n++
		}
	case "result":
		r.Result, r.IsError, r.Cost = l.Result, l.IsError, l.TotalCostUSD
	}
	return r.n
}

// admit waits for the triage session's place in the queue, kind triage, and returns what gives it back.
func admit(ctx context.Context, d Deps, clock core.Clock, st core.RunState, id string) (func(), error) {
	if d.Queue == nil {
		return func() {}, nil
	}
	const class = "bare"
	est := d.Queue.Estimate(st.Project, core.KindTriage, class, 0)
	lease, err := d.Queue.Enqueue(core.LeaseRequest{RunID: id, Project: st.Project, Pkg: core.PackageID(core.KindTriage),
		Kind: core.KindTriage, Estimate: est, RunMax: 1, Class: class})
	if err != nil {
		return nil, fmt.Errorf("the queue refused it: %w", err)
	}
	release := func() { _ = d.Queue.Release(lease, 0) }
	for {
		ok, reason, err := d.Queue.TryAdmit(lease)
		if err != nil {
			release()
			return nil, fmt.Errorf("the queue failed: %w", err)
		}
		if ok {
			return release, nil
		}
		if strings.Contains(reason, "never") {
			release()
			return nil, errors.New("the queue says it can never fit: " + reason)
		}
		select {
		case <-ctx.Done():
			release()
			return nil, errors.New("it was stopped while it waited in the queue")
		case <-clock.After(admitPoll):
		}
	}
}

// checkout is what the checkout triage runs in looked like: its folder, its head, its branch and the paths git
// status names.
type checkout struct {
	dir, head, branch string
	paths             map[string]bool
}

func snapshot(r core.Repo) (checkout, error) {
	if r == nil {
		return checkout{}, errors.New("no repository")
	}
	head, err := r.Head("HEAD")
	if err != nil {
		return checkout{}, err
	}
	branch, _ := r.Branch()
	tracked, untracked, err := r.Dirty(r.Root())
	if err != nil {
		return checkout{}, err
	}
	c := checkout{dir: r.Root(), head: head, branch: branch, paths: map[string]bool{}}
	for _, p := range append(tracked, untracked...) {
		c.paths[p] = true
	}
	return c, nil
}

// diff is the warning for a checkout that triage changed, "" when it is as it was.
func (c checkout) diff(after checkout) string {
	var paths []string
	for p := range after.paths {
		if !c.paths[p] {
			paths = append(paths, p)
		}
	}
	for p := range c.paths {
		if !after.paths[p] {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	var parts []string
	if len(paths) > 0 {
		parts = append(parts, "these paths changed: "+strings.Join(paths, ", "))
	}
	if c.head != after.head {
		parts = append(parts, fmt.Sprintf("the head moved from %s to %s", c.head, after.head))
	}
	if c.branch != after.branch {
		parts = append(parts, fmt.Sprintf("the branch changed from %s to %s", orDash(c.branch), orDash(after.branch)))
	}
	if len(parts) == 0 {
		return ""
	}
	return "triage changed the run checkout " + c.dir + ", and wavego restored nothing: " + strings.Join(parts, "; ") +
		". Look at the checkout before the next run"
}

// Short is the next step in a few words: its first line, cut to 80 characters.
func Short(next string) string {
	return clip(firstLine(next), 80)
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

// clip joins the words of s and cuts it to n characters.
func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		s = string(r[:n-1]) + "…"
	}
	return s
}

func orDash(s string) string {
	if s == "" {
		return "(detached)"
	}
	return s
}

func errText(err error) string {
	if err == nil {
		return "none"
	}
	return err.Error()
}

// The ways a run can be drained or stopped (core.ByData.By) that are no reason for triage: the owner stopped
// it (Ctrl-C or SIGTERM, `wavego stop`, the page's button, wave_stop) or its budget ran out.
var noTriageBy = map[string]bool{"signal": true, "stop": true, "budget": true}

// Wanted says whether a run that ended this way gets triage (SPEC §4, "When"): a plan run that ended stopped,
// failed or interrupted, with triage.mode on, unless the owner stopped it or its budget did. A cancelled
// waiting run and a land never get it.
func Wanted(st *core.RunState, cfg config.Triage) bool {
	if st == nil || cfg.Mode == "off" {
		return false
	}
	if st.Kind == core.RunKindLand || st.Prefix == core.LandPrefix {
		return false
	}
	switch st.Status {
	case core.RunStopped, core.RunInterrupted, core.PkgFailed:
	default:
		return false
	}
	return !noTriageBy[st.StopBy]
}
