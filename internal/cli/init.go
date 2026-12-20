package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/scaffold"
)

// initPlan writes the starting plan; tests replace it to see what init parsed.
var initPlan = func(cmd *cobra.Command, dir string, o scaffold.Options) error {
	files, err := scaffold.Write(dir, o)
	if err != nil {
		return err
	}
	for _, f := range files {
		fmt.Fprintln(cmd.OutOrStdout(), f)
	}
	return nil
}

func newInitCmd() *cobra.Command {
	var o scaffold.Options
	cmd := &cobra.Command{
		Use:   "init <plan-dir>",
		Short: "Write a small working plan to start from",
		Args:  usageArgs(1, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return initPlan(cmd, strings.TrimRight(args[0], "/"), o)
		},
	}
	cmd.Flags().StringVar(&o.Prefix, "prefix", "", "the plan's prefix (default: from the folder name)")
	cmd.Flags().StringVar(&o.Title, "title", "", "the plan's title")
	return cmd
}
