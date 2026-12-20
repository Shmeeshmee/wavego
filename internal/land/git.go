package land

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// git runs git in the pull request's worktree and returns its trimmed output; a non-zero exit is an error.
func (x *pr) git(args ...string) (string, error) {
	return x.r.gitIn(x.wt, args...)
}

// gitIn runs git in dir through the runner. The main checkout is only ever asked, never switched or changed.
func (r *runner) gitIn(dir string, args ...string) (string, error) {
	out, errOut, code, err := r.d.Runner.Run(r.ctx, dir, "git", args...)
	if err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	if code != 0 {
		return strings.TrimSpace(out), fmt.Errorf("git %s exited %d: %s", strings.Join(args, " "), code, strings.TrimSpace(errOut))
	}
	return strings.TrimSpace(out), nil
}

// leftError is a reason the pull request is left as it is (verdict left), not a failure of wavego.
type leftError struct{ reason string }

func (e *leftError) Error() string { return e.reason }

// fetch brings the remote's copy of branch into refs/remotes/<remote>/<branch>, in the main checkout.
func (r *runner) fetch(branch string) error {
	refspec := "+refs/heads/" + branch + ":refs/remotes/" + r.remote + "/" + branch
	_, err := r.gitIn(r.root, "fetch", r.remote, refspec)
	return err
}

// worktree makes (or reuses) the worktree of the pull request at ../<repo>-land-<number>, detached at the
// head of its branch on the remote (v1.8 SPEC §2): no local branch is created, checked out or moved, so the
// branch may be checked out anywhere else, the main folder included. With conflict the base is fetched too,
// for the session to merge. It returns the path and the head. A worktree an earlier land left is reused when
// it is clean and has no commit the remote lacks; otherwise the error is a *leftError with the reason.
func (x *pr) worktree(conflict bool) (path, head string, err error) {
	r := x.r
	path = r.d.Repo.WorktreePath(core.LandPrefix, core.PackageID(strconv.Itoa(x.p.Number)))
	branch, remoteRef := x.p.Head, r.remote+"/"+x.p.Head
	r.mainMu.Lock()
	defer r.mainMu.Unlock()
	if err := r.fetch(branch); err != nil {
		return "", "", fmt.Errorf("fetch %s: %v; check the remote and the branch of #%d", branch, err, x.p.Number)
	}
	if conflict {
		if err := r.fetch(x.p.Base); err != nil {
			return "", "", fmt.Errorf("fetch the base %s: %v", x.p.Base, err)
		}
	}
	created := false
	if _, statErr := os.Lstat(path); statErr == nil {
		if !r.d.Repo.IsWorktree(path) {
			return "", "", &leftError{fmt.Sprintf("%s exists and is not a worktree of %s; move or remove that folder, then land again", path, r.root)}
		}
		tracked, untracked, err := r.d.Repo.Dirty(path)
		if err != nil {
			return "", "", err
		}
		if len(tracked)+len(untracked) > 0 {
			return "", "", &leftError{fmt.Sprintf("the worktree %s from an earlier land has uncommitted changes; commit or remove them, then land again", path)}
		}
		// Reset to the pull request's head only when nothing there is missing from the remote.
		out, err := r.gitIn(path, "rev-list", "--count", "HEAD", "--not", "--remotes="+r.remote)
		if err != nil {
			return "", "", fmt.Errorf("count the commits of %s the remote lacks: %v", path, err)
		}
		if n, _ := strconv.Atoi(strings.TrimSpace(out)); n > 0 {
			return "", "", &leftError{fmt.Sprintf("the worktree %s from an earlier land has %d commit(s) the remote does not have; "+
				"push them to %s or remove that worktree, then land again", path, n, branch)}
		}
		if _, err := r.gitIn(path, "checkout", "--quiet", "--detach", remoteRef); err != nil {
			return "", "", fmt.Errorf("bring the worktree %s to the head of %s: %v", path, branch, err)
		}
	} else {
		if _, err := r.gitIn(r.root, "worktree", "prune"); err != nil {
			return "", "", err
		}
		if _, err := r.gitIn(r.root, "worktree", "add", "--detach", path, remoteRef); err != nil {
			return "", "", fmt.Errorf("make the worktree %s of %s: %v", path, branch, err)
		}
		created = true
	}
	x.wt = path
	head, err = x.git("rev-parse", "HEAD")
	if err != nil {
		return "", "", err
	}
	x.ev(core.EvPkgWorktree, core.PkgWorktreeData{Path: path, Branch: branch, Created: created})
	return path, head, nil
}

// fetchBase brings the remote's copy of the base in, for a conflict round in a worktree made earlier.
func (x *pr) fetchBase() error {
	return x.r.inMain(func() error { return x.r.fetch(x.p.Base) })
}

// push pushes the worktree's HEAD to the pull request's branch by name (v1.8 SPEC §2). It never forces: a
// branch that moved on the remote refuses the push, and the error is a *leftError with the reason.
func (x *pr) push() error {
	r := x.r
	return r.inMain(func() error {
		_, err := x.git("push", r.remote, "HEAD:refs/heads/"+x.p.Head)
		if err == nil {
			return nil
		}
		if refused(err.Error()) {
			return &leftError{fmt.Sprintf("the push to %s was refused: the branch moved on the remote since the land read it (%v); "+
				"wavego never forces a push; land again to start from the new head", x.p.Head, err)}
		}
		return fmt.Errorf("push to %s: %v", x.p.Head, err)
	})
}

// refused reports whether git's message says the remote refused the push because the branch moved.
func refused(msg string) bool {
	msg = strings.ToLower(msg)
	for _, p := range []string{"rejected", "non-fast-forward", "fetch first", "stale info", "updates were rejected"} {
		if strings.Contains(msg, p) {
			return true
		}
	}
	return false
}

// mainBehind says, when the main folder has the pull request's branch checked out, that its copy is now
// behind the remote, and how to bring it up. It says it once per pull request.
func (x *pr) mainBehind() {
	r := x.r
	if x.saidBehind {
		return
	}
	var cur string
	_ = r.inMain(func() (err error) { cur, err = r.d.Repo.Branch(); return err })
	if cur == "" || cur != x.p.Head {
		return
	}
	x.saidBehind = true
	r.warn(x.id, fmt.Sprintf("#%d: the main folder %s has %s checked out, and its copy is now behind the remote; "+
		"bring it up with `git pull --ff-only` there", x.p.Number, r.root, x.p.Head))
}

// conflictFiles lists the files that conflict between the base and the worktree's HEAD, best effort.
func (x *pr) conflictFiles() []string {
	if x.wt == "" {
		return nil
	}
	out, _, _, err := x.r.d.Runner.Run(x.r.ctx, x.wt, "git", "merge-tree", "--write-tree", "--name-only", "--no-messages",
		x.r.remote+"/"+x.p.Base, "HEAD")
	if err != nil {
		return nil
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	var files []string
	for _, l := range lines[min(1, len(lines)):] { // the first line is the tree
		if l = strings.TrimSpace(l); l != "" {
			files = append(files, l)
		}
	}
	return files
}

// asLeft turns a *leftError into its reason.
func asLeft(err error) (string, bool) {
	var le *leftError
	if errors.As(err, &le) {
		return le.reason, true
	}
	return "", false
}
