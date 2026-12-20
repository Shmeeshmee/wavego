package mcp

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/planstore"
)

// TestStartStoredPlanAfter: wave_start passes after (and branch) for a stored plan as for a folder; the run
// waits (v2.0 SPEC §2).
func TestStartStoredPlanAfter(t *testing.T) {
	e, _ := setupPlans(t)
	e.call(ToolPlan, map[string]any{"action": "put", "repo": e.repo, "name": "demo", "files": planFiles()})
	e.runner.On("/bin/wavego run", core.Response{Stdout: "run sp-20261207-101500 started in the background (pid 7) and waits for run pa-20261207-090000 to finish\n"})
	out, isErr := e.call(ToolStart, map[string]any{"repo": e.repo, "plan": "demo", "after": "pa-20261207-090000",
		"branch": "feat/demo"})
	if isErr {
		t.Fatal(out)
	}
	if got := e.runner.Calls()[0].Line(); got != "/bin/wavego run store:demo --all --after pa-20261207-090000 --branch feat/demo --detach" {
		t.Fatalf("ran %q", got)
	}
	if !strings.Contains(out, `"status":"waiting"`) || !strings.Contains(out, `"plan":"demo"`) {
		t.Fatalf("answer: %s", out)
	}
}

// lockedBuf is a writer safe to read while the server runs.
type lockedBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *lockedBuf) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// TestServeRepairsPlanStore: the server repairs the plan store once when it starts and warns about what it put
// back and removed, never on the protocol stream.
func TestServeRepairsPlanStore(t *testing.T) {
	home := t.TempDir()
	ps := planstore.Open(home)
	files := map[string][]byte{}
	for n, b := range planFiles() {
		files[n] = []byte(b.(string))
	}
	if _, probs, err := ps.Put("example-app", "demo", files, nil); err != nil || len(probs) > 0 {
		t.Fatal(probs, err)
	}
	dir := filepath.Join(home, "projects", "example-app", "plans")
	if err := os.Rename(filepath.Join(dir, "demo"), filepath.Join(dir, "demo.prev")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".put-demo-1"), 0o755); err != nil {
		t.Fatal(err)
	}
	warn := &lockedBuf{}
	e := setupWith(t, 0, func(d *Deps) { d.Plans, d.Warn = ps, warn })
	if out, isErr := e.call(ToolProjects, map[string]any{"repo": e.repo}); isErr {
		t.Fatal(out)
	}
	if _, _, err := ps.Get("example-app", "demo"); err != nil {
		t.Fatalf("the plan was not put back: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".put-demo-1")); err == nil {
		t.Fatal("the half-written folder is still there")
	}
	got := warn.String()
	for _, want := range []string{"the stored plan example-app/demo was missing after an interrupted put; its version before (demo.prev) was put back",
		"the half-written plan folder example-app/.put-demo-1, left by an interrupted put, was removed"} {
		if !strings.Contains(got, want) {
			t.Errorf("warnings lack %q:\n%s", want, got)
		}
	}
	if strings.Count(got, "\n") != 2 {
		t.Errorf("repaired more than once, or said more:\n%s", got)
	}
}
