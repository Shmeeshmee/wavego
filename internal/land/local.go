package land

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// checksFile is the file on the base branch that names the commands a land runs when CI cannot (v1.8 SPEC §4).
const checksFile = ".wavego/checks"

// LocalCommands reads what a land would run locally for a base branch: .wavego/checks on that branch, else
// "make check" when its Makefile has a check target. source is "" when there is nothing to run (v1.8).
// It reads the remote's copy of the branch as the repository last fetched it, never the working folder.
func LocalCommands(repo core.Repo, remote, base string) (commands []string, source string, err error) {
	root := repo.Root()
	return localCommands(func(args ...string) (string, int, error) {
		out, _, code, err := core.ExecRunner{}.Run(context.Background(), root, "git", args...)
		return out, code, err
	}, remote, base)
}

// localCommands is LocalCommands over a git that answers in the main checkout.
func localCommands(git func(args ...string) (string, int, error), remote, base string) ([]string, string, error) {
	ref := remote + "/" + base
	show := func(path string) (string, bool, error) {
		out, code, err := git("ls-tree", "--name-only", ref, "--", path)
		if err != nil {
			return "", false, fmt.Errorf("read %s on %s: %w", path, ref, err)
		}
		if code != 0 {
			return "", false, fmt.Errorf("read %s on %s: git ls-tree exited %d; fetch %s and try again", path, ref, code, base)
		}
		if strings.TrimSpace(out) == "" {
			return "", false, nil
		}
		text, code, err := git("show", ref+":"+path)
		if err != nil || code != 0 {
			return "", false, fmt.Errorf("read %s on %s: git show failed (exit %d, %v)", path, ref, code, err)
		}
		return text, true, nil
	}
	text, found, err := show(checksFile)
	if err != nil {
		return nil, "", err
	}
	if found {
		var cmds []string
		for _, l := range strings.Split(text, "\n") {
			if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
				cmds = append(cmds, l)
			}
		}
		if len(cmds) > 0 {
			return cmds, core.LocalSourceFile, nil
		}
	}
	text, found, err = show("Makefile")
	if err != nil {
		return nil, "", err
	}
	if found && checkTarget.MatchString(text) {
		return []string{"make check"}, core.LocalSourceMake, nil
	}
	return nil, "", nil
}

// checkTarget finds a rule with the target check in a Makefile: "check:", "check: deps", "test check:", but
// not "check := x" or ".PHONY: check".
var checkTarget = regexp.MustCompile(`(?m)^(?:[^\s:#=][^:#=]*[ \t])?check(?:[ \t][^:#=]*)?:(?:[^=]|$)`)

// localRun is what the last local run of a pull request's checks found.
type localRun struct {
	source   string
	commands []string
	commit   string
	reason   string // why CI could not start, the forge's words
	ok       bool
	failed   string // the command that failed
	log      string // its output
}

// blockedReason joins the distinct reasons the forge gave for the blocked checks.
func blockedReason(checks []core.Check) string {
	var out []string
	seen := map[string]bool{}
	for _, c := range checks {
		if !c.Blocked {
			continue
		}
		r := strings.TrimSpace(c.BlockedReason)
		if r == "" {
			r = "the account cannot run checks"
		}
		if !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		return "the account cannot run checks"
	}
	return strings.Join(out, "; ")
}

// addChecksHint is the sentence on adding the file, for a pull request with nothing to run here.
func addChecksHint(base string) string {
	return fmt.Sprintf("add %s to %s with the commands that check it, one per line (or a check target to its Makefile), "+
		"or clear the account's block and re-run the checks; then land again", checksFile, base)
}

// runLocal runs the base branch's local checks in the worktree, in order, stopping at the first failure. It
// emits a check.finished per command and land.local_checks, and stops the containers the commands started.
// stop set: the pull request ends with it (nothing to run, a run that cannot be made, an interrupt).
func (x *pr) runLocal(checks []core.Check) (run *localRun, stop *result) {
	r := x.r
	reason := blockedReason(checks)
	if !r.d.Cfg.Land.KeepGoing() {
		setting := "land.keep_going_billing is off"
		if r.d.Cfg.Land.KeepGoingBilling == nil {
			setting = `land.ci_blocked is "wait"` // the older key decides
		}
		return nil, &result{verdict: core.VerdictWaiting, stage: core.StageCIBlocked, commit: x.head,
			reason: fmt.Sprintf("the checks cannot start on the forge (%s) and %s: "+
				"clear the account's block and re-run the checks, or turn land.keep_going_billing on; then land again", reason, setting)}
	}
	if r.isDraining() {
		res := x.interrupted()
		return nil, &res
	}
	var cmds []string
	var source string
	err := r.inMain(func() error {
		if err := r.fetch(x.p.Base); err != nil {
			return fmt.Errorf("fetch the base %s: %v", x.p.Base, err)
		}
		var err error
		cmds, source, err = localCommands(func(args ...string) (string, int, error) {
			out, _, code, err := r.d.Runner.Run(r.ctx, r.root, "git", args...)
			return out, code, err
		}, r.remote, x.p.Base)
		return err
	})
	if err != nil {
		return nil, &result{verdict: core.VerdictLeft, stage: core.StageCIBlocked, commit: x.head,
			reason: fmt.Sprintf("the checks cannot start on the forge (%s), and reading what to run here failed: %v", reason, err)}
	}
	if source == "" {
		return nil, &result{verdict: core.VerdictWaiting, stage: core.StageCIBlocked, commit: x.head,
			reason: fmt.Sprintf("the checks cannot start on the forge (%s) and %s has neither %s nor a Makefile with a check target; %s",
				reason, x.p.Base, checksFile, addChecksHint(x.p.Base))}
	}
	if r.d.Check == nil {
		return nil, &result{verdict: core.VerdictWaiting, stage: core.StageCIBlocked, commit: x.head,
			reason: fmt.Sprintf("the checks cannot start on the forge (%s) and this land cannot run checks here; "+
				"clear the account's block and re-run the checks, then land again", reason)}
	}
	if x.wt == "" {
		wt, head, err := x.worktree(false)
		if err != nil {
			if why, ok := asLeft(err); ok {
				return nil, &result{verdict: core.VerdictLeft, stage: core.StageWorktree, commit: x.head, reason: why, keep: true}
			}
			return nil, &result{verdict: core.VerdictFailed, stage: core.StageWorktree, reason: err.Error(), keep: true}
		}
		x.wt, x.before = wt, head
	}
	commit, err := x.git("rev-parse", "HEAD")
	if err != nil {
		return nil, &result{verdict: core.VerdictFailed, stage: core.StageWorktree, reason: err.Error(), keep: true}
	}
	timeout := r.d.Cfg.Land.LocalTimeout
	if timeout <= 0 {
		timeout = 30 * time.Minute
	}
	run = &localRun{source: source, commands: cmds, commit: commit, reason: reason, ok: true}
	r.say("#%d: the checks cannot start on the forge (%s); running %d command(s) from %s here", x.p.Number, reason, len(cmds), source)

	for {
		// With a Leaser the commands run inside a lease of the pull request (v2.0 SPEC §3).
		var h *hold
		if r.d.Leaser != nil {
			var ok bool
			var why string
			if h, ok, why = x.lease(); !ok {
				if why == "" {
					res := x.interrupted()
					return nil, &res
				}
				return nil, &result{verdict: core.VerdictFailed, stage: core.StageQueue, commit: x.head, reason: why}
			}
		}
		pressed := x.runCommands(run, cmds, timeout, h)
		if h != nil {
			if pressed {
				x.pressureEvent(h, 0)
			}
			h.release(0)
		}
		if !pressed {
			break
		}
		x.stopContainers()
		again, stop := x.pressured("local checks", commit)
		if stop != nil {
			return nil, stop
		}
		if !again {
			res := x.interrupted()
			return nil, &res
		}
		run.ok, run.failed, run.log = true, "", ""
	}
	x.stopContainers()
	x.ev(core.EvLandLocalChecks, core.LandLocalChecksData{PR: x.p.Number, Commit: commit, Source: source,
		Commands: cmds, OK: run.ok, Failed: run.failed})
	select {
	case <-r.stopCh:
		res := x.interrupted()
		return nil, &res
	default:
	}
	if run.ok {
		r.say("#%d: the local checks passed on %s", x.p.Number, commit)
	} else {
		r.say("#%d: the local check `%s` failed on %s", x.p.Number, run.failed, commit)
	}
	return run, nil
}

// runCommands runs the local commands in order, stopping at the first failure, and records the failure in run.
// pressed: the memory guard chose h's work to stop, and the commands were ended.
func (x *pr) runCommands(run *localRun, cmds []string, timeout time.Duration, h *hold) (pressed bool) {
	r := x.r
	var stopped <-chan struct{}
	if h != nil {
		stopped = h.stopped()
	}
	ctx, cancel := context.WithCancel(r.ctx)
	defer cancel()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-r.stopCh:
			cancel()
		case <-stopped:
			cancel()
		case <-done:
		}
	}()
	isPressed := func() bool {
		select {
		case <-stopped:
			return true
		default:
			return false
		}
	}
	for _, c := range cmds {
		if isPressed() {
			return true
		}
		start := r.d.Clock.Now()
		ok, log := r.d.Check(ctx, x.wt, []string{"sh", "-c", c}, timeout)
		x.ev(core.EvCheckFinished, core.CheckFinishedData{Name: c, OK: ok, Exit: exitOf(ok),
			DurationMS: r.d.Clock.Since(start).Milliseconds(), Log: logPath(log)})
		if isPressed() {
			return true
		}
		if !ok {
			run.ok, run.failed, run.log = false, c, log
			break
		}
	}
	return false
}

// exitOf is the exit status recorded for a local command: the Check function says only whether it passed.
func exitOf(ok bool) int {
	if ok {
		return 0
	}
	return 1
}

var logLine = regexp.MustCompile(`(?m)log: (\S+)\s*$`)

// logPath finds the log path `wavego check` printed, or "".
func logPath(out string) string {
	m := logLine.FindAllStringSubmatch(out, -1)
	if len(m) == 0 {
		return ""
	}
	return m[len(m)-1][1]
}

// stopContainers stops the containers the local commands started in the worktree, as after a session.
func (x *pr) stopContainers() {
	r := x.r
	if r.d.Docker == nil || !r.d.Docker.Available() {
		return
	}
	if n, err := r.d.Docker.Stop(x.wt, r.root); err != nil {
		r.warn(x.id, fmt.Sprintf("#%d: stopping the containers of %s after the local checks failed: %v", x.p.Number, x.wt, err))
	} else if n > 0 {
		r.say("#%d: stopped %d container(s) the local checks started", x.p.Number, n)
	}
}

// localComment is the comment a merge on local checks posts (v1.8 SPEC §4, M5).
func localComment(run *localRun) string {
	var cmds []string
	for _, c := range run.commands {
		cmds = append(cmds, "`"+c+"`")
	}
	return fmt.Sprintf("Merged on local checks. CI could not start: %s. Passed locally on %s: %s.",
		run.reason, run.commit, strings.Join(cmds, ", "))
}
