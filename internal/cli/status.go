package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/gitx"
	"github.com/Shmeeshmee/wavego/internal/mem"
	"github.com/Shmeeshmee/wavego/internal/purge"
	"github.com/Shmeeshmee/wavego/internal/queue"
	"github.com/Shmeeshmee/wavego/internal/report"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// The seams of the text commands (status, report, trace, logs); tests replace them.
var (
	textNow         = time.Now               // the clock for durations of running spans
	textEvery       = 2 * time.Second        // how often `status --watch` redraws
	textFollowEvery = 500 * time.Millisecond // how often `logs -f` looks for more
	textClipboard   = report.Clipboard{}     // where `report` copies the run report
	textRepo        = currentRepo            // the main checkout of the working directory's repository, or ""
	textQueue       = openTextQueue          // the machine's queue, for its pause; tests replace it
	clearScreen     = "\x1b[H\x1b[2J"        // what `status --watch` writes before each redraw
)

func newStatusCmd() *cobra.Command {
	var watch, asJSON, all bool
	cmd := &cobra.Command{
		Use:   "status [<plan>|<run-id>] [--watch] [--json] [--all]",
		Short: "Show the state of a run",
		Long: "status shows one run's batches and packages: by run id, by plan folder (its active or newest run),\n" +
			"or, with no argument, every run that is still going. --all lists every run, read ones too.\n" +
			"--watch redraws every 2 seconds until the run ends; --json prints JSON instead of the table.",
		Args: usageArgs(0, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := textStore()
			if err != nil {
				return err
			}
			defer st.Close()
			out := cmd.OutOrStdout()
			paused := func(w io.Writer) error {
				if asJSON {
					return nil
				}
				return writeQueuePause(w)
			}
			var draw func(w io.Writer) (bool, error)
			switch {
			case len(args) == 1:
				r, err := resolveTextRun(st, args[0])
				if err != nil {
					return err
				}
				draw = func(w io.Writer) (bool, error) {
					v, err := report.Load(r)
					if err != nil {
						return false, err
					}
					landAddresses(st, v)
					if err := paused(w); err != nil {
						return false, err
					}
					if asJSON {
						return v.Active(), writeJSON(w, v.Doc(textNow()))
					}
					return v.Active(), v.WriteStatus(w, textNow())
				}
			case all:
				draw = func(w io.Writer) (bool, error) {
					runs, err := st.Runs(core.RunFilter{})
					if err != nil {
						return false, err
					}
					active := false
					for _, r := range runs {
						active = active || going(r.Status)
					}
					if asJSON {
						return active, writeJSON(w, report.RunDocs(runs))
					}
					if err := paused(w); err != nil {
						return false, err
					}
					return active, report.WriteList(w, runs, textNow())
				}
			default:
				draw = func(w io.Writer) (bool, error) {
					if err := paused(w); err != nil {
						return false, err
					}
					return drawActive(st, w, asJSON)
				}
			}
			for {
				if watch && !asJSON {
					io.WriteString(out, clearScreen)
				}
				active, err := draw(out)
				if err != nil || !watch || !active {
					return err
				}
				select {
				case <-cmd.Context().Done():
					return nil
				case <-time.After(textEvery):
				}
			}
		},
	}
	cmd.Flags().BoolVar(&watch, "watch", false, "redraw as the run changes")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	cmd.Flags().BoolVar(&all, "all", false, "every run, not only the active one")
	return cmd
}

// going reports whether a run status is one of a run not ended: waiting, running or draining.
func going(status string) bool {
	return status == core.RunRunning || status == core.RunDraining || status == core.RunWaiting
}

// endGrace is how long after its end a run is still looked at for a supervisor that has not exited yet
// (it purges and opens the pull request after run.finished).
const endGrace = time.Hour

// drawActive prints every run still going (a run counts as ended only once its supervisor has exited, see
// report.Ended), then the waiting runs under their own heading with what they wait for (v2.3 SPEC §2), then
// the one line of the active runs' totals (v2.4 SPEC §2); with none, it says so and lists the unread runs.
func drawActive(st *store.Store, w io.Writer, asJSON bool) (bool, error) {
	runs, err := st.Runs(core.RunFilter{})
	if err != nil {
		return false, err
	}
	docs := []report.StatusDoc{}
	var waiting []*report.View
	n, running, questions := 0, 0, 0
	for _, rs := range runs {
		recent := !rs.Ended.IsZero() && textNow().Sub(rs.Ended) < endGrace
		if !going(rs.Status) && !recent {
			continue
		}
		r, err := st.OpenRun(rs.ID)
		if err != nil {
			fmt.Fprintf(w, "run %s: %v\n", rs.ID, err)
			continue
		}
		v, err := report.Load(r)
		if err != nil {
			return false, err
		}
		if !v.Active() {
			continue
		}
		landAddresses(st, v)
		if asJSON {
			docs = append(docs, v.Doc(textNow()))
			n++
			continue
		}
		if v.State.Status == core.RunWaiting {
			// A waiting run has no run.started yet: its project and plan are those of run.json.
			if v.State.Project == "" {
				v.State.Project = rs.Project
			}
			if v.State.Plan == "" {
				v.State.Plan = rs.Plan
			}
			waiting = append(waiting, v)
			continue
		}
		n++
		running += report.Running(v.State)
		questions += v.State.Questions
		if n > 1 {
			fmt.Fprintln(w)
		}
		if err := v.WriteStatus(w, textNow()); err != nil {
			return false, err
		}
	}
	if asJSON {
		return n > 0, writeJSON(w, docs)
	}
	if len(waiting) > 0 {
		if n > 0 {
			fmt.Fprintln(w)
		}
		if err := report.WriteWaiting(w, waiting); err != nil {
			return false, err
		}
	}
	if n > 0 {
		t, err := st.Query().ActiveTotals()
		if err != nil {
			return false, err
		}
		_, err = fmt.Fprintf(w, "\n%s\n", report.ActiveTotalsLine(t, running, questions))
		return true, err
	}
	if len(waiting) > 0 {
		return true, nil
	}
	if n == 0 {
		fmt.Fprintln(w, "no run is going; the unread runs (--all lists every run):")
		unread, err := st.Runs(core.RunFilter{Unread: true})
		if err != nil {
			return false, err
		}
		return false, report.WriteList(w, unread, textNow())
	}
	return true, nil
}

// openTextQueue opens the machine's queue of $WAVEGO_HOME.
func openTextQueue() (core.Queue, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	return queue.Open(cfg.Home, cfg.Memory, mem.NewProbe())
}

// writeQueuePause prints the queue's pause, if it is paused; a queue that cannot be opened shows nothing.
func writeQueuePause(w io.Writer) error {
	q, err := textQueue()
	if err != nil || q == nil {
		return nil
	}
	defer q.Close()
	until, reason, ok := q.Paused()
	if !ok {
		return nil
	}
	if err := report.WritePause(w, until, reason, textNow()); err != nil {
		return err
	}
	_, err = fmt.Fprintln(w)
	return err
}

func writeJSON(w io.Writer, v any) error {
	b, err := report.JSON(v)
	if err != nil {
		return err
	}
	_, err = w.Write(b)
	return err
}

// textStore opens the store of $WAVEGO_HOME for reading. Marking a run read (`report --mark-read`) purges its
// transcripts when purge.transcripts is "read".
func textStore() (*store.Store, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	return store.OpenWith(cfg.Home, storeOptions(cfg))
}

// storeOptions are the store options of the config for the readers: retention and the transcript purge.
func storeOptions(cfg config.Config) store.Options {
	return store.Options{ReadDays: cfg.Retention.ReadDays, UnreadDays: cfg.Retention.UnreadDays,
		Transcripts: cfg.Purge.Transcripts, PurgeTranscripts: purge.Transcripts}
}

// currentRepo returns the main checkout of the repository of the working directory, or "" outside one.
func currentRepo() string {
	wd, err := os.Getwd()
	if err != nil {
		return ""
	}
	g, err := gitx.Open(wd)
	if err != nil {
		return ""
	}
	if c := g.CommonDir(); filepath.Base(c) == ".git" {
		return filepath.Dir(c)
	}
	return g.Root()
}

// resolveTextRun finds the run an argument names: a run id, or a plan folder (its running run, else its
// newest). With no argument: the newest run of this repository, else the newest run of all.
func resolveTextRun(st *store.Store, arg string) (core.Run, error) {
	if arg != "" {
		if r, err := st.OpenRun(arg); err == nil {
			return r, nil
		}
	}
	repo := textRepo()
	var runs []core.RunSummary
	var err error
	if repo != "" {
		runs, err = st.Runs(core.RunFilter{Repo: repo})
		if err != nil {
			return nil, err
		}
	}
	if arg == "" && len(runs) == 0 {
		if runs, err = st.Runs(core.RunFilter{}); err != nil {
			return nil, err
		}
	}
	if arg != "" {
		if len(runs) == 0 {
			if runs, err = st.Runs(core.RunFilter{}); err != nil {
				return nil, err
			}
		}
		var match []core.RunSummary
		for _, r := range runs {
			if samePlan(repo, r, arg) {
				match = append(match, r)
			}
		}
		runs = match
	}
	if len(runs) == 0 {
		if arg != "" {
			return nil, fmt.Errorf("%q is neither a run id nor a plan with runs; `wavego status --all` lists the runs", arg)
		}
		return nil, fmt.Errorf("no runs yet; start one with `wavego run <plan> --all`")
	}
	pick := runs[0] // newest first
	for _, r := range runs {
		if r.Status == core.RunRunning || r.Status == core.RunDraining || r.Status == core.RunWaiting {
			pick = r
			break
		}
	}
	return st.OpenRun(pick.ID)
}

// samePlan tells whether a run is of the plan folder arg (relative to the working directory or the repo).
func samePlan(repo string, r core.RunSummary, arg string) bool {
	if r.Plan == "" {
		return false
	}
	if filepath.Clean(r.Plan) == filepath.Clean(arg) {
		return true
	}
	abs, err := filepath.Abs(arg)
	if err != nil {
		return false
	}
	plan := r.Plan
	if !filepath.IsAbs(plan) {
		base := r.Repo
		if base == "" {
			base = repo
		}
		plan = filepath.Join(base, plan)
	}
	return filepath.Clean(plan) == abs
}
