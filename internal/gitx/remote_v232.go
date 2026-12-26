package gitx

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// remoteWait is how long RemoteHead waits for the remote to answer.
const remoteWait = 30 * time.Second

// RemoteHead returns the commit branch has on the remote, asked now; ok is false when the remote has no such
// branch. It fetches nothing: the commit may not be in this repository.
func (g *repo) RemoteHead(branch string) (commit string, ok bool, err error) {
	r := g.remote()
	if r == "" {
		return "", false, fmt.Errorf("the repository %s has no remote; add one with git remote add, or run without push", g.main)
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteWait)
	defer cancel()
	ref := "refs/heads/" + branch
	stdout, stderr, code, err := g.run.Run(ctx, g.root, "git", "ls-remote", "--heads", r, ref)
	if err != nil {
		return "", false, fmt.Errorf("read %s of %s: %w", branch, r, err)
	}
	if code != 0 {
		return "", false, fmt.Errorf("read %s of %s: git ls-remote exited %d: %s", branch, r, code, oneLine(stderr))
	}
	for _, l := range splitLines(stdout) {
		// ls-remote matches the end of a ref's name, so the whole name is compared.
		if f := strings.Fields(l); len(f) == 2 && f[1] == ref {
			return f[0], true, nil
		}
	}
	return "", false, nil
}

// CheckRemoteBranch looks, before a run starts, whether the remote already has branch with commits the run
// would not push (v2.32 SPEC S7). tips are what the run would push from: a remote branch that is an ancestor
// of one of them, such as the run's own earlier push, is no clash. It returns the refusal as err, and as
// warning why the remote could not be read, which refuses nothing.
func CheckRemoteBranch(repo core.Repo, branch string, tips ...string) (warning string, err error) {
	commit, ok, rerr := repo.RemoteHead(branch)
	if rerr != nil {
		return fmt.Sprintf("the remote could not be read, so nobody knows whether %s is taken there: %v", branch, rerr), nil
	}
	if !ok {
		return "", nil
	}
	for _, t := range tips {
		if t != "" && repo.Contains(t, commit) {
			return "", nil
		}
	}
	return "", fmt.Errorf("the remote has a branch %s already, with commits this plan's run does not have, so its push would be refused; "+
		"give the plan another `# prefix:`, or rename the remote branch", branch)
}

// oneLine is s with every run of white space, line ends too, as one space.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
