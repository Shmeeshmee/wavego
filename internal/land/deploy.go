package land

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// deployWait bounds `wavego deploy --detach`, which returns once the background deploy named its run.
const deployWait = 3 * time.Minute

// startDeploy runs `wavego deploy --commit <sha> --detach` in the repository root and returns what it
// printed; tests replace it.
var startDeploy = func(ctx context.Context, root, sha string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("find the wavego binary: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, deployWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "deploy", "--commit", sha, "--detach")
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// deploy starts the deploy of the land's last merge into the repository's default branch when the
// repository is in deploy.targets (v2.18 D3), once, after the land's own run has finished. A merge into any
// other branch does not deploy.
func (r *runner) deploy() {
	if _, ok := r.d.Cfg.Deploy.TargetOf(r.root); !ok {
		return
	}
	def := r.defaultBranch()
	if def == "" {
		return
	}
	merged := false
	for _, p := range r.prs {
		merged = merged || r.into(p.Number) == def
	}
	if !merged {
		return
	}
	var sha string
	err := r.inMain(func() error {
		if _, err := r.gitIn(r.root, "fetch", "--quiet", r.remote, def); err != nil {
			return err
		}
		var err error
		sha, err = r.gitIn(r.root, "rev-parse", "--verify", r.remote+"/"+def+"^{commit}")
		return err
	})
	if err != nil || sha == "" {
		r.say("warning: the deploy of the merge into %s did not start: cannot read %s/%s (%v); run `wavego deploy`", def, r.remote, def, err)
		return
	}
	out, err := startDeploy(context.WithoutCancel(r.ctx), r.root, sha)
	if err != nil {
		r.say("warning: the deploy of %s did not start: %v %s; run `wavego deploy --commit %s`", sha, err, out, sha)
		return
	}
	r.say("deploy of %s (the land's last merge into %s) started: %s", sha, def, out)
}
