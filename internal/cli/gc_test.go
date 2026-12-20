package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

func gcRun(t *testing.T, home string, args ...string) (string, string, int) {
	t.Helper()
	t.Setenv("WAVEGO_HOME", home)
	t.Setenv("WAVEGO_CONFIG", filepath.Join(t.TempDir(), "none.toml"))
	var o, e bytes.Buffer
	code := Main("test", append([]string{"gc"}, args...), &o, &e)
	return o.String(), e.String(), code
}

func TestGCCommand(t *testing.T) {
	home := t.TempDir()
	ids := storetest.Seed(t, home)
	old := gcNow
	gcNow = func() time.Time { return storetest.Start.Add(365 * 24 * time.Hour) }
	t.Cleanup(func() { gcNow = old })

	out, errOut, code := gcRun(t, home, "--dry-run")
	if code != 0 || strings.Count(out, "would remove ") != 3 || strings.Contains(out, ids[3]) {
		t.Fatalf("dry run: exit %d\n%s%s", code, out, errOut)
	}
	if m, _ := filepath.Glob(filepath.Join(home, "projects", "*", "runs", "*")); len(m) != 4 {
		t.Fatalf("dry run removed folders: %v", m)
	}

	// An emptied history comes back with --reindex.
	for _, f := range []string{"history.jsonl", "projects.json"} {
		if err := os.Remove(filepath.Join(home, f)); err != nil {
			t.Fatal(err)
		}
	}
	out, errOut, code = gcRun(t, home, "--reindex")
	if code != 0 || !strings.Contains(out, "reindexed 4 run(s)") || strings.Count(out, "removed ") != 3 {
		t.Fatalf("reindex: exit %d\n%s%s", code, out, errOut)
	}
	if m, _ := filepath.Glob(filepath.Join(home, "projects", "*", "runs", "*")); len(m) != 1 {
		t.Fatalf("folders left: %v", m)
	}
	st, err := store.OpenWith(home, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if runs, _ := st.Runs(core.RunFilter{}); len(runs) != 4 {
		t.Fatalf("%d runs after gc", len(runs))
	}
	if b, err := os.ReadFile(filepath.Join(home, "history.jsonl")); err != nil || !strings.Contains(string(b), ids[0]) {
		t.Fatalf("history after gc: %v", err)
	}

	out, _, code = gcRun(t, home)
	if code != 0 || !strings.Contains(out, "nothing to remove") {
		t.Fatalf("second gc: exit %d %s", code, out)
	}
}

func TestGCCommandAsksOnlyWithARemote(t *testing.T) {
	home := t.TempDir()
	storetest.Seed(t, home)
	old, oldRemote := gcNow, gcHasRemote
	gcNow = func() time.Time { return storetest.Start.Add(2 * 24 * time.Hour) }
	var repos []string
	gcHasRemote = func(repo string) bool { repos = append(repos, repo); return false }
	t.Cleanup(func() { gcNow, gcHasRemote = old, oldRemote })
	if out, errOut, code := gcRun(t, home); code != 0 {
		t.Fatalf("exit %d\n%s%s", code, out, errOut)
	}
	// The seed's only pull request is run 0's, in RepoA; without a remote it is never asked about.
	if len(repos) != 1 || repos[0] != storetest.RepoA {
		t.Fatalf("remote looked up for %v", repos)
	}
}
