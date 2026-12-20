package cli

import (
	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/sched"
)

func newRollbackCmd() *cobra.Command {
	var (
		batch int
		yes   bool
	)
	cmd := &cobra.Command{
		Use:   "rollback [<run-id>] [--batch N] [--yes]",
		Short: "Move the feature branch back to before an integration",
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
			id, err := sched.Locate(d, target, false)
			if err != nil {
				return err
			}
			return sched.Rollback(d, id, batch, yes, cmd.InOrStdin())
		},
	}
	cmd.Flags().IntVar(&batch, "batch", 0, "the batch whose integration to undo (default: the last one)")
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask for confirmation")
	return cmd
}
