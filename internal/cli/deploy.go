package cli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/deploy"
	bg "github.com/Shmeeshmee/wavego/internal/detach"
	"github.com/Shmeeshmee/wavego/internal/queue"
	"github.com/Shmeeshmee/wavego/internal/sched"
)

// deployChildEnv marks the background process of `deploy --detach`.
const deployChildEnv = "WAVEGO_DEPLOY_DETACHED"

// deployActions are the GitHub Actions calls of a forge: internal/forge's gh has them (v2.18 1.1); nil when
// the forge lacks them.
func deployActions(f core.Forge) deploy.Actions {
	a, _ := f.(deploy.Actions)
	return a
}

// startDeploy runs the deploy, in the foreground or detached. Tests replace it to see what deploy parsed.
var startDeploy = func(cmd *cobra.Command, o deploy.Options) error {
	if o.Detach {
		return detachDeploy(cmd, o)
	}
	d, closeDeps, err := openDeps(cmd)
	if err != nil {
		return err
	}
	defer closeDeps()
	ctx, cancel := context.WithCancel(cmd.Context())
	defer cancel()
	ints, stop := interrupts()
	defer stop()
	go func() {
		select {
		case <-ints:
			cancel()
		case <-ctx.Done():
		}
	}()
	f := newForge(d.Repo.Root())
	dd := deploy.Deps{Cfg: d.Cfg, Repo: d.Repo, Store: d.Store, Queue: d.Queue, Launcher: d.Launcher, Leaser: deployLeaser(d),
		Forge: f, Actions: deployActions(f), Pub: d.Publisher, Clock: d.Clock, Runner: d.Runner, Out: cmd.OutOrStdout()}
	id, err := deploy.Run(ctx, dd, o)
	runReport(cmd, d, id, err, os.Getenv(deployChildEnv) == "")
	return err
}

// deployLeaser puts a deploy's fix session under the machine's queue (kind deploy, v2.18 D4), one at once.
// Nil without a queue.
func deployLeaser(d sched.Deps) core.Leaser {
	if d.Queue == nil {
		return nil
	}
	project, err := projectOf(d.Store, d.Repo.Root())
	if err != nil || project == "" {
		project = filepath.Base(d.Repo.Root())
	}
	return &queue.Leaser{Q: d.Queue, Project: project, RunMax: 1, Clock: d.Clock}
}

// deployArgs returns the command line of the background process of `deploy --detach`: the same deploy,
// without --detach.
func deployArgs(o deploy.Options) []string {
	args := []string{"deploy"}
	if o.Commit != "" {
		args = append(args, "--commit", o.Commit)
	}
	return args
}

// deployStarted finds the run id in the lines a deploy prints ("deploy <id>: ...").
var deployStarted = regexp.MustCompile(`deploy (deploy-[0-9A-Za-z-]+): `)

// detachDeploy starts the deploy detached, as `land --detach` does: in a systemd user service of its own, or
// in a session of its own, its output going to a log; it prints the run id once the background process made
// the run, or the background's output when it ended first (a commit left to the deploy that runs).
var detachDeploy = func(cmd *cobra.Command, o deploy.Options) error {
	cfg, err := config.Load()
	if err != nil {
		return core.UsageErr(err)
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find the wavego binary: %w; run without --detach", err)
	}
	dir := filepath.Join(cfg.Home, "deploy")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	stamp := time.Now().Format("20060102-150405.000000000")
	logPath := filepath.Join(dir, "deploy-"+stamp+".log")
	unit := "wavego-deploy-" + strings.ReplaceAll(stamp, ".", "-")
	cwd, _ := os.Getwd()
	var pid int
	how, warning, err := startDetached(bg.Options{
		Unit: unit, Argv: append([]string{exe}, deployArgs(o)...), Dir: cwd, LogPath: logPath,
		Env: append(os.Environ(), deployChildEnv+"=1"), Started: func(p int) { pid = p },
	})
	if err != nil {
		return fmt.Errorf("start the deploy in the background: %w; run without --detach", err)
	}
	if warning != "" {
		fmt.Fprintln(cmd.ErrOrStderr(), "warning: "+warning)
	}
	where := "unit " + unit
	alive := func() bool { return landUnitActive(unit) }
	if how != bg.HowUnit {
		where = fmt.Sprintf("pid %d", pid)
		alive = func() bool { return syscall.Kill(pid, 0) == nil }
	}
	deadline := time.Now().Add(detachWait)
	for {
		b, _ := os.ReadFile(logPath)
		if m := deployStarted.FindSubmatch(b); m != nil {
			id := string(m[1])
			fmt.Fprintf(cmd.OutOrStdout(), "deploy %s started in the background (%s); follow it with `wavego status %s`, "+
				"stop it with `wavego stop %s`; its log is %s\n", id, where, id, id, logPath)
			return nil
		}
		if !alive() {
			b, _ := os.ReadFile(logPath)
			if deployStarted.Match(b) {
				continue // it named its run as it ended
			}
			fmt.Fprint(cmd.OutOrStdout(), string(bytes.TrimSpace(b))+"\n")
			if landFailed.Match(b) {
				return fmt.Errorf("the deploy ended before it started a run; its log is %s", logPath)
			}
			return nil
		}
		if time.Now().After(deadline) {
			fmt.Fprintf(cmd.OutOrStdout(), "deploy started in the background (%s) and has not named its run yet; its log is %s\n", where, logPath)
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// newDeployCmd is `wavego deploy [--commit <sha>] [--detach]` (v2.18 D2): deploy a commit of the default
// branch to staging through the repository's workflow. It is hidden until docs/COMMANDS.md lists it.
func newDeployCmd() *cobra.Command {
	var o deploy.Options
	cmd := &cobra.Command{
		Use:   "deploy [--commit <sha>] [--detach]",
		Short: "Deploy a commit of the default branch to staging through the repository's workflow",
		Long: "Run in a repository of deploy.targets. wavego finds the run of the repository's workflow for the\n" +
			"commit (the head of the default branch without --commit), starts it with workflow_dispatch when it\n" +
			"did not start by itself, and follows it to the end. One deploy of a repository at a time: a commit\n" +
			"asked for while one runs waits for it, and of several waiting only the newest is deployed.\n" +
			"Production is never deployed.",
		Hidden: true,
		Args:   usageArgs(0, 0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			o.Commit = strings.TrimSpace(o.Commit)
			return startDeploy(cmd, o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.Commit, "commit", "", "the commit to deploy; default the head of the default branch")
	f.BoolVar(&o.Detach, "detach", false, "run in the background; follow it with status, logs, stop")
	return cmd
}
