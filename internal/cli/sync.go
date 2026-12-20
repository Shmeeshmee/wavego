package cli

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/gitx"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/syncmain"
)

// `wavego sync` (v2.14 SPEC S1): switch the main folder of the current folder's repository to a branch and
// fast-forward it to the remote's.

// runSync is the body of `wavego sync`; tests replace nothing but WAVEGO_HOME and the folder.
var runSync = func(cmd *cobra.Command, branch string) error {
	cfg, err := config.Load()
	if err != nil {
		return core.UsageErr(err)
	}
	wd, err := os.Getwd()
	if err != nil {
		return err
	}
	repo, err := gitx.Open(wd)
	if err != nil {
		return core.UsageErr(fmt.Errorf("wavego sync works on the repository of the current folder: %w", err))
	}
	st, err := store.Open(cfg.Home)
	if err != nil {
		return err
	}
	defer st.Close()
	res, err := syncmain.Sync(cmd.Context(), repo, core.ExecRunner{}, st, syncmain.Options{Branch: branch})
	if err != nil {
		return fmt.Errorf("wavego sync: %w", err)
	}
	fmt.Fprintln(cmd.OutOrStdout(), res.Text())
	return nil
}

func newSyncCmd() *cobra.Command {
	var branch string
	cmd := &cobra.Command{
		Use:   "sync [--branch <b>]",
		Short: "Switch the main folder to a branch and fast-forward it to the remote's; never stashes, discards or resets",
		Long: "sync switches the main folder of this repository to the branch (default the remote's default\n" +
			"branch, else main), fetches and fast-forwards it to the remote's. It refuses and changes nothing\n" +
			"when it finds changes, a merge, rebase or cherry-pick in progress, local commits not on the remote,\n" +
			"a run or land working in the main folder, or no remote, and names what it found.",
		Args: usageArgs(0, 0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runSync(cmd, branch)
		},
	}
	cmd.Flags().StringVar(&branch, "branch", "", "the branch; default the remote's default branch")
	return cmd
}
