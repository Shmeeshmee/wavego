package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/check"
	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
)

func newCheckCmd() *cobra.Command {
	var (
		name   string
		tail   int
		noSlot bool
		memCap string
	)
	cmd := &cobra.Command{
		Use:   "check [--name N] [--tail N] [--no-slot] [--mem SIZE] -- <command>...",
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
			"no scope can be made the check runs uncapped, with a warning in its log.",
		Args: usageArgs(1, -1),
		RunE: func(cmd *cobra.Command, args []string) error {
			o := check.Options{
				Name:   name,
				Tail:   tail,
				Argv:   args,
				PkgDir: os.Getenv("WAVEGO_PKG_DIR"),
			}
			checkLimits(&o, noSlot, cmd.OutOrStdout())
			if cmd.Flags().Changed("mem") {
				v, _, err := check.MemLimit(memCap, true, "", 0)
				if err != nil {
					fmt.Fprintf(cmd.OutOrStdout(), "FAIL wavego check: %v\n", err)
					return &core.ExitError{Code: core.ExitUsage}
				}
				o.Mem = v
			}
			exit := check.Run(cmd.Context(), o, cmd.OutOrStdout())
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
	cmd.Flags().StringVar(&memCap, "mem", "", "the memory cap of the command, such as 4G or 512M; 0 or off: none (default: $WAVEGO_CHECK_MEM, else check.memory)")
	return cmd
}

// checkLimits fills the slots, niceness, cores and memory cap of o from the [check] table of the config file,
// read at each call, the memory cap from $WAVEGO_CHECK_MEM first. A config file that does not load gives the
// defaults and a warning line.
func checkLimits(o *check.Options, noSlot bool, w io.Writer) {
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
	if noSlot {
		return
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
}
