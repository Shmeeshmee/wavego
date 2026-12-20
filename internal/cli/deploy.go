package cli

import (
	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/deploy"
)

// newDeployCmd is `wavego deploy [--commit <sha>] [--detach]` (v2.18 D2): deploy a commit of the default
// branch to staging through the repository's workflow. A stub until package 1.2 of v2.18 builds the run; it
// is hidden until docs/COMMANDS.md lists it.
func newDeployCmd() *cobra.Command {
	var o deploy.Options
	cmd := &cobra.Command{
		Use:    "deploy [--commit <sha>] [--detach]",
		Short:  "Deploy a commit of the default branch to staging through the repository's workflow",
		Hidden: true,
		Args:   usageArgs(0, 0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := deploy.Run(cmd.Context(), deploy.Deps{Out: cmd.OutOrStdout()}, o)
			return err
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.Commit, "commit", "", "the commit to deploy; default the head of the default branch")
	f.BoolVar(&o.Detach, "detach", false, "run in the background; follow it with status, logs, stop")
	return cmd
}
