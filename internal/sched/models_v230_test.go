package sched

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
)

// modelPlan writes a RUN.tsv of one batch with header lines and rows of "<id> <model> <effort>".
func modelPlan(t *testing.T, w *world, header string, rows ...string) {
	t.Helper()
	var ids []string
	table := "# package\ttickets\ttitle\tmodel\teffort\n"
	for _, row := range rows {
		f := strings.Fields(row)
		ids = append(ids, f[0])
		table += f[0] + "\t-\tPackage " + f[0] + "\t" + f[1] + "\t" + f[2] + "\n"
	}
	writeFile(t, filepath.Join(w.root, planDir, "RUN.tsv"),
		"# prefix: "+prefix+"\n# title: test plan\n"+header+"# batch: "+strings.Join(ids, " ")+"\n"+table)
}

// useModels sets the machine's model and effort and the project's entries, written "<use>=<model>/<effort>".
func useModels(t *testing.T, w *world, model, effort string, entries ...string) {
	t.Helper()
	for i, e := range entries {
		entries[i] = w.root + ":" + e
	}
	m, errs := config.ParseModels(entries)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	w.tune = func(d *Deps) { d.Cfg.Run.Model, d.Cfg.Run.Effort, d.Cfg.Models = model, effort, m }
}

// ranOn is what a session was started with: "model (source) effort (source)".
func ranOn(s core.SessionSpec) string {
	return s.Model + " (" + s.ModelFrom + ") " + s.Effort + " (" + s.EffortFrom + ")"
}

func dryRunOf(t *testing.T, w *world) string {
	t.Helper()
	o := w.opts()
	o.DryRun = true
	if _, err := Run(context.Background(), w.deps(), o); err != nil {
		t.Fatal(err)
	}
	return w.out.String()
}

// TestModelSources (v2.30 SPEC S2): a package and an integration take the model and the effort, each on its
// own, from the first place that names it, and the session and the dry run say which.
func TestModelSources(t *testing.T) {
	for _, c := range []struct {
		name, header, row string
		model, effort     string // the machine's
		project           []string
		pkg, integration  string
	}{
		{"row", "# model: opus\n", "1.1 haiku low", "fable", "medium", []string{"all=sonnet/high"},
			"haiku (row) low (row)", "opus (plan) high (project)"},
		{"plan", "# model: opus\n# effort: max\n", "1.1 - -", "fable", "medium", []string{"all=sonnet/high"},
			"opus (plan) max (plan)", "opus (plan) max (plan)"},
		{"integrate-model", "# integrate-model: haiku\n", "1.1 - -", "fable", "medium", []string{"all=sonnet/high"},
			"sonnet (project) high (project)", "haiku (plan) high (project)"},
		{"project per use", "", "1.1 - -", "fable", "medium", []string{"package=opus", "integration=haiku/low", "all=sonnet/high"},
			"opus (project) high (project)", "haiku (project) low (project)"},
		{"machine", "", "1.1 - -", "fable", "medium", []string{"fix=opus/high"},
			"fable (machine) medium (machine)", "fable (machine) medium (machine)"},
		{"claude", "", "1.1 - -", "", "", nil, " (claude)  (claude)", " (claude)  (claude)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, "1.1")
			modelPlan(t, w, c.header, c.row)
			useModels(t, w, c.model, c.effort, c.project...)
			if err := w.wait(w.start(w.opts())); err != nil {
				t.Fatal(err)
			}
			if len(w.launc.specs) != 2 {
				t.Fatalf("%d sessions, want 2", len(w.launc.specs))
			}
			if got := ranOn(w.launc.specs[0]); got != c.pkg {
				t.Errorf("package on %q, want %q", got, c.pkg)
			}
			if got := ranOn(w.launc.specs[1]); got != c.integration {
				t.Errorf("integration on %q, want %q", got, c.integration)
			}
		})
	}
}

// TestModelsMixedPlan: in one plan each package has its own source; the dry run says it and starts nothing.
func TestModelsMixedPlan(t *testing.T) {
	w := newWorld(t, "1.1 1.2 1.3")
	modelPlan(t, w, "", "1.1 - -", "1.2 haiku -", "1.3 - low")
	useModels(t, w, "fable", "medium", "all=opus")
	out := dryRunOf(t, w)
	for _, want := range []string{
		"1.1      model opus (project), effort medium,",
		"1.2      model haiku (row), effort medium,",
		"1.3      model opus (project), effort low,",
		"integration in ", ": model opus (project), effort medium, prompt",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the dry run lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "pins ") || strings.Contains(out, "project's setting is not used") {
		t.Errorf("the dry run warns about nothing:\n%s", out)
	}
	if w.launc.started() != 0 {
		t.Error("the dry run started a session")
	}
	if err := w.wait(w.start(w.opts())); err != nil {
		t.Fatal(err)
	}
	got := map[core.PackageID]string{}
	for _, s := range w.launc.specs {
		got[pkgOf(s)] = ranOn(s)
	}
	for id, want := range map[core.PackageID]string{"1.1": "opus (project) medium (machine)",
		"1.2": "haiku (row) medium (machine)", "1.3": "opus (project) low (row)"} {
		if got[id] != want {
			t.Errorf("%s on %q, want %q", id, got[id], want)
		}
	}
}

// TestDryRunModelNotes: a pinned version is named once per place that sets it, and a header that hides the
// project's setting is said once.
func TestDryRunModelNotes(t *testing.T) {
	const hidden = "the plan's header sets the model, so the project's setting is not used"
	for _, c := range []struct {
		name, header, machine string
		rows, project, want   []string
		hidden                int
	}{
		{"row and header pin", "# model: claude-opus-5-5\n", "", []string{"1.1 - -", "1.2 claude-haiku-5-5 -", "1.3 - -"}, []string{"all=opus"},
			[]string{"warning: package 1.2 pins claude-haiku-5-5; `haiku` follows the newest version\n",
				"warning: the plan's header pins claude-opus-5-5; `opus` follows the newest version\n"}, 1},
		{"integrate-model pins", "# integrate-model: claude-opus-5-5\n", "", []string{"1.1 - -"}, []string{"all=sonnet"},
			[]string{"warning: the plan's integrate-model pins claude-opus-5-5; `opus` follows"}, 0},
		{"the project pins", "", "", []string{"1.1 - -", "1.2 - -"}, []string{"all=claude-opus-5-5"},
			[]string{"warning: the project's setting (models.by_repo) pins claude-opus-5-5; `opus` follows"}, 0},
		{"the machine pins", "", "claude-opus-5-5", []string{"1.1 - -"}, nil,
			[]string{"warning: the machine's setting (run.model) pins claude-opus-5-5; `opus` follows"}, 0},
		{"only integrations set by the project", "# model: opus\n", "", []string{"1.1 - -"}, []string{"integration=haiku"}, nil, 1},
		{"no project setting", "# model: opus\n", "fable", []string{"1.1 - -"}, nil, nil, 0},
		{"the project sets the effort only", "# model: opus\n", "", []string{"1.1 - -"}, []string{"all=/high"}, nil, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, "1.1 1.2 1.3")
			modelPlan(t, w, c.header, c.rows...)
			useModels(t, w, c.machine, "", c.project...)
			out := dryRunOf(t, w)
			for _, want := range c.want {
				if strings.Count(out, want) != 1 {
					t.Errorf("the dry run does not say %q once:\n%s", want, out)
				}
			}
			if n := strings.Count(out, " pins "); n != len(c.want) {
				t.Errorf("%d pin warnings, want %d:\n%s", n, len(c.want), out)
			}
			if n := strings.Count(out, hidden); n != c.hidden {
				t.Errorf("the hidden setting is said %d times, want %d:\n%s", n, c.hidden, out)
			}
		})
	}
}

// TestResumeKeepsModel: `wavego resume` continues a session on the model and effort it ran on although the
// settings changed; a package that starts fresh takes the settings of now.
func TestResumeKeepsModel(t *testing.T) {
	for _, c := range []struct {
		name    string
		started core.SessionStartedData
		want    string
	}{
		{"alias", core.SessionStartedData{Model: "claude-opus-5-5", ModelFrom: core.FromProject, Asked: "opus", Effort: "high", EffortFrom: core.FromMachine},
			"claude-opus-5-5 (project) high (machine)"},
		{"context mark", core.SessionStartedData{Model: "claude-opus-5-5", ModelFrom: core.FromPlan, Asked: "opus[1m]", Effort: "high", EffortFrom: core.FromPlan},
			"claude-opus-5-5[1m] (plan) high (plan)"},
		{"claude decided", core.SessionStartedData{Model: "claude-opus-5-5", ModelFrom: core.FromClaude, EffortFrom: core.FromClaude},
			"claude-opus-5-5 (claude) low (project)"},
		{"before v2.30", core.SessionStartedData{Model: "claude-opus-5-5", Effort: "high"}, "claude-opus-5-5 () high ()"},
		{"nothing recorded", core.SessionStartedData{}, "sonnet (project) low (project)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, "1.1 1.2")
			useModels(t, w, "fable", "medium", "all=sonnet/low")
			c.started.SessionID = "s1"
			w.repo.worktrees[w.repo.WorktreePath(prefix, "1.1")] = true
			r := w.store.add(t,
				ev(core.EvRunStarted, 0, "", core.RunStartedData{ID: "old", Prefix: prefix, Plan: planDir, Feature: feature, PID: 99,
					Batches: [][]core.PackageID{{"1.1", "1.2"}}}),
				ev(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: []core.PackageID{"1.1", "1.2"}, BaseHead: "base000"}),
				ev(core.EvPkgQueued, 1, "1.1", core.PkgQueuedData{Lease: "l"}),
				ev(core.EvPkgWorktree, 1, "1.1", core.PkgWorktreeData{Path: w.repo.WorktreePath(prefix, "1.1")}),
				ev(core.EvSessionStarted, 1, "1.1", c.started),
				ev(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunInterrupted, Reason: "signal"}))
			w.repo.verdicts["1.1"] = core.Verdict{Stage: core.StageVerify, Reason: "not committed"}
			w.launc.scripts["1.1"] = func(s core.SessionSpec) core.SessionResult {
				w.repo.mu.Lock()
				delete(w.repo.verdicts, "1.1")
				w.repo.mu.Unlock()
				writeReport(s, "STATUS: done")
				return core.SessionResult{}
			}
			if err := Resume(context.Background(), w.deps(), r.ID(), Options{}); err != nil {
				t.Fatalf("resume: %v\n%s", err, w.out.String())
			}
			got := map[core.PackageID]core.SessionSpec{}
			for _, s := range w.launc.specs {
				got[pkgOf(s)] = s
			}
			if s := got["1.1"]; s.ResumeID != "s1" || ranOn(s) != c.want {
				t.Errorf("1.1 resumed %q on %q, want s1 on %q", s.ResumeID, ranOn(s), c.want)
			}
			if s := got["1.2"]; s.ResumeID != "" || ranOn(s) != "sonnet (project) low (project)" {
				t.Errorf("1.2 resumed %q on %q, want a fresh session on the project's model", s.ResumeID, ranOn(s))
			}
		})
	}
}

// TestRateLimitKeepsModel: a package and an integration resumed after a rate limit stay on the version the
// alias meant when they started.
func TestRateLimitKeepsModel(t *testing.T) {
	for _, id := range []core.PackageID{"1.1", core.IntegrationPkg(1)} {
		t.Run(string(id), func(t *testing.T) {
			w := newWorld(t, "1.1")
			useModels(t, w, "", "", "all=opus/high")
			w.launc.runs = map[string]string{"opus": "claude-opus-5-5"}
			w.launc.scripts[id] = limitedOnce(func() time.Time { return w.clock.Now().Add(-time.Minute) })
			if err := w.wait(w.start(w.opts())); err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, s := range w.launc.specs {
				if pkgOf(s) == id {
					got = append(got, ranOn(s))
				}
			}
			want := "opus (project) high (project), claude-opus-5-5 (project) high (project)"
			if strings.Join(got, ", ") != want {
				t.Errorf("sessions on %q, want %q", got, want)
			}
		})
	}
}

// TestTriageUsesProjectModel: triage follows the project's setting for packages, below the plan's header.
func TestTriageUsesProjectModel(t *testing.T) {
	for header, want := range map[string]string{"": "--model sonnet --effort low", "# model: opus\n": "--model opus --effort low"} {
		w := newWorld(t, "1.1")
		recordTriage(t, w)
		modelPlan(t, w, header, "1.1 haiku -")
		useModels(t, w, "fable", "medium", "package=sonnet/low", "all=haiku/high")
		tune := w.tune
		var argv []string
		w.tune = func(d *Deps) {
			tune(d)
			d.TriageExec = func(_ context.Context, _ string, a, _ []string, _ func([]byte)) (int, string, error) {
				argv = a
				return 0, "", nil
			}
		}
		w.launc.scripts["1.1"] = func(core.SessionSpec) core.SessionResult { return core.SessionResult{Exit: 3, Error: "boom"} }
		if err := w.wait(w.start(w.opts())); !errors.Is(err, core.ErrStopped) {
			t.Fatalf("err %v", err)
		}
		if got := strings.Join(argv, " "); !strings.Contains(got, want) {
			t.Errorf("header %q: triage ran %q, want %q", header, got, want)
		}
	}
}
