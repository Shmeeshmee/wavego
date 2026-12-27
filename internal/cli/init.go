package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/dockerx"
	"github.com/Shmeeshmee/wavego/internal/gitx"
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

// initDocker reads the compose file for init --services; a test sets a fake.
var initDocker = dockerx.New

// initServices writes a first services.conf into the checkout of the working directory (v2.35 SPEC H1).
func initServices(cmd *cobra.Command) error {
	wd, err := os.Getwd()
	if err != nil {
		return err
	}
	repo, err := gitx.Open(wd)
	if err != nil {
		return err
	}
	path, found, err := scaffold.WriteServices(repo.Root(), initDocker())
	if err != nil {
		return err
	}
	var names []string
	database := false
	for _, s := range found {
		names = append(names, s.Name)
		database = database || s.Database
	}
	out := cmd.OutOrStdout()
	fmt.Fprintln(out, path)
	fmt.Fprintf(out, "It shares %s. Read it, use the variables your tests know", strings.Join(names, ", "))
	if database {
		fmt.Fprintf(out, ", write %s (create and drop) or name your own commands", scaffold.ServicesScript)
	}
	fmt.Fprintln(out, ", then run `wavego doctor` and commit it.")
	return nil
}

func newInitCmd() *cobra.Command {
	var o scaffold.Options
	var services bool
	cmd := &cobra.Command{
		Use:   "init <plan-dir> | init --services",
		Short: "Write a small working plan to start from",
		Long: "Write a small working plan to start from into <plan-dir>.\n\n" +
			"With --services, and no folder, write .wavego/services.conf instead: a first file, with comments, that says\n" +
			"which databases and caches of the compose file the packages of a run share. No file is overwritten.",
		Args: usageArgs(0, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if services {
				if len(args) > 0 || cmd.Flags().Changed("prefix") || cmd.Flags().Changed("title") {
					return core.UsageErr(errors.New("--services writes the repository's file and no plan: give it alone"))
				}
				return initServices(cmd)
			}
			if len(args) == 0 {
				return core.UsageErr(errors.New("init needs a plan folder such as docs/demo, or --services"))
			}
			return initPlan(cmd, strings.TrimRight(args[0], "/"), o)
		},
	}
	cmd.Flags().StringVar(&o.Prefix, "prefix", "", "the plan's prefix (default: from the folder name)")
	cmd.Flags().StringVar(&o.Title, "title", "", "the plan's title")
	cmd.Flags().BoolVar(&services, "services", false, "write a first .wavego/services.conf from the compose file instead of a plan")
	return cmd
}
