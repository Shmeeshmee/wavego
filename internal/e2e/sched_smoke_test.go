package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSmokeRunTwoBatches runs the harness plan, two batches, with `wavego run --all` against fakeclaude.
func TestSmokeRunTwoBatches(t *testing.T) {
	t.Parallel()
	h := New(t)
	out, code := h.Run("run", Plan, "--all")
	if code != 0 {
		t.Fatalf("wavego run: exit %d\nstdout:\n%s\nstderr:\n%s", code, out, h.Stderr)
	}
	var scripts []string
	for _, c := range h.Calls() {
		scripts = append(scripts, c.Script)
	}
	got := strings.Join(scripts, " ")
	if got != "1.1 1.2 integrate-1 2.1 integrate-2" && got != "1.2 1.1 integrate-1 2.1 integrate-2" {
		t.Errorf("sessions %q", got)
	}
	if n := h.Git("rev-list", "--count", "--merges", Base+".."+Feature); n != "3" {
		t.Errorf("%s merges on %s, want 3", n, Feature)
	}
	for _, pkg := range []string{"1.1", "1.2", "2.1"} {
		if _, err := os.Stat(filepath.Join(h.Repo, "fake", pkg+".txt")); err != nil {
			t.Errorf("%s not integrated: %v", pkg, err)
		}
		if _, err := os.Stat(filepath.Join(h.Root, "repo-"+Prefix+"-"+pkg)); !os.IsNotExist(err) {
			t.Errorf("worktree of %s not removed: %v", pkg, err)
		}
	}
	if st := h.Git("status", "--porcelain"); st != "" {
		t.Errorf("main checkout not clean:\n%s", st)
	}
	events, _ := filepath.Glob(filepath.Join(h.Home, "projects", "*", "runs", "*", "events.jsonl"))
	if len(events) != 1 {
		t.Fatalf("%d runs in the store, want 1", len(events))
	}
	b, err := os.ReadFile(events[0])
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	var last struct {
		Type string          `json:"type"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &last); err != nil {
		t.Fatal(err)
	}
	if last.Type != "run.finished" || !strings.Contains(string(last.Data), `"finished"`) {
		t.Errorf("last event %s %s", last.Type, last.Data)
	}
	for _, typ := range []string{"pkg.finalized", "integration.finished", "session.exited", "mem.peak", "run.plan_reloaded"} {
		if !strings.Contains(string(b), `"type":"`+typ+`"`) {
			t.Errorf("no %s event", typ)
		}
	}
	for _, pkg := range []string{"1.1", "1.2", "2.1"} {
		dir := filepath.Join(filepath.Dir(events[0]), "packages", pkg)
		if _, err := os.Stat(filepath.Join(dir, "report.md")); err != nil {
			t.Errorf("%s: %v", pkg, err)
		}
		// purge.transcripts = "finish" (the default) removes the transcripts once the run is done.
		for _, f := range []string{"brief.md", "prompt.txt", "stream.jsonl"} {
			if _, err := os.Stat(filepath.Join(dir, f)); !os.IsNotExist(err) {
				t.Errorf("%s/%s not purged: %v", pkg, f, err)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(events[0]), "batches", "2", "pre-head")); err != nil {
		t.Errorf("pre-head: %v", err)
	}
}
