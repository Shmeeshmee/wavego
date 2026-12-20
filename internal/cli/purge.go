package cli

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/gitx"
	"github.com/Shmeeshmee/wavego/internal/pr"
	"github.com/Shmeeshmee/wavego/internal/purge"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// runPurge is the body of `wavego purge`: purge.Sweep over the repository of the working directory.
var runPurge = func(cmd *cobra.Command, dryRun bool) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	wd, err := os.Getwd()
	if err != nil {
		return err
	}
	repo, err := gitx.Open(wd)
	if err != nil {
		return fmt.Errorf("wavego purge works on the repository of the current folder: %w", err)
	}
	st, err := store.Open(cfg.Home)
	if err != nil {
		return err
	}
	defer st.Close()
	_, err = purge.Sweep(core.ExecRunner{}, repo, st, pr.New(repo.Root()), dryRun, cfg.Purge.ClaudeTranscripts, cmd.OutOrStdout())
	return err
}

func newPurgeCmd() *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "purge [--dry-run]",
		Short: "Remove the leftovers of finished runs of this repository",
		Long: "purge removes what finished runs of this repository left behind: merged package branches,\n" +
			"pull request branches whose pull request is merged, stale worktree folders, .git/wavego folders\n" +
			"and session files (transcripts, briefs, prompts, memory samples, logs of passed checks).\n" +
			"Unfinished runs and unmerged branches are never touched. --dry-run lists what it would remove,\n" +
			"with sizes, and removes nothing.",
		Args: usageArgs(0, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runPurge(cmd, dryRun)
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "list what would be removed, remove nothing")
	return cmd
}
