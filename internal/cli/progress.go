package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	bg "github.com/Shmeeshmee/wavego/internal/detach"
	"github.com/Shmeeshmee/wavego/internal/filterq"
	"github.com/Shmeeshmee/wavego/internal/flow"
	"github.com/Shmeeshmee/wavego/internal/mem"
	"github.com/Shmeeshmee/wavego/internal/progress"
	"github.com/Shmeeshmee/wavego/internal/questions"
	"github.com/Shmeeshmee/wavego/internal/queue"
	"github.com/Shmeeshmee/wavego/internal/shot"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/triage"
)

// progressExec starts the session of a report's story; tests replace it.
var progressExec triage.Exec = triage.Process

// maxProgressDays bounds --days.
const maxProgressDays = 3650

// progressRange reads --days, --from and --to at now: whole days of the local time, the day of --to included.
func progressRange(days int, daysGiven bool, from, to string, now time.Time) (a, b time.Time, err error) {
	if daysGiven && (from != "" || to != "") {
		return a, b, errors.New("give --days, or --from and --to, not both")
	}
	if days < 1 || days > maxProgressDays {
		return a, b, fmt.Errorf("--days takes a whole number from 1 to %d, not %d", maxProgressDays, days)
	}
	read := func(flag, v string) (time.Time, error) {
		t, err := time.ParseInLocation("2006-01-02", v, now.Location())
		if err != nil {
			return t, fmt.Errorf("--%s takes a day such as %s, not %q", flag, now.Format("2006-01-02"), v)
		}
		return t, nil
	}
	b = now
	if to != "" {
		if b, err = read("to", to); err != nil {
			return a, b, err
		}
		if b = b.AddDate(0, 0, 1).Add(-time.Second); b.After(now) {
			b = now
		}
	}
	if from == "" {
		return b.AddDate(0, 0, -days), b, nil
	}
	if a, err = read("from", from); err != nil {
		return a, b, err
	}
	if !a.Before(b) {
		return a, b, fmt.Errorf("the range ends (%s) before it starts (%s)", b.Format("2006-01-02"), from)
	}
	return a, b, nil
}

// progressURL is the address of a report on the page.
func progressURL(cfg config.Config, project, id string) string {
	return questionsPage(cfg) + "/reports/" + url.PathEscape(project) + "/" + id
}

// makeProgress gathers and keeps a report of a project that has history.
func makeProgress(cmd *cobra.Command, cfg config.Config, st *store.Store, a progress.Ask, now time.Time, story bool) (progress.Report, error) {
	var none progress.Report
	runs, err := st.Runs(core.RunFilter{})
	if err != nil {
		return none, err
	}
	flows, err := flow.Store{Home: cfg.Home}.List("")
	if err != nil {
		return none, err
	}
	var projects []string
	for _, r := range runs {
		projects = append(projects, r.Project)
	}
	for _, f := range flows {
		projects = append(projects, f.Project)
	}
	slices.Sort(projects)
	projects = slices.Compact(projects)
	if !slices.Contains(projects, a.Project) {
		if len(projects) == 0 {
			return none, core.UsageErr(fmt.Errorf("wavego has run nothing in a project named %q, or in any other", a.Project))
		}
		return none, core.UsageErr(fmt.Errorf("wavego has run nothing in a project named %q; there is %s", a.Project, strings.Join(projects, ", ")))
	}
	exe, _ := os.Executable()
	qs, err := questions.List(cmd.Context(), questions.NewEnv(cfg, st, exe), false)
	if err != nil {
		return none, err
	}
	return progress.Store{Home: cfg.Home}.Make(st, flows, qs, a, now, story)
}

// writeStory has the story of a kept report written in this process.
func writeStory(ctx context.Context, cfg config.Config, project, id string) (progress.Report, error) {
	d := progress.Deps{Cfg: cfg, Exec: progressExec}
	q, err := queue.Open(cfg.Home, cfg.Memory, mem.NewProbe())
	if err != nil {
		return progress.Report{}, giveUpStory(cfg, project, id, fmt.Errorf("the machine's queue could not be opened: %w", err))
	}
	defer q.Close()
	d.Queue = q
	dir, err := os.MkdirTemp("", "wavego-pictures-")
	if err != nil {
		return progress.Report{}, giveUpStory(cfg, project, id, err)
	}
	defer os.RemoveAll(dir)
	return progress.Store{Home: cfg.Home}.WriteStory(ctx, d, project, id, progressPictures(ctx, cfg, project, dir))
}

// progressPictures takes the pictures a story's session may look at into dir: the project's Overview, its newest
// active flow and its newest active run. Without a browser, or when one fails, there are fewer. Tests replace it.
var progressPictures = func(ctx context.Context, cfg config.Config, project, dir string) []string {
	browser, err := shot.Find(exec.LookPath)
	if err != nil {
		return nil
	}
	st, err := store.OpenWith(cfg.Home, storeOptions(cfg))
	if err != nil {
		return nil
	}
	defer st.Close()
	self, _ := os.Executable()
	base, stop, err := picturePage(ctx, st, self)
	if err != nil {
		return nil
	}
	defer stop()
	flows, _ := flow.Store{Home: cfg.Home}.List("")
	runs, _ := st.Runs(core.RunFilter{Projects: []string{project}})
	var out []string
	for i, p := range progressPages(project, flows, runs) {
		b, err := shot.Taker{Browser: browser}.Take(ctx, base, p)
		if err != nil {
			continue
		}
		path := filepath.Join(dir, fmt.Sprintf("%d.jpg", i+1))
		if os.WriteFile(path, b, 0o600) == nil {
			out = append(out, path)
		}
	}
	return out
}

// progressPages are the pages of progressPictures.
func progressPages(project string, flows []flow.State, runs []core.RunSummary) []shot.Page {
	q := url.Values{"q": {filterq.Format(core.RunFilter{Projects: []string{project}})}, "range": {"7d"}}
	out := []shot.Page{{Path: "/overview?" + q.Encode(), Height: 2000, Selector: "ov-body", Leave: []string{"ov-panel"}}}
	var newest *flow.State
	for i, f := range flows {
		if f.Project == project && f.Status == flow.FlowRunning && (newest == nil || f.Created.After(newest.Created)) {
			newest = &flows[i]
		}
	}
	if newest != nil {
		out = append(out, shot.Page{Path: "/flows?" + url.Values{"flow": {newest.ID}}.Encode(), Height: 1600, Selector: "flow-" + newest.ID})
	}
	for _, r := range runs { // newest first
		if r.Status == core.RunRunning {
			return append(out, shot.Page{Path: "/runs/" + url.PathEscape(r.ID), Height: 1600, Selector: "timeline"})
		}
	}
	return out
}

// giveUpStory keeps why the story of a report cannot be written, and returns it.
func giveUpStory(cfg config.Config, project, id string, why error) error {
	s := progress.Store{Home: cfg.Home}
	r, err := s.Load(project, id)
	if err == nil && r.Story == nil {
		r.Story = &progress.Story{Missing: why.Error()}
		err = s.Save(r)
	}
	return errors.Join(why, err)
}

// detachStory starts a background process that writes the story of a kept report.
var detachStory = func(cfg config.Config, project, id string) (warning string, err error) {
	exe, err := os.Executable()
	if err == nil {
		_, warning, err = startDetached(bg.Options{
			Unit: "wavego-progress-" + strings.ReplaceAll(time.Now().Format("20060102-150405.000000000"), ".", "-"),
			Argv: []string{exe, "progress", "--write-story", id, "--", project},
			Dir:  cfg.Home, LogPath: progress.Store{Home: cfg.Home}.Log(project, id), Env: os.Environ(),
		})
	}
	if err != nil {
		return warning, giveUpStory(cfg, project, id, fmt.Errorf("its background process could not be started: %w", err))
	}
	return warning, nil
}

func printProgress(w io.Writer, cfg config.Config, r progress.Report) {
	d := r.Data
	fmt.Fprintf(w, "%s, %s to %s\n", d.Project, d.From.Format("2 Jan 2006"), d.To.Format("2 Jan 2006"))
	for _, f := range d.Facts {
		fmt.Fprintf(w, "  %-22s %s\n", f.Label, f.Text)
	}
	fmt.Fprintf(w, "report: %s (while wavego serve runs)\n  file: %s\n", progressURL(cfg, d.Project, r.ID),
		progress.Store{Home: cfg.Home}.HTML(d.Project, r.ID))
}

func printStory(w io.Writer, s progress.Story) {
	if s.Missing != "" {
		fmt.Fprintf(w, "no story: %s\n", s.Missing)
		return
	}
	for _, l := range []struct {
		title string
		items []string
	}{{"moved", s.Moved}, {"stuck", s.Stuck}, {"next", s.Next}} {
		if len(l.items) == 0 {
			l.items = []string{"nothing"}
		}
		fmt.Fprintf(w, "%s:\n  %s\n", l.title, strings.Join(l.items, "\n  "))
	}
	if s.Left > 0 {
		fmt.Fprintf(w, "left out for a number that is not in the data: %d\n", s.Left)
	}
}

// newProgressCmd is `wavego progress <project>` (v2.28 SPEC S8): a report of how a project is going.
func newProgressCmd() *cobra.Command {
	var days int
	var from, to, story string
	var noStory, detach bool
	cmd := &cobra.Command{
		Use:   "progress <project> [--days N | --from <day> --to <day>] [--no-story] [--detach]",
		Short: "Make a report of how a project is going: numbers, charts and a short story",
		Long: "The numbers and charts come from wavego's own history. One read-only session then writes the story;\n" +
			"--no-story, or progress.story = false in the config, leaves it out. The last 20 reports of a project are kept.",
		Args: usageArgs(1, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return core.UsageErr(err)
			}
			ctx, cancel := context.WithCancel(cmd.Context())
			defer cancel()
			ints, stop := interrupts()
			defer stop()
			go func() {
				select {
				case <-ints:
					cancel()
				case <-ctx.Done():
				}
			}()
			out := cmd.OutOrStdout()
			if story != "" { // the background process of --detach
				r, err := writeStory(ctx, cfg, args[0], story)
				if err == nil {
					printStory(out, *r.Story)
				}
				return err
			}
			printConfigWarnings(cmd, cfg)
			now := time.Now()
			a := progress.Ask{Project: args[0]}
			if a.From, a.To, err = progressRange(days, cmd.Flags().Changed("days"), from, to, now); err != nil {
				return core.UsageErr(err)
			}
			st, err := store.OpenWith(cfg.Home, store.Options{ReadDays: cfg.Retention.ReadDays, UnreadDays: cfg.Retention.UnreadDays})
			if err != nil {
				return err
			}
			defer st.Close()
			r, err := makeProgress(cmd, cfg, st, a, now, cfg.Progress.Story && !noStory)
			if err != nil {
				return err
			}
			printProgress(out, cfg, r)
			switch {
			case r.Story != nil:
			case detach:
				warning, err := detachStory(cfg, a.Project, r.ID)
				if warning != "" {
					fmt.Fprintln(out, "warning: "+warning)
				}
				if err != nil {
					return err
				}
				fmt.Fprintln(out, "the story is being written in the background; the report shows it in a few minutes")
				return nil
			default:
				fmt.Fprintln(out, "writing the story; Ctrl-C leaves it out")
				if r, err = writeStory(ctx, cfg, a.Project, r.ID); err != nil {
					return err
				}
			}
			printStory(out, *r.Story)
			return nil
		},
	}
	f := cmd.Flags()
	f.IntVar(&days, "days", progress.DefaultDays, "how many days back from now")
	f.StringVar(&from, "from", "", "the first day, such as 2026-12-01")
	f.StringVar(&to, "to", "", "the last day, included; default now")
	f.BoolVar(&noStory, "no-story", false, "numbers and charts only; no session starts")
	f.BoolVar(&detach, "detach", false, "write the story in the background")
	f.StringVar(&story, "write-story", "", "")
	_ = f.MarkHidden("write-story")
	return cmd
}
