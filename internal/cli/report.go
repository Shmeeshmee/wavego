package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/report"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// prMerged is whether the run's pull request is merged, as the history knows it (gc asks the forge).
func prMerged(st *store.Store, id string) bool {
	runs, err := st.Runs(core.RunFilter{})
	if err != nil {
		return false
	}
	for _, r := range runs {
		if r.ID == id {
			return r.Outcome.PRMerged
		}
	}
	return false
}

// landAddresses lets a land run's view make the addresses of its pull requests from the history of its
// repository (report.View.SetPRBase).
func landAddresses(st *store.Store, v *report.View) {
	if !v.IsLand() {
		return
	}
	if runs, err := st.Runs(core.RunFilter{Repo: v.State.Repo}); err == nil {
		v.SetPRBase(runs)
	}
}

func newReportCmd() *cobra.Command {
	var markRead, summary bool
	cmd := &cobra.Command{
		Use:   "report [<run-id>] [--summary] [--mark-read]",
		Short: "Print the run report, also mid-run",
		Long: "report builds RUN-REPORT.md in the run folder, prints it and copies it to the clipboard (wl-copy,\n" +
			"else xclip; skipped without a display). With no run id: the newest run of this repository.\n" +
			"--summary prints the short report the chat gives instead: no RUN-REPORT.md, no clipboard.\n" +
			"--mark-read marks the run read, so default lists hide it and gc may remove its folder.",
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
			v.PRMerged = prMerged(st, r.ID())
			landAddresses(st, v)
			if summary {
				if _, err := io.WriteString(cmd.OutOrStdout(), report.Summary(v, textNow())); err != nil {
					return err
				}
				return markRunRead(st, r.ID(), markRead, cmd.ErrOrStderr())
			}
			md, werr := v.WriteFile(textNow())
			if md == "" && werr != nil {
				return werr
			}
			out, errOut := cmd.OutOrStdout(), cmd.ErrOrStderr()
			if _, err := io.WriteString(out, md); err != nil {
				return err
			}
			if werr != nil {
				fmt.Fprintf(errOut, "warning: %v\n", werr)
			}
			msg, cerr := textClipboard.Copy(md)
			fmt.Fprintln(errOut, msg)
			if cerr != nil {
				fmt.Fprintf(errOut, "warning: %v\n", cerr)
			}
			return markRunRead(st, r.ID(), markRead, errOut)
		},
	}
	cmd.Flags().BoolVar(&summary, "summary", false, "print the short report instead of RUN-REPORT.md")
	cmd.Flags().BoolVar(&markRead, "mark-read", false, "mark the run read (hidden from default lists, removable by gc)")
	return cmd
}

// markRunRead marks run id read when asked to, and says so on errOut.
func markRunRead(st *store.Store, id string, mark bool, errOut io.Writer) error {
	if !mark {
		return nil
	}
	if err := st.MarkRead(id); err != nil {
		return err
	}
	fmt.Fprintf(errOut, "marked %s read\n", id)
	return nil
}
