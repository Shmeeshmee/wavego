package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/planstore"
)

type countingRepairer struct {
	calls             int
	restored, removed []string
	err               error
}

func (c *countingRepairer) Repair() ([]string, []string, error) {
	c.calls++
	return c.restored, c.removed, c.err
}

// TestRepairPlansOncePerProcess: the command line repairs the plan store once per process and warns about
// each plan put back and each folder removed; a healthy store says nothing.
func TestRepairPlansOncePerProcess(t *testing.T) {
	oldOnce, oldOpen := repairOnce, openRepairer
	t.Cleanup(func() { repairOnce, openRepairer = oldOnce, oldOpen })
	fake := &countingRepairer{restored: []string{"example-app/demo"}, removed: []string{"example-app/.put-demo-1"},
		err: errors.New("permission denied")}
	repairOnce, openRepairer = &sync.Once{}, func(string) planRepairer { return fake }
	var out strings.Builder
	repairPlans("/home/user/.wavego", &out)
	repairPlans("/home/user/.wavego", &out)
	if fake.calls != 1 {
		t.Fatalf("Repair called %d times", fake.calls)
	}
	for _, want := range []string{
		"wavego: warning: the stored plan example-app/demo was missing after an interrupted put; its version before (demo.prev) was put back\n",
		"wavego: warning: the half-written plan folder example-app/.put-demo-1, left by an interrupted put, was removed\n",
		"wavego: warning: the plan store could not be repaired: permission denied",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	var quiet strings.Builder
	writeRepair(&quiet, nil, nil, nil)
	if quiet.Len() != 0 {
		t.Errorf("a healthy store said %q", quiet.String())
	}
}

// TestRepairPlansRealStore: through the real store, a lone <name>.prev is put back.
func TestRepairPlansRealStore(t *testing.T) {
	oldOnce := repairOnce
	t.Cleanup(func() { repairOnce = oldOnce })
	repairOnce = &sync.Once{}
	home := t.TempDir()
	ps := planstore.Open(home)
	files := map[string][]byte{"RUN.tsv": []byte("# prefix: ex\n# batch: 1.1\n1.1\t\tOne\n"),
		"IMPLEMENTATION_PLAN.md": []byte("# Plan\n\n### 1.1 One\n")}
	if _, probs, err := ps.Put("example-app", "demo", files, nil); err != nil || len(probs) > 0 {
		t.Fatal(probs, err)
	}
	dir := filepath.Join(home, "projects", "example-app", "plans")
	if err := os.Rename(filepath.Join(dir, "demo"), filepath.Join(dir, "demo.prev")); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	repairPlans(home, &out)
	if _, _, err := ps.Get("example-app", "demo"); err != nil || !strings.Contains(out.String(), "example-app/demo") {
		t.Fatalf("get %v, output %q", err, out.String())
	}
}
