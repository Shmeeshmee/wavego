package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/gitx"
	"github.com/Shmeeshmee/wavego/internal/testrun"
)

// startTest starts a test run (v2.23 T2). Tests replace it to see what test parsed. A stub until package 1.2
// of v2.23 wires the run's deps.
var startTest = func(cmd *cobra.Command, o testrun.Options) error {
	_, err := testrun.Start(cmd.Context(), testrun.Deps{Out: cmd.OutOrStdout()}, o)
	return err
}

// checkTests is `wavego test --check`: it prints the problems of the current repository's TESTS.md (T1).
var checkTests = func(cmd *cobra.Command) error {
	wd, err := os.Getwd()
	if err != nil {
		return err
	}
	repo, err := gitx.Open(wd)
	if err != nil {
		return core.UsageErr(fmt.Errorf("wavego test works on the repository of the current folder: %w", err))
	}
	_, ok, problems := testrun.Load(repo.Root())
	if !ok {
		return core.UsageErr(fmt.Errorf("%s has no %s", repo.Root(), testrun.FileName))
	}
	if len(problems) == 0 {
		fmt.Fprintf(cmd.OutOrStdout(), "%s: no problems\n", testrun.FileName)
		return nil
	}
	for _, p := range problems {
		fmt.Fprintf(cmd.OutOrStdout(), "%s: %s\n", testrun.FileName, p)
	}
	return fmt.Errorf("%s has %d problem(s)", testrun.FileName, len(problems))
}

// newTestCmd is `wavego test [--local|--staging] [--area <name>]... [--check]` (v2.23 T1, T2): test the app
// of the current repository by the areas of its .wavego/TESTS.md. It is hidden until docs/COMMANDS.md lists
// it.
func newTestCmd() *cobra.Command {
	var o testrun.Options
	var local, staging, check bool
	cmd := &cobra.Command{
		Use:   "test [--local|--staging] [--area <name>]... [--commit <sha>] [--detach] [--check]",
		Short: "Test the app of the current repository by the areas of its .wavego/TESTS.md",
		Long: "Run in a repository with a .wavego/TESTS.md. wavego starts one session per area, all at once\n" +
			"through the machine's queue, against the app running locally (--local) or on staging (--staging);\n" +
			"each writes its findings, which become issues. --check only reports the file's problems.",
		Args:   usageArgs(0, 0),
		Hidden: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if check {
				return checkTests(cmd)
			}
			if local && staging {
				return core.UsageErr(errors.New("give --local or --staging, not both"))
			}
			switch {
			case local:
				o.Where = testrun.WhereLocal
			case staging:
				o.Where = testrun.WhereStaging
			}
			o.Commit = strings.TrimSpace(o.Commit)
			areas := o.Areas[:0]
			for _, a := range o.Areas {
				if a = strings.TrimSpace(a); a != "" {
					areas = append(areas, a)
				}
			}
			o.Areas = areas
			return startTest(cmd, o)
		},
	}
	f := cmd.Flags()
	f.BoolVar(&local, "local", false, "test the app at the file's local: URL, started with local-start when given")
	f.BoolVar(&staging, "staging", false, "test the app at the file's staging: URL")
	f.StringArrayVar(&o.Areas, "area", nil, "test this area only; give it again for more; default every area")
	f.StringVar(&o.Commit, "commit", "", "the commit under test; default the head of the default branch")
	f.BoolVar(&o.Detach, "detach", false, "run in the background; follow it with status, logs, stop")
	f.BoolVar(&check, "check", false, "only report the problems of .wavego/TESTS.md")
	return cmd
}
