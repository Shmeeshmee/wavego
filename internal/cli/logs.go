package cli

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/report"
)

func newLogsCmd() *cobra.Command {
	var follow, raw bool
	from := -1
	cmd := &cobra.Command{
		Use:   "logs <run-id> <pkg|batch-N|join-K> [-f] [--raw] [--from N]",
		Short: "Show the transcript of a package, integration or join session",
		Long: "logs renders a session's stream.jsonl readably: its text and one line per tool call, a subagent's\n" +
			"calls indented under it, failed tool results and the result. Thinking is left out; --raw prints the\n" +
			"stream-JSON lines unchanged. -f keeps printing until the session ends. --from N prints the 200 lines\n" +
			"from line N on (counting from 0) and how to ask for the next ones. Where the purge removed the\n" +
			"transcript, logs says when and shows the session's tool timeline from the run's events; -f only says\n" +
			"when, in one line, and ends.",
		Args: usageArgs(2, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := textStore()
			if err != nil {
				return err
			}
			defer st.Close()
			r, err := st.OpenRun(args[0])
			if err != nil {
				return err
			}
			if follow && from >= 0 {
				return core.UsageErr(fmt.Errorf("-f and --from do not go together: -f prints the whole transcript as it grows"))
			}
			if cmd.Flags().Changed("from") && from < 0 {
				return core.UsageErr(fmt.Errorf("--from %d: lines count from 0", from))
			}
			pkg := core.PackageID(args[1])
			path := report.StreamPath(r.Dir(), pkg)
			if core.IntegrationBatch(pkg) == 0 {
				s, err := r.State()
				if err != nil {
					return err
				}
				if j := s.Join(pkg); j != nil {
					path = report.JoinStreamPath(r.Dir(), j.K)
				} else if s.Pkg(pkg) == nil {
					return core.UsageErr(fmt.Errorf("run %s has no package %s; name a package, batch-N or join-K, see `wavego status %s`", r.ID(), pkg, r.ID()))
				}
			}
			t := report.Transcript{W: cmd.OutOrStdout(), Raw: raw}
			if follow {
				if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
					evs, eerr := r.Events()
					if eerr != nil {
						return eerr
					}
					if at, ok := report.PurgedAt(evs); ok {
						fmt.Fprintf(cmd.OutOrStdout(), "The transcript of %s was removed by the purge at %s; `wavego trace %s --package %s` shows its tool timeline.\n",
							pkg, at.UTC().Format("2006-01-02 15:04:05Z"), r.ID(), pkg)
						return nil
					}
				}
				done := func() bool {
					evs, err := r.Events()
					return err != nil || report.SessionOver(evs, pkg)
				}
				return t.Follow(cmd.Context(), path, done, textFollowEvery)
			}
			f, err := os.Open(path)
			if errors.Is(err, os.ErrNotExist) {
				evs, eerr := r.Events()
				if eerr != nil {
					return eerr
				}
				if at, ok := report.PurgedAt(evs); ok {
					w := cmd.OutOrStdout()
					fmt.Fprintf(w, "The transcript of %s was removed by the purge at %s. Its tool timeline, from the run's events:\n\n",
						pkg, at.UTC().Format("2006-01-02 15:04:05Z"))
					return report.FromEvents(r.ID(), r.Dir(), evs).WriteTrace(w, pkg, textNow())
				}
				return fmt.Errorf("%s of run %s has no transcript yet (%s); has its session started? see `wavego status %s`", pkg, r.ID(), path, r.ID())
			}
			if err != nil {
				return err
			}
			defer f.Close()
			if from < 0 {
				return t.Render(f)
			}
			next, err := t.RenderPage(f, from, report.PageSize)
			if err != nil {
				return err
			}
			if next >= 0 {
				fmt.Fprintf(cmd.ErrOrStderr(), "-- more: wavego logs %s %s --from %d\n", r.ID(), pkg, next)
			}
			return nil
		},
	}
	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "keep printing as the session writes")
	cmd.Flags().BoolVar(&raw, "raw", false, "print the stream-JSON lines unchanged")
	cmd.Flags().IntVar(&from, "from", -1, "print the 200 lines from line N on (counting from 0)")
	return cmd
}
