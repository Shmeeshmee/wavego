// Package sched is the supervisor: it runs, resumes and rolls back the batches of a plan (SPEC §5, §9).
package sched

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/plan"
	"github.com/Shmeeshmee/wavego/internal/triage"
)

// Deps are the supervisor's collaborators; tests replace them.
type Deps struct {
	Cfg       config.Config
	Repo      core.Repo
	Store     core.Store
	Queue     core.Queue
	Launcher  core.Launcher
	Docker    core.Docker
	Publisher core.Publisher
	Clock     core.Clock
	Out       io.Writer
	// Mem reads a session's cgroup for the memory samples; nil: only Docker memory is sampled.
	Mem core.MemProbe
	// Interrupts delivers Ctrl-C, SIGTERM and `wavego stop`: the first drains, the second (or Now) stops.
	Interrupts <-chan Interrupt
	// Runner runs the git commands of the purge; nil: core.ExecRunner.
	Runner core.Runner
	// Purge removes what a finished run leaves behind; nil: the purge package.
	Purge Purger
	// Notify tells a person that a run ended or needs them; nil: notify.Send (v1.3 G7).
	Notify NotifyFunc
	// Plans returns a stored plan for --reload-plan; nil: the plan store under Cfg.Home (v1.9).
	Plans func(project, name string) (core.PlanSource, error)
	// TriageExec starts the triage session's process (v2.0 SPEC §4); nil: triage starts nothing. Only a real
	// supervisor sets it (triage.Process), so a test never starts a real claude.
	TriageExec triage.Exec
	// Checkpoint commits a stopped session's work in its worktree (v2.5 SPEC §3); nil: gitx.Checkpoint.
	Checkpoint CheckpointFunc
}

// Interrupt is one request to stop a run: Now stops the sessions at once, else the run drains.
type Interrupt struct {
	Now bool
	By  string // "signal" | "stop"
}

// Options are a run's choices from the command line.
type Options struct {
	PlanDir                                 string
	All                                     bool
	Batches                                 [][]core.PackageID
	Max                                     int
	PR                                      core.PRMode
	Notes                                   map[core.PackageID]string
	DryRun, Unhold, NoPush, Force, TrustGit bool
	Timeout, IdleTimeout                    time.Duration
	// Replace starts the run although an unfinished run of the same prefix exists (SPEC §1 E7).
	Replace bool
	After   string // run id or plan dir of the run to wait for (v1.2 SPEC F5)
	Branch  string // branch of the waiting run; default feat/<prefix>
	// Budget is the dollars the run may spend before it drains; 0: the plan's or the config's (v1.3 G9).
	Budget float64
	// RequireCap refuses to start a session that cannot run in a memory-capped scope.
	RequireCap bool
	// Prepare makes the run's branch and commits the plan folder first (prepare.Do, v1.4 SPEC §7); the run
	// command carries it out before Run or Start.
	Prepare bool
	// Source is where the plan is read from (v1.9 INTERFACES §5); nil: the folder PlanDir. It is not written
	// to supervise.json: the detached process opens it again from the run's RunMeta.
	Source core.PlanSource `json:"-"`
	// ReloadPlan makes a resumed run of a stored plan take the stored plan again instead of its frozen copy
	// (`wavego resume --reload-plan`, v1.9 SPEC §4); a repository plan is read from its folder anyway.
	ReloadPlan bool
	// UnholdPkgs releases holds for this run (v2.3 SPEC §3): package ids of the run, or "all". Unhold above
	// stays `wavego run --unhold`, which runs every held package. Declared in v2.3 0.1; the resume uses it.
	UnholdPkgs []string
	// UnholdBy says who released them, for pkg.unheld: core.UnheldByCLI (the default) or core.UnheldByChat.
	UnholdBy string
	// MemCaps raises the memory cap of packages for this resume (`wavego resume --mem <pkg>=<size>`).
	MemCaps map[core.PackageID]int64
	// Base replaces the plan's base for this run: the pull request's base and its packages' (v2.14 SPEC R1).
	Base string
	// From is the commit the feature branch is cut from when it does not exist yet; "": Base (v2.14 SPEC R1).
	From string
}

// superviseFile is written by Start and StartResume and read by Supervise in the detached process.
const superviseFile = "supervise.json"

type superviseReq struct {
	Resume  bool    `json:"resume"`
	Options Options `json:"options"`
	// PlanKind and PlanName name the run's plan source (v2.0 INTERFACES §2): "repo" | "store", and the stored
	// plan's name. Older requests have neither. A waiting run of a stored plan reads the plan again by this
	// name when the run it waits for has finished.
	PlanKind string `json:"plan_kind,omitempty"`
	PlanName string `json:"plan_name,omitempty"`
	// Checkout is the run checkout the start placed and CheckoutLine its first line (v2.11 SPEC R1): the
	// detached supervisor writes them as run.checkout after run.started. Older requests have neither.
	Checkout     *core.RunCheckoutData `json:"checkout,omitempty"`
	CheckoutLine string                `json:"checkout_line,omitempty"`
}

// newSuperviseReq is the request for a detached Supervise, with the plan source of o named.
func newSuperviseReq(resume bool, o Options) superviseReq {
	req := superviseReq{Resume: resume, Options: o}
	if o.Source != nil {
		req.PlanKind, req.PlanName = o.Source.Kind(), o.Source.Name()
	}
	return req
}

// stopError is a run that stopped: it wraps core.ErrStopped or core.ErrInterrupted with the reason.
type stopError struct {
	base   error
	id     string
	reason string
}

// Error names the run, the reason and what to do next.
func (e *stopError) Error() string {
	if errors.Is(e.base, core.ErrInterrupted) {
		return fmt.Sprintf("run %s interrupted: %s; continue it with `wavego resume %s`", e.id, e.reason, e.id)
	}
	return fmt.Sprintf("run %s stopped: %s; see `wavego report %s`, fix it, then `wavego resume %s` (or `wavego rollback %s`)",
		e.id, e.reason, e.id, e.id, e.id)
}

// Unwrap returns core.ErrStopped or core.ErrInterrupted.
func (e *stopError) Unwrap() error { return e.base }

// Run starts a run and supervises it in this process until it ends; it returns its id.
func Run(ctx context.Context, d Deps, o Options) (runID string, err error) {
	if o.After != "" && !o.DryRun {
		return "", core.UsageErr(fmt.Errorf("a run started with --after waits in the background; start it with --detach"))
	}
	r, err := prepare(d, o, true)
	if err != nil {
		return "", err
	}
	if o.DryRun {
		return "", r.dryRun()
	}
	if err := r.create(); err != nil {
		return "", err
	}
	return r.id, r.loop(ctx, 1, nil)
}

// Start checks the preconditions and creates the run without supervising it: a detached process started with
// `wavego --_supervise <id>` does that through Supervise.
func Start(d Deps, o Options) (runID string, err error) {
	if o.After != "" && !o.DryRun {
		return startWaiting(d, o)
	}
	r, err := prepare(d, o, true)
	if err != nil {
		return "", err
	}
	if o.DryRun {
		return "", r.dryRun()
	}
	if err := r.create(); err != nil {
		return "", err
	}
	req := newSuperviseReq(false, o)
	req.Checkout, req.CheckoutLine = r.co, r.coLine
	if err := writeSupervise(r.run.Dir(), req); err != nil {
		return "", err
	}
	if r.coLine != "" {
		fmt.Fprintln(r.d.Out, r.coLine)
	}
	return r.id, nil
}

// StartResume checks that a run can be resumed and records the request for a detached Supervise.
func StartResume(d Deps, runID string, o Options) error {
	r, _, err := prepareResume(d, runID, o)
	if err != nil {
		return err
	}
	return writeSupervise(r.run.Dir(), newSuperviseReq(true, o))
}

// Supervise runs, in this process, the run Start or StartResume prepared.
func Supervise(ctx context.Context, d Deps, runID string) error {
	run, err := d.Store.OpenRun(runID)
	if err != nil {
		return core.UsageErr(err)
	}
	path := filepath.Join(run.Dir(), superviseFile)
	b, err := os.ReadFile(path)
	if err != nil {
		return core.UsageErr(fmt.Errorf("run %s has no pending start (%v); start runs with `wavego run --detach`", runID, err))
	}
	_ = os.Remove(path)
	var req superviseReq
	if err := json.Unmarshal(b, &req); err != nil {
		return fmt.Errorf("%s: %w; start the run again", path, err)
	}
	if req.Resume {
		return Resume(ctx, d, runID, req.Options)
	}
	if req.Options.After != "" {
		// A waiting run of a stored plan has no copy yet: it reads the stored plan as it is when it starts
		// (v2.0 SPEC §2), by the name its request carries.
		req.Options.Source = nil
		if name := waitingStored(run, req); name != "" {
			req.Options.Source = pendingStored{name: name}
		}
		err := superviseWaiting(ctx, d, run, req.Options)
		if IsCancelled(err) {
			notifyCancelled(withDefaults(d), run, req.Options, err)
		}
		return err
	}
	// A stored plan is read from the run folder's copy from now on (v1.9 SPEC §4).
	if src := runSource(run); src != nil {
		req.Options.Source = src
	}
	r, err := prepare(d, req.Options, false)
	if err != nil {
		return err
	}
	if req.Checkout != nil {
		co := *req.Checkout
		r.co, r.coLine, r.work = &co, req.CheckoutLine, co.Path
	}
	r.run, r.id, r.project = run, run.ID(), projectOf(run.Dir())
	return r.loop(ctx, 1, nil)
}

func writeSupervise(dir string, req superviseReq) error {
	b, err := json.Marshal(req)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, superviseFile), b, 0o644); err != nil {
		return fmt.Errorf("record the detached start: %w; check the permissions of %s", err, dir)
	}
	return nil
}

// Locate finds a run from a plan folder, a run id, or "" (the newest run of this repository). With
// unfinished, only runs that did not finish count.
func Locate(d Deps, target string, unfinished bool) (string, error) {
	root := d.Repo.Root()
	filter := core.RunFilter{Repo: root}
	if target != "" {
		dir := target
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(root, dir)
		}
		if st, err := os.Stat(filepath.Join(dir, plan.RunFile)); err == nil && !st.IsDir() {
			p, err := plan.Load(plan.RepoDir(root, relTo(root, target)))
			if err != nil {
				return "", core.UsageErr(err)
			}
			if run, ok, err := d.Store.Active(root, p.Prefix); err == nil && ok {
				return run.ID(), nil
			}
			filter.Prefix = p.Prefix
		} else {
			if _, err := d.Store.OpenRun(target); err != nil {
				return "", core.UsageErr(err)
			}
			return target, nil
		}
	}
	runs, err := d.Store.Runs(filter)
	if err != nil {
		return "", err
	}
	for _, s := range runs {
		if !unfinished || s.Status != core.RunFinished {
			return s.ID, nil
		}
	}
	what := "run"
	if unfinished {
		what = "unfinished run"
	}
	return "", core.UsageErr(fmt.Errorf("no %s of %s found; name one (see `wavego status --all`)", what, root))
}

// relTo returns path relative to root when it is absolute and inside root; else path cleaned.
func relTo(root, path string) string {
	if filepath.IsAbs(path) {
		if rel, err := filepath.Rel(root, path); err == nil && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(rel)
		}
	}
	return strings.TrimRight(filepath.ToSlash(filepath.Clean(path)), "/")
}

// projectOf returns the project of a run folder <home>/projects/<project>/runs/<id>.
func projectOf(dir string) string { return filepath.Base(filepath.Dir(filepath.Dir(dir))) }

// lastStarted returns the data and time of the last run.started event.
func lastStarted(events []core.Event) (core.RunStartedData, time.Time, bool) {
	var d core.RunStartedData
	var at time.Time
	ok := false
	for _, e := range events {
		if e.Type == core.EvRunStarted {
			var x core.RunStartedData
			if e.Decode(&x) == nil {
				d, at, ok = x, e.Time, true
			}
		}
	}
	return d, at, ok
}

// runAlive reports whether the supervisor of a run still runs. A run created moments ago whose detached
// supervisor has not written run.started yet counts as alive.
func runAlive(run core.Run) (bool, int) {
	events, err := run.Events()
	if err != nil {
		return false, 0
	}
	if st := core.Fold(events); st.Status == core.RunFinished {
		return false, 0
	}
	d, at, ok := lastStarted(events)
	if !ok {
		if fi, err := os.Stat(run.Dir()); err == nil && time.Since(fi.ModTime()) < time.Minute {
			return true, 0
		}
		return false, 0
	}
	for _, e := range events {
		if e.Type == core.EvRunFinished && e.Time.After(at) {
			return false, d.PID
		}
	}
	return alive(d.PID, at), d.PID
}

// alive is Alive; tests replace it.
var alive = Alive

// encodeOptions turns the run's options into run.json's options map.
func encodeOptions(o Options, max int, pr core.PRMode, budgetGiven bool) map[string]string {
	m := map[string]string{
		"all": strconv.FormatBool(o.All), "max": strconv.Itoa(max), "pr": string(pr),
		// Whether --max and --budget were given: a resumed run's config file may change the others (v1.5 SPEC §7).
		"max_given": strconv.FormatBool(o.Max > 0), "budget_given": strconv.FormatBool(budgetGiven),
		"unhold": strconv.FormatBool(o.Unhold), "no_push": strconv.FormatBool(o.NoPush),
		"force": strconv.FormatBool(o.Force),
	}
	if o.Timeout != 0 {
		m["timeout"] = o.Timeout.String()
	}
	if o.IdleTimeout != 0 {
		m["idle_timeout"] = o.IdleTimeout.String()
	}
	if o.After != "" {
		m["after"], m["branch"] = o.After, o.Branch
	}
	if o.RequireCap {
		m["require_cap"] = "true"
	}
	if o.Base != "" {
		m[optBase] = o.Base
	}
	if o.From != "" {
		m[optFrom] = o.From
	}
	if len(o.Notes) > 0 {
		b, _ := json.Marshal(o.Notes)
		m["notes"] = string(b)
	}
	return m
}

// decodeOptions reads run.json's options map back.
func decodeOptions(m map[string]string) Options {
	var o Options
	o.All = m["all"] == "true"
	o.Max, _ = strconv.Atoi(m["max"])
	o.PR = core.PRMode(m["pr"])
	o.Unhold = m["unhold"] == "true"
	o.NoPush = m["no_push"] == "true"
	o.Force = m["force"] == "true"
	o.Timeout, _ = time.ParseDuration(m["timeout"])
	o.IdleTimeout, _ = time.ParseDuration(m["idle_timeout"])
	o.RequireCap = m["require_cap"] == "true"
	o.Base, o.From = m[optBase], m[optFrom]
	if s := m["notes"]; s != "" {
		_ = json.Unmarshal([]byte(s), &o.Notes)
	}
	return o
}

// runOptions reads the options map of a run's run.json.
func runOptions(dir string) map[string]string {
	var rf struct {
		Options map[string]string `json:"options"`
	}
	if b, err := os.ReadFile(filepath.Join(dir, "run.json")); err == nil {
		_ = json.Unmarshal(b, &rf)
	}
	return rf.Options
}
