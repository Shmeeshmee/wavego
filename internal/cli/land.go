package cli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/brief"
	"github.com/Shmeeshmee/wavego/internal/check"
	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	bg "github.com/Shmeeshmee/wavego/internal/detach"
	"github.com/Shmeeshmee/wavego/internal/forge"
	"github.com/Shmeeshmee/wavego/internal/land"
	"github.com/Shmeeshmee/wavego/internal/queue"
	"github.com/Shmeeshmee/wavego/internal/sched"
)

// landRequest is what `wavego land` parsed from its command line.
type landRequest struct {
	Options land.Options
	Detach  bool
}

// newForge returns the forge of a repository; tests replace it.
var newForge = func(root string) core.Forge { return forge.New(root, core.ExecRunner{}) }

// startLand runs the land, in the foreground or detached. Tests replace it to see what land parsed.
var startLand = func(cmd *cobra.Command, r landRequest) error {
	if r.Detach && !r.Options.DryRun {
		return detachLand(cmd, r)
	}
	d, closeDeps, err := openDeps(cmd)
	if err != nil {
		return err
	}
	defer closeDeps()
	ints, stop := interrupts()
	defer stop()
	ld := land.Deps{Cfg: d.Cfg, Repo: d.Repo, Store: d.Store, Queue: d.Queue, Launcher: d.Launcher,
		Forge: newForge(d.Repo.Root()), Mem: d.Mem, Clock: d.Clock, Runner: d.Runner, Out: cmd.OutOrStdout(),
		Interrupts: ints, Check: landCheck, Docker: d.Docker}
	ld.Leaser = landLeaser(d, r.Options)
	id, err := land.Run(cmd.Context(), ld, r.Options)
	runReport(cmd, d, id, err, os.Getenv(landChildEnv) == "")
	return err
}

// landLeaser puts a land's fix sessions and local checks under the machine's queue as kind "land" (v2.0
// SPEC §3), with the land's own cap on sessions at once. Nil without a queue: land then uses the queue's
// own calls.
func landLeaser(d sched.Deps, o land.Options) core.Leaser {
	if d.Queue == nil {
		return nil
	}
	project, err := projectOf(d.Store, d.Repo.Root())
	if err != nil || project == "" {
		project = filepath.Base(d.Repo.Root())
	}
	max := o.Max
	if max <= 0 {
		max = d.Cfg.Run.Max
	}
	if max <= 0 {
		max = landDefaultMax
	}
	return &queue.Leaser{Q: d.Queue, Project: project, RunMax: max, Clock: d.Clock}
}

// landDefaultMax is land's own default of sessions at once when neither --max nor run.max says one.
const landDefaultMax = 3

// landCheck runs one local check command of a land in dir through the code of `wavego check`: a check slot,
// the niceness and core limits of the [check] table, run.path, and a log under <home>/land/checks. It ends
// the command after timeout. log is what `wavego check` printed: one line on a pass; the status line, the
// tail of the output and the log path on a failure (v1.8 SPEC §4).
func landCheck(ctx context.Context, dir string, argv []string, timeout time.Duration) (bool, string) {
	if len(argv) == 0 {
		return false, "no command given"
	}
	o := check.Options{Name: commandName(argv), Argv: inDir(dir, argv), Emit: func(core.Event) {}}
	var out bytes.Buffer
	checkLimits(&o, false, &out)
	if cfg, err := config.Load(); err == nil {
		o.PkgDir = filepath.Join(cfg.Home, "land")
	}
	if o.PkgDir != "" {
		if err := os.MkdirAll(filepath.Join(o.PkgDir, "checks"), 0o755); err != nil {
			o.PkgDir = ""
		}
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	exit := check.Run(ctx, o, &out)
	text := out.String()
	if exit != 0 && ctx.Err() == context.DeadlineExceeded {
		text = fmt.Sprintf("the command was stopped after %s, the limit of land.local_timeout\n", config.FormatDuration(timeout)) + text
	}
	return exit == 0, text
}

// commandName is how a local check command is named in its log and its event: the line of `sh -c <line>`.
func commandName(argv []string) string {
	if len(argv) == 3 && argv[0] == "sh" && argv[1] == "-c" {
		return argv[2]
	}
	return strings.Join(argv, " ")
}

// inDir makes argv run in dir: `wavego check` runs a command in its own folder, so sh changes to dir first.
func inDir(dir string, argv []string) []string {
	if dir == "" {
		return argv
	}
	return append([]string{"sh", "-c", `cd "$0" && exec "$@"`, dir}, argv...)
}

// landChildEnv marks the background process of `land --detach`.
const landChildEnv = "WAVEGO_LAND_DETACHED"

// landArgs returns the command line of the background process of `land --detach`: the same land, without
// --detach.
func landArgs(o land.Options) []string {
	args := []string{"land"}
	for _, n := range o.PRs {
		args = append(args, "--pr", strconv.Itoa(n))
	}
	if o.All {
		args = append(args, "--all")
	}
	if o.NoMerge {
		args = append(args, "--no-merge")
	}
	if o.Reviewed {
		args = append(args, "--reviewed")
	}
	if o.Max > 0 {
		args = append(args, "--max", strconv.Itoa(o.Max))
	}
	if o.Budget > 0 {
		args = append(args, "--budget", strconv.FormatFloat(o.Budget, 'f', -1, 64))
	}
	if o.Note != "" {
		args = append(args, "--note", o.Note)
	}
	return args
}

// landStarted finds the run id in the first lines a land prints ("land <id>: ...").
var landStarted = regexp.MustCompile(`land (land-[0-9A-Za-z-]+): `)

// detachWait is how long `land --detach` waits for the background land to name its run.
var detachWait = 2 * time.Minute

// detachLand starts the land detached (v2.13 SPEC D1): in a systemd user service of its own, or in a session
// of its own without a user manager, its output going to a log, and prints its run id once the background
// process has made the run.
var detachLand = func(cmd *cobra.Command, r landRequest) error {
	cfg, err := config.Load()
	if err != nil {
		return core.UsageErr(err)
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find the wavego binary: %w; run without --detach", err)
	}
	dir := filepath.Join(cfg.Home, "land")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	stamp := time.Now().Format("20060102-150405.000000000")
	logPath := filepath.Join(dir, "land-"+stamp+".log")
	unit := "wavego-land-" + strings.ReplaceAll(stamp, ".", "-")
	cwd, _ := os.Getwd()
	var pid int
	how, warning, err := startDetached(bg.Options{
		Unit: unit, Argv: append([]string{exe}, landArgs(r.Options)...), Dir: cwd, LogPath: logPath,
		Env: append(os.Environ(), landChildEnv+"=1"), Started: func(p int) { pid = p },
	})
	if err != nil {
		return fmt.Errorf("start the land in the background: %w; run without --detach", err)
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
		if m := landStarted.FindSubmatch(b); m != nil {
			id := string(m[1])
			fmt.Fprintf(cmd.OutOrStdout(), "land %s started in the background (%s); follow it with `wavego status %s`, "+
				"stop it with `wavego stop %s`; its log is %s\n", id, where, id, id, logPath)
			return nil
		}
		if !alive() {
			b, _ := os.ReadFile(logPath)
			if m := landStarted.FindSubmatch(b); m != nil {
				continue // it named its run as it ended
			}
			fmt.Fprint(cmd.OutOrStdout(), string(bytes.TrimSpace(b))+"\n")
			if landFailed.Match(b) {
				return fmt.Errorf("the land ended before it started a run; its log is %s", logPath)
			}
			return nil
		}
		if time.Now().After(deadline) {
			fmt.Fprintf(cmd.OutOrStdout(), "land started in the background (%s) and has not named its run yet; its log is %s\n", where, logPath)
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// landUnitActive says whether the user service of a background land still runs; tests replace it.
var landUnitActive = func(unit string) bool { return bg.Active(unit, nil) }

// landFailed finds the error line wavego prints when a command fails ("wavego: ...").
var landFailed = regexp.MustCompile(`(?m)^wavego: `)

func newLandCmd() *cobra.Command {
	var r landRequest
	o := &r.Options
	cmd := &cobra.Command{
		Use:   "land [--pr N]... [--all] [--dry-run] [--detach] [--max N] [--budget D] [--no-merge] [--reviewed] [--note TEXT]",
		Short: "Do what the reviews of pull requests asked, wait for CI and merge",
		Long: "Run in a repository's main checkout. For each reviewed pull request, land does what the review\n" +
			"asked: approve merges, comments are fixed and merged, a change request is fixed, pushed and waits\n" +
			"for the reviewer. A pull request no reviewer has answered is never touched.\n\n" +
			"Without --pr it takes the open pull requests wavego opened for this repository; --all takes every\n" +
			"open pull request of the signed-in user.\n\n" +
			"--reviewed is the owner's say-so: each chosen pull request with no answer on GitHub counts as\n" +
			"reviewed and is landed like /land, with the comments of review bots fixed too. A /hold or a change\n" +
			"request on GitHub still wins. Give it only for pull requests you have reviewed yourself.\n\n" +
			"--note gives every fix session of this land the owner's words, under \"A note from the owner\" in its\n" +
			"brief, such as \"keep the old function name\"; at most 2000 characters.",
		Args: usageArgs(0, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			switch {
			case o.All && len(o.PRs) > 0:
				return core.UsageErr(fmt.Errorf("land: --all takes every open pull request; do not also name them with --pr"))
			case o.Max < 0:
				return core.UsageErr(fmt.Errorf("land: --max %d: give 1 or more", o.Max))
			}
			for _, n := range o.PRs {
				if n < 1 {
					return core.UsageErr(fmt.Errorf("land: --pr %d: give a pull request number", n))
				}
			}
			note, err := brief.LandNote(o.Note)
			if err != nil {
				return core.UsageErr(fmt.Errorf("land: --note: %w", err))
			}
			o.Note = note
			if b, ok := budgetRequested(cmd); ok {
				o.Budget = b
			}
			return startLand(cmd, r)
		},
	}
	f := cmd.Flags()
	f.IntSliceVar(&o.PRs, "pr", nil, "a pull request to land, by number (repeatable)")
	f.BoolVar(&o.All, "all", false, "every open pull request of the signed-in user")
	f.BoolVar(&o.DryRun, "dry-run", false, "show what was read and what would be done; change nothing")
	f.BoolVar(&r.Detach, "detach", false, "run in the background; follow it with status, logs, stop")
	f.IntVar(&o.Max, "max", 0, "sessions of this land at once (default: run.max of the config, 3)")
	f.BoolVar(&o.NoMerge, "no-merge", false, "do everything except the merge")
	f.BoolVar(&o.Reviewed, "reviewed", false, "you reviewed these pull requests: no answer on GitHub counts as reviewed")
	f.StringVar(&o.Note, "note", "", "your note for every fix session of this land (at most 2000 characters)")
	addBudgetFlag(cmd)
	return cmd
}
