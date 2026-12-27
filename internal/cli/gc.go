package cli

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/gitx"
	"github.com/Shmeeshmee/wavego/internal/pr"
	"github.com/Shmeeshmee/wavego/internal/purge"
	"github.com/Shmeeshmee/wavego/internal/sched"
	"github.com/Shmeeshmee/wavego/internal/store"
)

func newGCCmd() *cobra.Command {
	var dryRun, reindex bool
	cmd := &cobra.Command{
		Use:   "gc [--dry-run] [--reindex]",
		Short: "Apply the retention rules now",
		Long: "gc removes the folders of finished runs: read ones 7 days after they ended or once their pull\n" +
			"request is merged, unread ones after 30 days. Unfinished runs are never removed; the history stays.\n" +
			"With purge.transcripts = \"read\" it also removes the session files of every read run.\n" +
			"It also removes the stored plans whose last run ended longer ago than retention.plans (720h), and the\n" +
			"run checkouts of finished runs that are clean, with their compose projects; one with uncommitted files\n" +
			"is kept and listed. Shared services that a killed run left up are removed first.\n" +
			"--reindex first rebuilds the history file (history.jsonl) from the run folders.",
		Args: usageArgs(0, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return err
			}
			st, err := store.OpenWith(cfg.Home, store.Options{
				ReadDays:         cfg.Retention.ReadDays,
				UnreadDays:       cfg.Retention.UnreadDays,
				Merged:           func(repo, url string) (bool, error) { return pr.New(repo).Merged(url) },
				HasRemote:        gcHasRemote,
				Transcripts:      cfg.Purge.Transcripts,
				PurgeTranscripts: purge.Transcripts,
			})
			if err != nil {
				return err
			}
			defer st.Close()
			out := cmd.OutOrStdout()
			if reindex {
				n, err := st.Reindex()
				if err != nil {
					return fmt.Errorf("%w; the run folders are untouched, fix the cause and run `wavego gc --reindex` again", err)
				}
				fmt.Fprintf(out, "reindexed %d run(s) from %s\n", n, cfg.Home)
			}
			// While the run folders say which runs left shared services up (v2.35).
			swept, err := sched.SweepShared(st, checkDocker(), dryRun)
			for _, id := range swept {
				if dryRun {
					fmt.Fprintf(out, "would remove the shared services of run %s\n", id)
				} else {
					fmt.Fprintf(out, "removed the shared services of run %s\n", id)
				}
			}
			if err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: %v\n", err)
			}
			// The run checkouts go first: gc may remove the run folders that name them.
			co, err := purge.Checkouts(core.ExecRunner{}, st, "", dryRun, out)
			if err != nil {
				return err
			}
			ids, err := st.GC(gcNow(), dryRun)
			verb := "removed"
			if dryRun {
				verb = "would remove"
			}
			for _, id := range ids {
				fmt.Fprintf(out, "%s %s\n", verb, id)
			}
			if err != nil {
				return err
			}
			if !dryRun {
				repairPlans(cfg.Home, cmd.ErrOrStderr())
			}
			plans, err := gcStoredPlans(out, gcPlans(cfg.Home), st, gcNow(), cfg.Retention.Plans, dryRun)
			if err != nil {
				return err
			}
			if len(ids) == 0 && plans == 0 && len(co.Checkouts) == 0 && len(swept) == 0 {
				fmt.Fprintln(out, "nothing to remove")
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print what would be removed and remove nothing")
	cmd.Flags().BoolVar(&reindex, "reindex", false, "rebuild the history file from the run folders first")
	return cmd
}

// gcHasRemote reports whether a run's repository has a remote; gc never asks about the pull request of one
// that has none (or is gone). Tests replace it.
var gcHasRemote = func(repo string) bool {
	g, err := gitx.Open(repo)
	return err == nil && g.HasRemote()
}

// gcNow is the time gc measures ages against; tests replace it.
var gcNow = time.Now
