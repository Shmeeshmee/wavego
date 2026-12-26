package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	bg "github.com/Shmeeshmee/wavego/internal/detach"
	"github.com/Shmeeshmee/wavego/internal/flow"
	"github.com/Shmeeshmee/wavego/internal/progress"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// progressHome is a wavego home with the seeded runs and a session that answers with a story; started counts them.
func progressHome(t *testing.T) (home string, started *int) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("WAVEGO_HOME", home)
	t.Setenv("WAVEGO_CONFIG", filepath.Join(home, "config.toml"))
	storetest.Seed(t, home)
	started = new(int)
	old, pictures := progressExec, progressPictures
	t.Cleanup(func() { progressExec, progressPictures = old, pictures })
	progressPictures = func(context.Context, config.Config, string, string) []string { return nil }
	progressExec = func(_ context.Context, _ string, _, _ []string, line func([]byte)) (int, string, error) {
		*started++
		b, _ := json.Marshal(map[string]any{"type": "result", "result": "## Moved\n- The export moved.\n## Stuck\n- Nothing.\n## Next\n- Nothing.\n", "total_cost_usd": 0.1})
		line(b)
		return 0, "", nil
	}
	return home, started
}

func runProgress(t *testing.T, args ...string) (string, error) {
	t.Helper()
	root := NewRoot("test")
	var out strings.Builder
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(append([]string{"progress"}, args...))
	err := root.Execute()
	return out.String(), err
}

// The seeded runs started in November 2026: a range that holds them whatever day the test runs.
var seededRange = []string{storetest.ProjectA, "--from", "2026-11-20", "--to", "2026-12-05"}

func onlyReport(t *testing.T, home string) progress.Report {
	t.Helper()
	l, err := progress.Store{Home: home}.List("")
	if err != nil || len(l) != 1 {
		t.Fatalf("%d reports, %v", len(l), err)
	}
	return l[0]
}

func TestProgressWritesTheStory(t *testing.T) {
	home, started := progressHome(t)
	out, err := runProgress(t, seededRange...)
	if err != nil {
		t.Fatal(err, out)
	}
	r := onlyReport(t, home)
	if *started != 1 || r.Story == nil || r.Story.Missing != "" || len(r.Story.Moved) != 1 {
		t.Fatalf("%d sessions, story %+v", *started, r.Story)
	}
	for _, want := range []string{"/reports/" + storetest.ProjectA + "/" + r.ID, "Packages done", "The export moved."} {
		if !strings.Contains(out, want) {
			t.Errorf("the output lacks %q:\n%s", want, out)
		}
	}
	if got := r.Data.To.Format("2006-01-02"); got != "2026-12-05" {
		t.Errorf("the report ends on %s", got)
	}
}

func TestProgressNoStory(t *testing.T) {
	for _, how := range []string{"flag", "setting", "detach"} {
		t.Run(how, func(t *testing.T) {
			home, started := progressHome(t)
			args := seededRange
			switch how {
			case "flag":
				args = append(args[:len(args):len(args)], "--no-story")
			case "detach":
				args = append(args[:len(args):len(args)], "--no-story", "--detach")
			default:
				if err := os.WriteFile(config.Path(), []byte("[progress]\nstory = false\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			old := startDetached
			t.Cleanup(func() { startDetached = old })
			startDetached = func(bg.Options) (string, string, error) { t.Error("a process was started"); return "", "", nil }
			out, err := runProgress(t, args...)
			if err != nil {
				t.Fatal(err, out)
			}
			if r := onlyReport(t, home); *started != 0 || r.Story == nil || r.Story.Missing != "the story is turned off" {
				t.Fatalf("%d sessions, story %+v", *started, r.Story)
			}
		})
	}
}

func TestProgressDetach(t *testing.T) {
	home, started := progressHome(t)
	old := startDetached
	t.Cleanup(func() { startDetached = old })
	var o bg.Options
	startDetached = func(in bg.Options) (string, string, error) { o = in; return bg.HowUnit, "", nil }
	if out, err := runProgress(t, append(seededRange[:len(seededRange):len(seededRange)], "--detach")...); err != nil {
		t.Fatal(err, out)
	}
	r := onlyReport(t, home)
	if *started != 0 || r.Story != nil || len(o.Argv) < 3 || o.Argv[1] != "progress" {
		t.Fatalf("%d sessions, story %+v, started %q", *started, r.Story, o.Argv)
	}
	// The background process writes the story of that report, once.
	for range 2 {
		if out, err := runProgress(t, o.Argv[2:]...); err != nil || !strings.Contains(out, "The export moved.") {
			t.Fatal(err, out)
		}
	}
	if r = onlyReport(t, home); r.Story == nil || *started != 1 {
		t.Fatalf("%d sessions, story %+v", *started, r.Story)
	}
}

func TestProgressDetachFails(t *testing.T) {
	home, _ := progressHome(t)
	old := startDetached
	t.Cleanup(func() { startDetached = old })
	startDetached = func(bg.Options) (string, string, error) { return "", "", errors.New("no room") }
	if _, err := runProgress(t, append(seededRange[:len(seededRange):len(seededRange)], "--detach")...); err == nil {
		t.Fatal("no error")
	}
	if r := onlyReport(t, home); r.Story == nil || !strings.Contains(r.Story.Missing, "no room") {
		t.Fatalf("story %+v", r.Story)
	}
}

func TestProgressRefuses(t *testing.T) {
	home, _ := progressHome(t)
	for _, args := range [][]string{{}, {"nobody"}, {"alpha", "--days", "0"}, {"alpha", "--days", "3", "--from", "2026-12-01"},
		{"alpha", "--from", "yesterday"}, {"alpha", "--from", "2026-11-05", "--to", "2026-11-01"}} {
		if out, err := runProgress(t, args...); err == nil {
			t.Errorf("%q was accepted:\n%s", args, out)
		}
	}
	if l, _ := (progress.Store{Home: home}).List(""); len(l) != 0 {
		t.Errorf("%d reports were made", len(l))
	}
}

func TestProgressRange(t *testing.T) {
	now := time.Date(2026, 12, 23, 18, 0, 0, 0, time.UTC)
	for _, c := range []struct{ from, to, a, b string }{
		{"", "", "2026-12-16 18:00", "2026-12-23 18:00"},
		{"2026-12-01", "", "2026-12-01 00:00", "2026-12-23 18:00"},
		{"2026-12-01", "2026-12-10", "2026-12-01 00:00", "2026-12-10 23:59"},
		{"2026-12-01", "2026-12-23", "2026-12-01 00:00", "2026-12-23 18:00"},
	} {
		a, b, err := progressRange(7, false, c.from, c.to, now)
		if err != nil || a.Format("2006-01-02 15:04") != c.a || b.Format("2006-01-02 15:04") != c.b {
			t.Errorf("%q to %q: %s to %s, %v", c.from, c.to, a, b, err)
		}
	}
}

func TestProgressPages(t *testing.T) {
	flows := []flow.State{
		{Meta: flow.Meta{ID: "f1", Project: "alpha"}, Status: flow.FlowRunning},
		{Meta: flow.Meta{ID: "f2", Project: "alpha", Created: time.Now()}, Status: flow.FlowRunning},
		{Meta: flow.Meta{ID: "f3", Project: "beta", Created: time.Now().Add(time.Hour)}, Status: flow.FlowRunning},
	}
	p := progressPages("alpha", flows, []core.RunSummary{{ID: "r3", Status: core.RunFinished}, {ID: "r2", Status: core.RunRunning}, {ID: "r1", Status: core.RunRunning}})
	if len(p) != 3 || !strings.Contains(p[0].Path, "alpha") || p[1].Selector != "flow-f2" || p[2].Path != "/runs/r2" {
		t.Errorf("%+v", p)
	}
	if p = progressPages("alpha", nil, nil); len(p) != 1 {
		t.Errorf("%+v", p)
	}
}
