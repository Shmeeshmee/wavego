// Package syncmain brings a repository's main folder up to its remote's branch: switch, fetch and
// fast-forward, refusing whatever it would have to stash, discard, reset or force (v2.14 SPEC S1).
package syncmain

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// maxNamed is how many paths or commits a refusal names.
const maxNamed = 20

// Options are a sync's choices; Branch "" is the remote's default branch.
type Options struct{ Branch string }

// Result is what a sync did. MovedOff is the branch the main folder was on before ("" when it was already on
// Branch; "a detached HEAD" when it was on none). Before and After are the short commits of Branch before and
// after the fast-forward (Before is "" when the branch was Created from the remote's); Pulled is how many
// commits the fast-forward brought.
type Result struct {
	Branch, MovedOff, Before, After string
	Pulled                          int
	Created                         bool
}

// Text is the answer of `wavego sync` and wave_sync.
func (r Result) Text() string {
	var b strings.Builder
	switch {
	case r.MovedOff != "":
		fmt.Fprintf(&b, "moved the main folder off %s to %s", r.MovedOff, r.Branch)
	default:
		fmt.Fprintf(&b, "already on %s", r.Branch)
	}
	switch {
	case r.Created:
		fmt.Fprintf(&b, "; created %s to track the remote's, at %s", r.Branch, r.After)
	case r.Pulled == 0:
		fmt.Fprintf(&b, "; %s is up to date at %s, pulled 0 commits", r.Branch, r.After)
	default:
		word := "commits"
		if r.Pulled == 1 {
			word = "commit"
		}
		fmt.Fprintf(&b, "; %s %s -> %s, pulled %d %s", r.Branch, r.Before, r.After, r.Pulled, word)
	}
	return b.String()
}

// working are the statuses of a run that may still change its checkout.
var working = map[string]bool{core.RunRunning: true, core.RunDraining: true, core.RunWaiting: true}

// syncer is one sync of the main checkout.
type syncer struct {
	ctx    context.Context
	run    core.Runner
	main   string
	remote string
}

// Sync switches the main folder of repo to the branch, fetches and fast-forwards it to <remote>/<branch>. It
// refuses, changing nothing in the folder, when it finds changes, a merge, rebase or cherry-pick in progress,
// local commits not on the remote, a run or land working in the main folder, or no remote. It never stashes,
// discards, resets or forces.
func Sync(ctx context.Context, repo core.Repo, runner core.Runner, runs core.Store, o Options) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	main := repo.MainCheckout()
	s := &syncer{ctx: ctx, run: runner, main: main}
	at := repo.At(main)

	// What can be seen without the network, all named at once.
	var found []string
	remote, err := s.firstRemote()
	if err != nil {
		return Result{}, err
	}
	s.remote = remote
	if remote == "" {
		found = append(found, "the repository has no remote; add one with git remote add")
	}
	busy, err := s.workingRuns(runs)
	if err != nil {
		return Result{}, err
	}
	found = append(found, busy...)
	tracked, untracked, err := at.Dirty("")
	if err != nil {
		return Result{}, err
	}
	if n := len(tracked) + len(untracked); n > 0 {
		found = append(found, changesText(tracked, untracked))
	}
	for _, op := range s.inProgress() {
		found = append(found, "a "+op+" is in progress; finish or abort it")
	}
	if len(found) > 0 {
		return Result{}, refuse(main, found)
	}

	// Fetching changes only the remote-tracking refs, never the folder.
	if _, err := s.git("fetch", "--quiet", remote); err != nil {
		return Result{}, fmt.Errorf("sync %s: fetch %s: %w; check the network and the remote, then run again", main, remote, err)
	}
	branch := strings.TrimSpace(o.Branch)
	if branch == "" {
		branch = s.defaultBranch()
	}
	res := Result{Branch: branch}
	upstream := remote + "/" + branch
	if !s.refExists("refs/remotes/" + upstream) {
		return Result{}, refuse(main, []string{fmt.Sprintf("%s has no branch %s; give an existing branch", remote, branch)})
	}
	cur, err := at.Branch()
	if err != nil {
		return Result{}, err
	}
	if cur != branch {
		res.MovedOff = cur
		if cur == "" {
			res.MovedOff = "a detached HEAD"
		}
		if where, err := repo.CheckedOutAt(branch); err != nil {
			return Result{}, err
		} else if where != "" && !samePath(where, main) {
			return Result{}, refuse(main, []string{fmt.Sprintf("%s is checked out in %s; switch that folder off it first", branch, where)})
		}
	}

	res.Created = !s.refExists("refs/heads/" + branch)
	if !res.Created {
		local, err := s.lines("log", "--oneline", "--no-decorate", "refs/remotes/"+upstream+"..refs/heads/"+branch)
		if err != nil {
			return Result{}, fmt.Errorf("sync %s: compare %s with %s: %w", main, branch, upstream, err)
		}
		if len(local) > 0 {
			return Result{}, refuse(main, []string{localText(branch, upstream, local)})
		}
		if res.Before, err = at.Head("refs/heads/" + branch); err != nil {
			return Result{}, err
		}
	}

	// Switch, then fast-forward.
	switch {
	case res.Created:
		if _, err := s.git("switch", "--quiet", "--create", branch, "--track", upstream); err != nil {
			return Result{}, fmt.Errorf("sync %s: create %s from %s: %w; nothing was changed", main, branch, upstream, err)
		}
	case cur != branch:
		if err := at.Switch(branch); err != nil {
			return Result{}, fmt.Errorf("sync %s: %w", main, err)
		}
	}
	if !res.Created {
		if _, err := s.git("merge", "--ff-only", "--quiet", upstream); err != nil {
			moved := ""
			if res.MovedOff != "" {
				moved = fmt.Sprintf(" (the folder is now on %s, moved off %s)", branch, res.MovedOff)
			}
			return Result{}, fmt.Errorf("sync %s: fast-forward %s to %s: %w%s; fix the cause, then run again", main, branch, upstream, err, moved)
		}
	}
	if res.After, err = at.Head("HEAD"); err != nil {
		return Result{}, err
	}
	if !res.Created {
		out, err := s.git("rev-list", "--count", res.Before+".."+res.After)
		if err != nil {
			return Result{}, fmt.Errorf("sync %s: count the commits pulled: %w", main, err)
		}
		res.Pulled, _ = strconv.Atoi(out)
	}
	return res, nil
}

// refuse is the error of a sync that changed nothing, naming what it found.
func refuse(main string, found []string) error {
	return fmt.Errorf("sync refused, nothing was changed in %s: %s", main, strings.Join(found, "; "))
}

func changesText(tracked, untracked []string) string {
	all := append(append([]string{}, tracked...), untracked...)
	named := all
	more := ""
	if len(named) > maxNamed {
		named, more = named[:maxNamed], fmt.Sprintf(" and %d more", len(all)-maxNamed)
	}
	return fmt.Sprintf("%d changed files (%d tracked, %d untracked): %s%s; commit or clean them first",
		len(all), len(tracked), len(untracked), strings.Join(named, ", "), more)
}

func localText(branch, upstream string, commits []string) string {
	named := commits
	more := ""
	if len(named) > maxNamed {
		named, more = named[:maxNamed], fmt.Sprintf(" and %d more", len(commits)-maxNamed)
	}
	return fmt.Sprintf("%s has %d local commits not on %s: %s%s; push or move them, sync never resets",
		branch, len(commits), upstream, strings.Join(named, ", "), more)
}

// workingRuns names each run or land of the repository that is working and whose checkout is the main
// folder. A run whose state cannot be read counts as working there, as a run before v2.11 does.
func (s *syncer) workingRuns(runs core.Store) ([]string, error) {
	if runs == nil {
		return nil, nil
	}
	sums, err := runs.Runs(core.RunFilter{})
	if err != nil {
		return nil, fmt.Errorf("sync %s: read the runs: %w", s.main, err)
	}
	var out []string
	for _, sum := range sums {
		if !working[sum.Status] || !samePath(sum.Repo, s.main) {
			continue
		}
		shared := true
		if r, err := runs.OpenRun(sum.ID); err == nil {
			if st, err := r.State(); err == nil && st.Checkout.Path != "" {
				shared = st.Checkout.Shared || samePath(st.Checkout.Path, s.main)
			}
		}
		if !shared {
			continue
		}
		kind := "run"
		if sum.Kind == "land" {
			kind = "land"
		}
		out = append(out, fmt.Sprintf("the %s %s (%s) is working in the main folder; wait for it to end or stop it", kind, sum.ID, sum.Status))
	}
	return out, nil
}

// inProgress names the operations left unfinished in the main folder.
func (s *syncer) inProgress() []string {
	var out []string
	for _, c := range []struct{ path, op string }{
		{"MERGE_HEAD", "merge"},
		{"rebase-merge", "rebase"},
		{"rebase-apply", "rebase"},
		{"CHERRY_PICK_HEAD", "cherry-pick"},
		{"REVERT_HEAD", "revert"},
	} {
		p, err := s.git("rev-parse", "--path-format=absolute", "--git-path", c.path)
		if err != nil || p == "" {
			continue
		}
		if _, err := os.Stat(p); err == nil && !contains(out, c.op) {
			out = append(out, c.op)
		}
	}
	return out
}

// firstRemote is "origin" when it exists, else the first remote, else "".
func (s *syncer) firstRemote() (string, error) {
	rs, err := s.lines("remote")
	if err != nil {
		return "", fmt.Errorf("sync %s: list the remotes: %w", s.main, err)
	}
	if contains(rs, "origin") {
		return "origin", nil
	}
	if len(rs) > 0 {
		return rs[0], nil
	}
	return "", nil
}

// defaultBranch is the branch <remote>/HEAD points at, else "main".
func (s *syncer) defaultBranch() string {
	out, err := s.git("symbolic-ref", "--quiet", "--short", "refs/remotes/"+s.remote+"/HEAD")
	if err == nil {
		if b := strings.TrimPrefix(out, s.remote+"/"); b != "" && b != out {
			return b
		}
	}
	return "main"
}

func (s *syncer) refExists(ref string) bool {
	_, _, code, err := s.run.Run(s.ctx, s.main, "git", "show-ref", "--verify", "--quiet", ref)
	return err == nil && code == 0
}

func (s *syncer) lines(args ...string) ([]string, error) {
	out, err := s.git(args...)
	if err != nil {
		return nil, err
	}
	var ls []string
	for _, l := range strings.Split(out, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			ls = append(ls, l)
		}
	}
	return ls, nil
}

// git runs git in the main checkout and returns its trimmed stdout.
func (s *syncer) git(args ...string) (string, error) {
	stdout, stderr, code, err := s.run.Run(s.ctx, s.main, "git", args...)
	if err != nil {
		return "", fmt.Errorf("run git %s: %w; check that git is installed and on PATH", strings.Join(args, " "), err)
	}
	if code != 0 {
		return "", fmt.Errorf("git %s exited %d: %s", strings.Join(args, " "), code, strings.TrimSpace(stderr))
	}
	return strings.TrimSpace(stdout), nil
}

func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return canon(a) == canon(b)
}

func canon(p string) string {
	p = filepath.Clean(p)
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}
