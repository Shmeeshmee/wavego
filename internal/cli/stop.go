package cli

import (
	"fmt"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/sched"
)

// signalRun sends a signal to a process; tests replace it.
var signalRun = func(pid int, sig syscall.Signal) error { return syscall.Kill(pid, sig) }

func newStopCmd() *cobra.Command {
	var now bool
	cmd := &cobra.Command{
		Use:   "stop [<run-id>] [--now]",
		Short: "Stop a run in the background: drain, or with --now stop at once",
		Args:  usageArgs(0, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			d, closeDeps, err := openDeps(cmd)
			if err != nil {
				return err
			}
			defer closeDeps()
			target := ""
			if len(args) == 1 {
				target = args[0]
			}
			id, err := sched.Locate(d, target, true)
			if err != nil {
				return err
			}
			run, err := d.Store.OpenRun(id)
			if err != nil {
				return err
			}
			events, err := run.Events()
			if err != nil {
				return err
			}
			if core.Fold(events).Status == core.RunWaiting {
				// A waiting run has started nothing: it is cancelled, and its supervisor exits (v1.2 SPEC §4).
				if err := sched.Cancel(d, id, "cancelled by `wavego stop` while it waited"); err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "run %s was waiting; it is cancelled\n", id)
				return nil
			}
			pid, on := 0, false
			for _, e := range events {
				var started core.RunStartedData
				if e.Type == core.EvRunStarted && e.Decode(&started) == nil {
					pid, on = started.PID, sched.Alive(started.PID, e.Time)
				}
			}
			if !on {
				return core.UsageErr(fmt.Errorf("run %s is not running (its supervisor, pid %d, is gone); continue it with `wavego resume %s`", id, pid, id))
			}
			sig, what := syscall.SIGUSR1, "drain: running sessions finish, nothing new starts"
			if now {
				sig, what = syscall.SIGUSR2, "stop now: every session gets SIGTERM"
			}
			if err := signalRun(pid, sig); err != nil {
				return fmt.Errorf("signal the supervisor of %s (pid %d): %w", id, pid, err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "asked run %s (pid %d) to %s\n", id, pid, what)
			return nil
		},
	}
	cmd.Flags().BoolVar(&now, "now", false, "stop the sessions now, as a second Ctrl-C does")
	return cmd
}
