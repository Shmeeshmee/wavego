package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/check"
	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/dockerx"
	"github.com/Shmeeshmee/wavego/internal/mem"
)

func newCheckCmd() *cobra.Command {
	var (
		name   string
		tail   int
		noSlot bool
		memCap string
		svcs   string
		hold   time.Duration
		fresh  bool
	)
	cmd := &cobra.Command{
		Use:   "check [--name N] [--tail N] [--no-slot] [--mem SIZE] [--services A,B [--hold D] [--fresh]] -- <command>...",
		Short: "Run a command quietly: one line when it passes",
		Long: "check runs a command with its output captured to a log: checks/<n>-<slug>.log in the package\n" +
			"folder ($WAVEGO_PKG_DIR) inside a session, a temporary folder outside one. It prints one line\n" +
			"when the command passes; when it fails, the status line, the last --tail lines and the log path.\n" +
			"It exits with the command's status.\n\n" +
			"To spare the machine it waits for one of check.max slots shared by every wavego check on it\n" +
			"(not with --no-slot; after 10 minutes it runs without one), runs the command at niceness\n" +
			"check.nice, and gives Go commands check.procs cores (GOMAXPROCS and GOFLAGS -p) unless the\n" +
			"environment sets them. The three settings are read from the config file at each call.\n\n" +
			"The command runs in its own systemd user scope with a memory cap, so a runaway test is killed\n" +
			"alone: --mem, else $WAVEGO_CHECK_MEM, else check.memory (default 4G); 0 or off: no cap. Where\n" +
			"no scope can be made the check runs uncapped, with a warning in its log. The cap is lowered to the memory\n" +
			"that is free beside memory.reserve, but not below 2G, and the log says so. Without a cap of its own the\n" +
			"command stays under the memory cap of the session it runs in, and a line says so.\n\n" +
			"--services db,cache (or all) starts these compose services of the worktree, waits until they are\n" +
			"healthy and then runs the command. When the machine has no room for them within containers.wait\n" +
			"the check prints one line and exits with status 75: run the same command again, its place in the\n" +
			"queue is kept for 5 minutes. Inside a session the services stay up for the next check until they\n" +
			"are idle for containers.idle, or for --hold; outside one they are stopped at the end, unless they\n" +
			"ran before.\n\n" +
			"Services that .wavego/services.conf names as shared run once for a whole run: a check inside its\n" +
			"session gets the package's own part of them, such as a database, made at its first use and kept for\n" +
			"the later checks, and the variables of the file. --fresh drops that part and makes it again first.",
		Args: usageArgs(1, -1),
		RunE: func(cmd *cobra.Command, args []string) error {
			o := check.Options{
				Name:       name,
				Tail:       tail,
				Argv:       args,
				PkgDir:     os.Getenv("WAVEGO_PKG_DIR"),
				SessionCap: sessionCap,
			}
			cfg := checkLimits(&o, noSlot, cmd.OutOrStdout())
			if cmd.Flags().Changed("mem") {
				v, _, err := check.MemLimit(memCap, true, "", 0)
				if err != nil {
					fmt.Fprintf(cmd.OutOrStdout(), "FAIL wavego check: %v\n", err)
					return &core.ExitError{Code: core.ExitUsage}
				}
				o.Mem = v
			}
			ctx := cmd.Context()
			if cmd.Flags().Changed("services") || cmd.Flags().Changed("hold") || fresh {
				var err error
				if fresh && !cmd.Flags().Changed("services") {
					err = errors.New("--fresh needs --services: it makes the package's part of the shared ones again")
				} else if !cmd.Flags().Changed("services") {
					err = errors.New("--hold needs --services: it keeps the services of the check up")
				} else if cmd.Flags().Changed("hold") && hold <= 0 {
					err = fmt.Errorf("--hold %s: give a time above 0, up to 30m", hold)
				} else if o.Services, err = check.ServicesFor(svcs, hold, cfg, checkDocker()); err == nil {
					o.Services.Fresh = fresh
				}
				if err != nil {
					fmt.Fprintf(cmd.OutOrStdout(), "FAIL wavego check: %v\n", err)
					return &core.ExitError{Code: core.ExitUsage}
				}
				// An interrupted check lets go of its containers before it ends.
				var stop context.CancelFunc
				ctx, stop = signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
				defer stop()
			}
			exit := check.Run(ctx, o, cmd.OutOrStdout())
			if exit != 0 {
				return &core.ExitError{Code: exit}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "the name of the check (default: the command)")
	cmd.Flags().SetInterspersed(false) // flags after the command belong to it
	cmd.Flags().IntVar(&tail, "tail", check.DefaultTail, "lines of output to show when it fails")
	cmd.Flags().BoolVar(&noSlot, "no-slot", false, "run at once, without waiting for a check slot (for a tiny check)")
	cmd.Flags().StringVar(&memCap, "mem", "", "the memory cap of the command, such as 4G or 512M; 0 or off: none (default: $WAVEGO_CHECK_MEM, else check.memory); off does not lift a session's cap, which then holds for the command")
	cmd.Flags().StringVar(&svcs, "services", "", "the compose services the command needs, such as db,cache, or all; started when they do not run")
	cmd.Flags().DurationVar(&hold, "hold", 0, "keep the services up this long after the command, for work by hand, at most 30m (inside a session)")
	cmd.Flags().BoolVar(&fresh, "fresh", false, "drop the package's part of the shared services, such as its database, and make it again first")
	return cmd
}

// sessionCap reads the memory limit of the group wavego check runs in; a test sets a fake.
var sessionCap = check.GroupLimit

// checkAvailable reads the machine's available memory; a test sets a fake.
var checkAvailable = func() (int64, error) { return mem.NewProbe().Available() }

// checkDocker is the Docker of --services; a test sets a fake.
var checkDocker = dockerx.New

// checkLimits fills the slots, niceness, cores and memory cap of o from the [check] table of the config file,
// read at each call, the memory cap from $WAVEGO_CHECK_MEM first. A config file that does not load gives the
// defaults and a warning line. It returns the config it used.
func checkLimits(o *check.Options, noSlot bool, w io.Writer) config.Config {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(w, "wavego check: warning: %v; the check uses the default limits\n", err)
		cfg = config.Default()
	}
	o.Nice = cfg.Check.Nice
	o.Procs = check.DefaultProcs(cfg.Check.Procs)
	o.Run = cfg.Run
	limit, warning, _ := check.MemLimit("", false, os.Getenv(check.MemEnv), cfg.Check.Memory)
	if warning != "" {
		fmt.Fprintln(w, warning)
	}
	o.Mem = limit
	o.Room = check.Room(checkAvailable, cfg.Memory.Reserve)
	if noSlot {
		return cfg
	}
	home, err := config.Home()
	if err != nil {
		home = ""
	}
	o.Slots = cfg.Check.Max
	o.SlotDir = filepath.Join(home, "checks")
	if home == "" {
		o.SlotDir = "" // takeSlot reports that the slots cannot be used
	}
	return cfg
}
