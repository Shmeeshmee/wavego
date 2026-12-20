package store_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// TestFindRunAcrossProjects: FindRun finds a run of each of two projects by id alone, a waiting run (no
// run.started) by its run.json, and says not found for an unknown or malformed id.
func TestFindRunAcrossProjects(t *testing.T) {
	home := t.TempDir()
	ids := storetest.Seed(t, home)
	waiting := storetest.SeedWaiting(t, home, storetest.Start.Add(10*24*time.Hour), ids[3])
	st, err := store.OpenWith(home, store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, c := range []struct{ id, repo, project string }{
		{ids[0], storetest.RepoA, storetest.ProjectA},
		{ids[2], storetest.RepoB, storetest.ProjectB},
		{waiting, storetest.RepoB, storetest.ProjectB},
	} {
		repo, project, ok, err := st.Query().FindRun(c.id)
		if err != nil || !ok || repo != c.repo || project != c.project {
			t.Errorf("%s: %q %q %t %v, want %s %s", c.id, repo, project, ok, err, c.repo, c.project)
		}
	}
	for _, id := range []string{"zz-20990101-000000", "", "  ", "../x", "a*", ids[0] + "/.."} {
		if repo, project, ok, err := st.FindRun(id); ok || err != nil || repo != "" || project != "" {
			t.Errorf("%q: %q %q %t %v", id, repo, project, ok, err)
		}
	}
}

// TestFindRunAfterGC: an ended run whose folder is gone is found by its history line (run.finished wrote it).
func TestFindRunAfterGC(t *testing.T) {
	home := t.TempDir()
	ids := storetest.Seed(t, home)
	st, err := store.OpenWith(home, store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := os.RemoveAll(filepath.Join(home, "projects", storetest.ProjectB, "runs", ids[2])); err != nil {
		t.Fatal(err)
	}
	repo, project, ok, err := st.FindRun(ids[2])
	if err != nil || !ok || repo != storetest.RepoB || project != storetest.ProjectB {
		t.Fatalf("%q %q %t %v", repo, project, ok, err)
	}
}

// TestSeedHeld: the held fake reads back as a run stopped by a hold on 1.1 before batch 2 ran.
func TestSeedHeld(t *testing.T) {
	home := t.TempDir()
	id := storetest.SeedHeld(t, home, storetest.Start)
	st, err := store.OpenWith(home, store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, err := st.OpenRun(id)
	if err != nil {
		t.Fatal(err)
	}
	s, err := r.State()
	if err != nil {
		t.Fatal(err)
	}
	p, b := s.Pkg(storetest.HeldPkg), s.Batch(storetest.HeldBatch)
	if s.Status != core.RunStopped || p == nil || !p.Held || p.Status != core.PkgHeld || b.Status != core.BatchHeld ||
		s.Batch(1).Status != core.BatchDone {
		t.Fatalf("%s %+v", s.Status, s.Batches)
	}
}
