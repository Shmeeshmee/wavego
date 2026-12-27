package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// v2.33 SPEC G5: `wavego plan put` of a graph plan says its longest chain, how many can run at once and its
// warnings, estimated from the history.
func TestPlanPutGraph(t *testing.T) {
	home := t.TempDir()
	t.Setenv("WAVEGO_HOME", home)
	line := store.HistoryLine{RunSummary: core.RunSummary{ID: "old-1", Project: "example-app", Prefix: "old"}}
	for i := range 10 {
		p := store.HistoryPkg{ID: core.PackageID(fmt.Sprintf("1.%d", i)), Verdict: core.PkgDone, Type: "ui",
			Duration: 10 * time.Minute, Ended: time.Now().Add(-time.Hour)}
		if i%2 == 0 {
			p.Type, p.Duration = "contracts", time.Hour
		}
		line.Packages = append(line.Packages, p)
	}
	b, err := json.Marshal(line)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "history.jsonl"), append(b, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := store.OpenWith(home, store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	old := openPlanEnv
	openPlanEnv = func(*cobra.Command) (planEnv, error) {
		return planEnv{plans: newFakeStore(), project: "example-app", runs: st}, nil
	}
	t.Cleanup(func() { openPlanEnv = old })

	folder := filepath.Join(t.TempDir(), "demo")
	writePlan(t, folder)
	for n, s := range map[string]string{
		"RUN.tsv":                "# prefix: sp\n# package\ttitle\ttype\tafter\n0.1\tA\tcontracts\t-\n1.1\tB\tui\t0.1\n1.2\tC\tui\t0.1\n",
		"IMPLEMENTATION_PLAN.md": "### 0.1 A\n\nDo.\n\n### 1.1 B\n\nDo.\n\n### 1.2 C\n\nDo.\n"} {
		if err := os.WriteFile(filepath.Join(folder, n), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out, errOut, code := run(t, "plan", "put", folder)
	if code != 0 {
		t.Fatalf("put: %d %s%s", code, out, errOut)
	}
	for _, want := range []string{
		"stored plan demo of project example-app: 3 package(s), each starts when what it is after is merged\n" +
			"  longest chain: 0.1 > 1.1, 1h10m\n  at most 2 package(s) can run at once\n",
		"warning: no \"# merge-check:\" line",
		"warning: package 0.1: every other package waits on it, and it is estimated at 1h against 10m for the others; split it\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("put lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "batch") {
		t.Errorf("put names batches:\n%s", out)
	}
}
