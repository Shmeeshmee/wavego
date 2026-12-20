// Package gitx is everything wavego does with git. Every git command goes through a core.Runner.
package gitx

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// Open opens the repository that contains dir, running git through core.ExecRunner.
func Open(dir string) (core.Repo, error) { return OpenWith(dir, core.ExecRunner{}) }

// OpenWith opens the repository that contains dir, running git through r (tests pass a core.FakeRunner).
func OpenWith(dir string, r core.Runner) (core.Repo, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve %s: %w; pass an existing folder", dir, err)
	}
	g := &repo{run: r}
	out, err := g.git(abs, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-common-dir")
	if err != nil {
		return nil, fmt.Errorf("%s is not inside a git work tree (%v); run wavego from the main checkout of a repository", abs, err)
	}
	lines := splitLines(out)
	if len(lines) != 2 {
		return nil, fmt.Errorf("git rev-parse in %s gave %q; check that git 2.31 or newer is installed", abs, out)
	}
	g.root, g.common = clean(lines[0]), clean(lines[1])
	g.main = g.common
	if filepath.Base(g.common) == ".git" {
		g.main = filepath.Dir(g.common)
	}
	return g, nil
}

type repo struct {
	run    core.Runner
	root   string // top level of the work tree Open was given
	common string // the shared .git folder
	main   string // the main checkout
}

// git runs git in dir and returns its trimmed stdout; a non-zero exit is an error carrying stderr.
func (g *repo) git(dir string, args ...string) (string, error) {
	out, code, err := g.gitExit(dir, args...)
	if err != nil {
		return out, err
	}
	if code != 0 {
		return out, fmt.Errorf("git %s exited %d", strings.Join(args, " "), code)
	}
	return out, nil
}

// gitExit runs git in dir and returns stdout and the exit status; err is set when git could not run.
func (g *repo) gitExit(dir string, args ...string) (string, int, error) {
	stdout, stderr, code, err := g.run.Run(context.Background(), dir, "git", args...)
	if err != nil {
		return stdout, code, fmt.Errorf("run git %s: %w; check that git is installed and on PATH", strings.Join(args, " "), err)
	}
	if code != 0 {
		if s := strings.TrimSpace(stderr); s != "" {
			return strings.TrimSpace(stdout), code, &gitError{args: args, code: code, stderr: s}
		}
	}
	return strings.TrimSpace(stdout), code, nil
}

// gitError is a git command that exited non-zero with a message.
type gitError struct {
	args   []string
	code   int
	stderr string
}

func (e *gitError) Error() string {
	return fmt.Sprintf("git %s exited %d: %s", strings.Join(e.args, " "), e.code, e.stderr)
}

// Root returns the top level of the work tree the repository was opened in.
func (g *repo) Root() string { return g.root }

// Name returns the folder name of the main checkout.
func (g *repo) Name() string { return filepath.Base(g.main) }

// CommonDir returns the absolute path of the shared .git folder.
func (g *repo) CommonDir() string { return g.common }

// IsMainCheckout reports whether Root is the main checkout rather than a linked worktree.
func (g *repo) IsMainCheckout() (bool, error) {
	out, err := g.git(g.root, "rev-parse", "--path-format=absolute", "--git-dir")
	if err != nil {
		return false, err
	}
	return clean(out) == g.common, nil
}

// Branch returns the branch checked out in Root, or "" on a detached HEAD.
func (g *repo) Branch() (string, error) { return g.branchAt(g.root) }

func (g *repo) branchAt(dir string) (string, error) {
	out, code, err := g.gitExit(dir, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		var ge *gitError
		if errors.As(err, &ge) && code == 1 {
			return "", nil
		}
		return "", err
	}
	if code != 0 {
		return "", nil
	}
	return out, nil
}

// Head returns the short hash of ref ("HEAD" for the checked-out commit).
func (g *repo) Head(ref string) (string, error) { return g.headAt(g.root, ref) }

func (g *repo) headAt(dir, ref string) (string, error) {
	out, err := g.git(dir, "rev-parse", "--short", "--verify", "--quiet", ref+"^{commit}")
	if err != nil || out == "" {
		return "", fmt.Errorf("%s is not a commit in %s; check the name of the branch or commit", ref, dir)
	}
	return out, nil
}

// Dirty lists the changed tracked files and the untracked files of dir ("" for Root); ignored files are left out.
func (g *repo) Dirty(dir string) (tracked, untracked []string, err error) {
	if dir == "" {
		dir = g.root
	}
	stdout, stderr, code, rerr := g.run.Run(context.Background(), dir, "git", "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if rerr != nil || code != 0 {
		return nil, nil, fmt.Errorf("git status in %s failed (exit %d: %s %v); check that the folder is a git work tree", dir, code, strings.TrimSpace(stderr), rerr)
	}
	fields := strings.Split(stdout, "\x00")
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		if len(f) < 4 {
			continue
		}
		xy, path := f[:2], f[3:]
		if xy == "??" {
			untracked = append(untracked, path)
			continue
		}
		tracked = append(tracked, path)
		if xy[0] == 'R' || xy[0] == 'C' {
			i++ // the original path of a rename or copy follows
		}
	}
	return tracked, untracked, nil
}

// WorktreePath returns ../<repo>-<prefix>-<pkg> beside the main checkout.
func (g *repo) WorktreePath(prefix string, id core.PackageID) string {
	return filepath.Join(filepath.Dir(g.main), g.Name()+"-"+prefix+"-"+string(id))
}

// WorktreeBranch returns wt/<prefix>/<pkg>.
func (g *repo) WorktreeBranch(prefix string, id core.PackageID) string {
	return "wt/" + prefix + "/" + string(id)
}

// IsWorktree reports whether path is the top level of a linked worktree of this repository.
func (g *repo) IsWorktree(path string) bool {
	abs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	if st, err := os.Stat(abs); err != nil || !st.IsDir() {
		return false
	}
	out, err := g.git(abs, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-common-dir", "--git-dir")
	if err != nil {
		return false
	}
	l := splitLines(out)
	if len(l) != 3 {
		return false
	}
	top, common, gitDir := clean(l[0]), clean(l[1]), clean(l[2])
	return top == clean(abs) && common == g.common && gitDir != g.common
}

// EnsureWorktree creates the package's worktree on its branch (branching from `from` when the branch is new),
// or reuses it when it already exists. A folder at the path that is not a worktree of this repository is refused.
func (g *repo) EnsureWorktree(prefix string, id core.PackageID, from string) (string, bool, error) {
	path := g.WorktreePath(prefix, id)
	branch := g.WorktreeBranch(prefix, id)
	if _, err := os.Lstat(path); err == nil {
		if g.IsWorktree(path) {
			return path, false, nil
		}
		return path, false, fmt.Errorf("%s exists and is not a worktree of %s; move or remove that folder, then run again", path, g.main)
	}
	// A worktree deleted by hand stays registered until pruned; prune so the path can be used again.
	if _, err := g.git(g.main, "worktree", "prune"); err != nil {
		return path, false, err
	}
	var err error
	if g.refExists("refs/heads/" + branch) {
		_, err = g.git(g.main, "worktree", "add", path, branch)
	} else {
		if from == "" {
			from = "HEAD"
		}
		_, err = g.git(g.main, "worktree", "add", "-b", branch, path, from)
	}
	if err != nil {
		return path, false, fmt.Errorf("create worktree %s on %s: %w; fix the cause, then run again", path, branch, err)
	}
	return path, true, nil
}

// MainCheckout returns the folder of the main checkout, whatever folder the Repo was opened in.
func (g *repo) MainCheckout() string { return g.main }

// RunCheckoutPath returns ../<repo>-<prefix>-run beside the main checkout.
func (g *repo) RunCheckoutPath(prefix string) string {
	return filepath.Join(filepath.Dir(g.main), g.Name()+"-"+prefix+"-run")
}

// CheckedOutAt returns the folder where branch is checked out (the main checkout or any worktree), "" when
// it is checked out nowhere.
func (g *repo) CheckedOutAt(branch string) (string, error) {
	if branch == "" {
		return "", nil
	}
	out, err := g.git(g.main, "worktree", "list", "--porcelain")
	if err != nil {
		return "", fmt.Errorf("list the worktrees of %s: %w; check that git works in that folder", g.main, err)
	}
	var cur string
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			cur = strings.TrimPrefix(line, "worktree ")
		case line == "branch refs/heads/"+branch:
			if cur != "" {
				return clean(cur), nil
			}
		}
	}
	return "", nil
}

// EnsureRunCheckout makes branch from `from` when it does not exist ("HEAD" of the main checkout when from is
// ""), then adds the run checkout on it, or reuses it. A folder at the path that is not a worktree of this
// repository on branch is refused.
func (g *repo) EnsureRunCheckout(prefix, branch, from string) (string, bool, error) {
	path := g.RunCheckoutPath(prefix)
	if _, err := os.Lstat(path); err == nil {
		if !g.IsWorktree(path) {
			return path, false, fmt.Errorf("%s exists and is not a worktree of %s; move or remove that folder, then run again", path, g.main)
		}
		b, err := g.branchAt(path)
		if err != nil {
			return path, false, err
		}
		if b != branch {
			on := b
			if on == "" {
				on = "a detached HEAD"
			}
			return path, false, fmt.Errorf("%s is a worktree of %s on %s, not on %s; switch that folder to %s or remove it, then run again",
				path, g.main, on, branch, branch)
		}
		return path, false, nil
	}
	// A worktree deleted by hand stays registered until pruned; prune so the path can be used again.
	if _, err := g.git(g.main, "worktree", "prune"); err != nil {
		return path, false, err
	}
	var err error
	if g.BranchExists(branch) {
		_, err = g.git(g.main, "worktree", "add", path, branch)
	} else {
		if from == "" {
			from = "HEAD"
		}
		_, err = g.git(g.main, "worktree", "add", "-b", branch, path, from)
	}
	if err != nil {
		return path, false, fmt.Errorf("create the run checkout %s on %s: %w; fix the cause, then run again", path, branch, err)
	}
	return path, true, nil
}

// At returns a Repo on the same repository whose Root is dir: Dirty(""), Branch, Head, Switch, Merge,
// MergeInProgress, AbortMerge and ResetHard then work in dir.
func (g *repo) At(dir string) core.Repo {
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = dir
	}
	return &repo{run: g.run, root: clean(abs), common: g.common, main: g.main}
}

func (g *repo) refExists(ref string) bool {
	_, code, err := g.gitExit(g.main, "show-ref", "--verify", "--quiet", ref)
	return err == nil && code == 0
}

// Inspect says whether the package's worktree is ready to integrate: it exists, is on its branch, is clean,
// and its branch has at least one commit beyond baseHead.
func (g *repo) Inspect(prefix string, id core.PackageID, baseHead string) (core.Verdict, error) {
	path := g.WorktreePath(prefix, id)
	branch := g.WorktreeBranch(prefix, id)
	if !g.IsWorktree(path) {
		return core.Verdict{Stage: core.StageWorktree, Reason: fmt.Sprintf("worktree %s is missing or not a worktree of this repository", path)}, nil
	}
	head, _ := g.headAt(path, "HEAD")
	cur, err := g.branchAt(path)
	if err != nil {
		return core.Verdict{}, err
	}
	if cur != branch {
		what := "branch " + cur
		if cur == "" {
			what = "a detached HEAD"
		}
		return core.Verdict{Stage: core.StageVerify, Commit: head, Reason: fmt.Sprintf("worktree %s is on %s, not %s", path, what, branch)}, nil
	}
	tracked, untracked, err := g.Dirty(path)
	if err != nil {
		return core.Verdict{}, err
	}
	if n := len(tracked) + len(untracked); n > 0 {
		return core.Verdict{Stage: core.StageVerify, Commit: head, Reason: fmt.Sprintf("worktree %s is dirty: %d uncommitted files (%d tracked, %d untracked)", path, n, len(tracked), len(untracked))}, nil
	}
	out, err := g.git(path, "rev-list", "--count", baseHead+"..HEAD")
	if err != nil {
		return core.Verdict{}, fmt.Errorf("count commits of %s beyond %s: %w; check the batch's starting commit", branch, baseHead, err)
	}
	n, err := strconv.Atoi(out)
	if err != nil {
		return core.Verdict{}, fmt.Errorf("git rev-list --count gave %q; check the git installation", out)
	}
	if n == 0 {
		return core.Verdict{Stage: core.StageVerify, Commit: head, Reason: fmt.Sprintf("branch %s has no commit beyond the base %s", branch, baseHead)}, nil
	}
	return core.Verdict{Ready: true, Commit: head}, nil
}

// RemoveWorktree removes a clean worktree; git refuses one with uncommitted files. The branch stays.
func (g *repo) RemoveWorktree(path string) error {
	if _, err := g.git(g.main, "worktree", "remove", path); err != nil {
		return fmt.Errorf("remove worktree %s: %w; commit or clean it by hand, then run again", path, err)
	}
	return nil
}

// WaveWorktrees returns the paths of the linked worktrees of this repository whose branch is under wt/.
func (g *repo) WaveWorktrees() ([]string, error) {
	out, err := g.git(g.main, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var paths []string
	var cur string
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			cur = strings.TrimPrefix(line, "worktree ")
		case strings.HasPrefix(line, "branch refs/heads/wt/"):
			if cur != "" && clean(cur) != g.main {
				paths = append(paths, cur)
			}
		}
	}
	return paths, nil
}

// MergeInProgress reports whether Root has an unfinished merge.
func (g *repo) MergeInProgress() bool {
	_, code, err := g.gitExit(g.root, "rev-parse", "--quiet", "--verify", "MERGE_HEAD")
	return err == nil && code == 0
}

// AbortMerge aborts the merge in progress in Root.
func (g *repo) AbortMerge() error {
	if _, err := g.git(g.root, "merge", "--abort"); err != nil {
		return fmt.Errorf("abort the merge in %s: %w; resolve it by hand with git merge --abort", g.root, err)
	}
	return nil
}

// Switch checks out branch in Root. It refuses a dirty tree: any changed tracked or untracked file.
func (g *repo) Switch(branch string) error {
	tracked, untracked, err := g.Dirty(g.root)
	if err != nil {
		return err
	}
	if n := len(tracked) + len(untracked); n > 0 {
		return fmt.Errorf("cannot switch %s to %s: %d uncommitted files (%d tracked, %d untracked); commit or clean them first",
			g.root, branch, n, len(tracked), len(untracked))
	}
	if _, err := g.git(g.root, "switch", "--quiet", branch); err != nil {
		return fmt.Errorf("switch %s to %s: %w; check that the branch exists", g.root, branch, err)
	}
	return nil
}

// Merge merges ref into the branch checked out in Root with a merge commit (--no-ff) and message. On a
// conflict it aborts the merge, so none is left in progress, and returns an error.
func (g *repo) Merge(ref, message string) error {
	_, err := g.git(g.root, "merge", "--no-ff", "--no-edit", "-m", message, ref)
	if err == nil {
		return nil
	}
	if g.MergeInProgress() {
		if aerr := g.AbortMerge(); aerr != nil {
			return fmt.Errorf("merge %s into %s: %w; and %v", ref, g.root, err, aerr)
		}
		return fmt.Errorf("merge %s into %s conflicts (merge aborted): %w; merge it by hand", ref, g.root, err)
	}
	return fmt.Errorf("merge %s into %s: %w; check that %s exists and the tree is clean", ref, g.root, err, ref)
}

// BranchExists reports whether the local branch name exists.
func (g *repo) BranchExists(name string) bool { return name != "" && g.refExists("refs/heads/"+name) }

// ResetHard resets the branch checked out in Root to ref, discarding changes; used by rollback only.
func (g *repo) ResetHard(ref string) error {
	if _, err := g.git(g.root, "reset", "--hard", ref); err != nil {
		return fmt.Errorf("reset %s to %s: %w; check that the commit exists", g.root, ref, err)
	}
	return nil
}

// Log returns one line per commit in from..to (all of to when from is ""), newest first.
func (g *repo) Log(from, to string) ([]string, error) {
	rng := to
	if from != "" {
		rng = from + ".." + to
	}
	out, err := g.git(g.root, "log", "--oneline", "--no-decorate", rng)
	if err != nil {
		return nil, fmt.Errorf("list commits %s: %w; check both commits exist", rng, err)
	}
	return splitLines(out), nil
}

// HasRemote reports whether the repository has any remote.
func (g *repo) HasRemote() bool { return g.remote() != "" }

// remote returns "origin" when it exists, else the first remote, else "".
func (g *repo) remote() string {
	out, err := g.git(g.root, "remote")
	if err != nil {
		return ""
	}
	rs := splitLines(out)
	for _, r := range rs {
		if r == "origin" {
			return r
		}
	}
	if len(rs) > 0 {
		return rs[0]
	}
	return ""
}

// Contains reports whether commit is reachable from ref.
func (g *repo) Contains(ref, commit string) bool {
	_, code, err := g.gitExit(g.root, "merge-base", "--is-ancestor", commit, ref)
	return err == nil && code == 0
}

// SetBranch points branch name at commit, creating it when needed; git refuses a branch that is checked out.
func (g *repo) SetBranch(name, commit string) error {
	if _, err := g.git(g.root, "branch", "--force", name, commit); err != nil {
		return fmt.Errorf("set branch %s to %s: %w; check out another branch first if it is checked out", name, commit, err)
	}
	return nil
}

// Push pushes branch to the remote and sets its upstream. It never forces.
func (g *repo) Push(branch string) error {
	r := g.remote()
	if r == "" {
		return fmt.Errorf("the repository %s has no remote; add one with git remote add, or run without push", g.main)
	}
	if _, err := g.git(g.root, "push", "--set-upstream", r, "refs/heads/"+branch+":refs/heads/"+branch); err != nil {
		return fmt.Errorf("push %s to %s: %w; if the remote moved, pull and merge it, then run again", branch, r, err)
	}
	return nil
}

func splitLines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// clean returns p cleaned, with symbolic links resolved when it exists.
func clean(p string) string {
	p = filepath.Clean(p)
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

// CheckpointMarker is in the subject of every checkpoint commit: the verify step knows a checkpoint by it.
const CheckpointMarker = "wavego checkpoint ("

// Checkpoint commits every change of the worktree dir that .gitignore does not exclude, with message, and
// returns the short hash of the commit; made is false when there was nothing to commit (v2.5 SPEC §3). It
// never pushes and never amends. The commit skips the repository's hooks: a checkpoint saves unfinished
// work, which a hook may rightly refuse. Without a configured identity the commit is made as wavego.
func Checkpoint(dir, message string) (commit string, made bool, err error) {
	return checkpointWith(core.ExecRunner{}, dir, message)
}

func checkpointWith(r core.Runner, dir, message string) (string, bool, error) {
	g := &repo{run: r}
	if _, err := g.git(dir, "add", "--all", "--", "."); err != nil {
		return "", false, fmt.Errorf("checkpoint: stage the changes of %s: %w; commit them by hand", dir, err)
	}
	_, code, err := g.gitExit(dir, "diff", "--cached", "--quiet")
	if err != nil && code != 1 {
		return "", false, fmt.Errorf("checkpoint: compare %s with its last commit: %w; commit the changes by hand", dir, err)
	}
	if code == 0 {
		return "", false, nil
	}
	args := []string{"commit", "--no-verify", "--quiet", "--message", message}
	if out, _, _ := g.gitExit(dir, "config", "user.email"); out == "" {
		args = append([]string{"-c", "user.name=wavego", "-c", "user.email=wavego@localhost"}, args...)
	}
	if _, err := g.git(dir, args...); err != nil {
		return "", false, fmt.Errorf("checkpoint: commit the changes of %s: %w; commit them by hand", dir, err)
	}
	head, err := g.headAt(dir, "HEAD")
	if err != nil {
		return "", true, err
	}
	return head, true, nil
}
