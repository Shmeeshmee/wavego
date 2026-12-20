package cli

import (
	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/report"
)

func newTraceCmd() *cobra.Command {
	var pkg string
	cmd := &cobra.Command{
		Use:   "trace [<run-id>] [--package P]",
		Short: "Show the timeline of a run in the terminal",
		Long: "trace prints the run as an indented timeline: run, batches, packages and integrations, sessions,\n" +
			"tool calls and checks, each with its offset from the run's start and its duration.\n" +
			"With no run id: the newest run of this repository.",
		Args: usageArgs(0, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := textStore()
			if err != nil {
				return err
			}
			defer st.Close()
			arg := ""
			if len(args) == 1 {
				arg = args[0]
			}
			r, err := resolveTextRun(st, arg)
			if err != nil {
				return err
			}
			v, err := report.Load(r)
			if err != nil {
				return err
			}
			return v.WriteTrace(cmd.OutOrStdout(), core.PackageID(pkg), textNow())
		},
	}
	cmd.Flags().StringVar(&pkg, "package", "", "only this package")
	return cmd
}
