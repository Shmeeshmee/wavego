package store_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

func titles(t *testing.T, st *store.Store) map[string]string {
	t.Helper()
	runs, err := st.Runs(core.RunFilter{})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, r := range runs {
		out[r.ID] = r.Title
	}
	return out
}

// The title of a run comes from its frozen plan, or from the packages of a land, a test and a deploy; it
// outlives the run's folder, and a line written without one gets what the line can tell.
func TestRunTitles(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	st, _ := open(t, home, core.NewFakeClock(storetest.Start), store.Options{})
	run := func(m core.RunMeta, pkgs []core.PackageID, more ...core.Event) string {
		m.Repo = "/seed/example-app"
		r, err := st.CreateRun(m)
		if err != nil {
			t.Fatal(err)
		}
		emit(t, r, core.EvRunStarted, 0, "", core.RunStartedData{ID: r.ID(), Project: "example-app", Repo: m.Repo, Plan: m.PlanDir,
			Prefix: m.Prefix, Batches: [][]core.PackageID{pkgs}})
		for _, e := range more {
			if err := r.Emit(e); err != nil {
				t.Fatal(err)
			}
		}
		emit(t, r, core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunFinished})
		return r.ID()
	}
	want := map[string]string{}
	want[run(core.RunMeta{PlanDir: "docs/v3", Prefix: "ex3", Plan: &core.Plan{Prefix: "ex3", Title: "example-app v3: due dates (#7)"}},
		[]core.PackageID{"1.1"})] = "Due dates"
	want[run(core.RunMeta{PlanDir: "docs/v4", Prefix: "ex4"}, []core.PackageID{"1.1"})] = "v4"
	want[run(core.RunMeta{Prefix: core.LandPrefix}, []core.PackageID{"pr-24", "pr-25"})] = "Landed pull requests #24, #25"
	want[run(core.RunMeta{Prefix: core.TestPrefix}, []core.PackageID{"read-api", "write-api"},
		core.NewEvent(core.EvTestStarted, core.TestStartedData{Where: "local", Areas: []string{"Read API", "Write API"}}))] =
		"Tested Read API and Write API, local"
	want[run(core.RunMeta{Prefix: core.DeployPrefix}, []core.PackageID{core.DeployPkg("abc1234def")})] = "Deploy of abc1234"
	check := func(when string) {
		t.Helper()
		got := titles(t, st)
		for id, w := range want {
			if got[id] != w {
				t.Errorf("%s: title of %s = %q, want %q", when, id, got[id], w)
			}
		}
	}
	check("with folders")
	projects := filepath.Join(home, "projects")
	if err := os.Rename(projects, projects+".away"); err != nil {
		t.Fatal(err)
	}
	check("folders gone")

	// The same lines as an older wavego wrote them.
	p := filepath.Join(home, "history.jsonl")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	old := string(b)
	for id, w := range want {
		old = strings.Replace(old, `"title":"`+w+`"`, `"old":""`, 1)
		switch w {
		case "Due dates":
			want[id] = "v3"
		case "Tested Read API and Write API, local":
			want[id] = "Tested read-api and write-api"
		}
	}
	if strings.Contains(old, `"title"`) {
		t.Fatalf("a title is left: %s", old)
	}
	if err := os.WriteFile(p, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	check("old lines")
	if err := os.Rename(projects+".away", projects); err != nil {
		t.Fatal(err)
	}
	for id, w := range want {
		if w == "v3" {
			want[id] = "Due dates" // the folder still has the plan
		}
	}
	check("old lines with folders")
}
