package sched

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// finalizedOf returns the data of each package's last pkg.finalized.
func finalizedOf(t *testing.T, w *world) map[core.PackageID]core.PkgFinalizedData {
	t.Helper()
	out := map[core.PackageID]core.PkgFinalizedData{}
	for _, e := range w.events() {
		var d core.PkgFinalizedData
		if e.Type == core.EvPkgFinalized && e.Decode(&d) == nil {
			out[e.Pkg] = d
		}
	}
	return out
}

// TestFinalizedCarriesInlinedUse: a package's pkg.finalized says which of its inlined reads the tool calls of
// its stream file (two sessions appended to it) or its report named and which it never used; a package that
// inlined nothing carries neither list.
func TestFinalizedCarriesInlinedUse(t *testing.T) {
	w := newWorld(t, "1.1 1.2")
	impl := filepath.Join(w.root, planDir, "IMPLEMENTATION_PLAN.md")
	b, err := os.ReadFile(impl)
	if err != nil {
		t.Fatal(err)
	}
	reads := "- **Reads:** `internal/x/read.go`; `internal/x/edit.go`; `internal/x/grep.go`; `internal/x/bash.go`; " +
		"`internal/x/report.go`; `internal/x/never.go`.\n\nDo it."
	writeFile(t, impl, strings.Replace(string(b), "Do it.", reads, 1))
	for _, f := range []string{"read", "edit", "grep", "bash", "report", "never"} {
		writeFile(t, filepath.Join(w.root, "internal", "x", f+".go"), "package x\n")
	}
	wt := w.repo.WorktreePath(prefix, "1.1")
	stream := strings.Join([]string{
		`{"type":"system","subtype":"init","session_id":"s1"}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Read","input":{"file_path":"` + wt + `/internal/x/read.go"}}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t2","name":"Edit","input":{"file_path":"internal/x/edit.go"}}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t3","name":"Read","input":{"file_path":"` + wt + `/internal/y/never.go"}}]}}`,
		`{"type":"result","session_id":"s1"}`,
		`{"type":"system","subtype":"init","session_id":"s1"}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t4","name":"Grep","input":{"pattern":"x","path":"internal/x/grep.go"}},` +
			`{"type":"tool_use","id":"t5","name":"Bash","input":{"command":"gofmt -l internal/x/bash.go"}}]}}`,
	}, "\n") + "\n"
	w.launc.scripts["1.1"] = func(spec core.SessionSpec) core.SessionResult {
		writeFile(t, filepath.Join(envOf(spec, "WAVEGO_PKG_DIR"), "stream.jsonl"), stream)
		writeReport(spec, "STATUS: done\nBUILT: changed internal/x/report.go.")
		return core.SessionResult{}
	}
	if err := w.wait(w.start(w.opts())); err != nil {
		t.Fatalf("run: %v\n%s", err, w.out.String())
	}
	f := finalizedOf(t, w)
	d := f["1.1"]
	if d.Verdict != core.VerdictDone {
		t.Fatalf("1.1 finalized %+v\n%s", d, w.out.String())
	}
	if want := []string{"internal/x/read.go", "internal/x/edit.go", "internal/x/grep.go", "internal/x/bash.go",
		"internal/x/report.go"}; !slices.Equal(d.InlinedUsed, want) {
		t.Errorf("1.1 used %q, want %q", d.InlinedUsed, want)
	}
	if want := []string{"internal/x/never.go"}; !slices.Equal(d.InlinedUnused, want) {
		t.Errorf("1.1 unused %q, want %q", d.InlinedUnused, want)
	}
	// 1.2's section has no Reads line and its fake session wrote no stream: nothing is counted.
	if d := f["1.2"]; d.Verdict != core.VerdictDone || d.InlinedUsed != nil || d.InlinedUnused != nil {
		t.Errorf("1.2 finalized %+v, want done and no lists", d)
	}
}

// TestInlinedUseWithoutSession: a package whose brief inlined reads but that never started a session (the
// queue refused it) counts nothing.
func TestInlinedUseWithoutSession(t *testing.T) {
	w := newWorld(t, "1.1")
	impl := filepath.Join(w.root, planDir, "IMPLEMENTATION_PLAN.md")
	b, err := os.ReadFile(impl)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, impl, strings.Replace(string(b), "Do it.", "- **Reads:** `internal/x/a.go`.\n\nDo it.", 1))
	writeFile(t, filepath.Join(w.root, "internal", "x", "a.go"), "package x\n")
	w.queue.never = true
	_ = w.wait(w.start(w.opts()))
	d, ok := finalizedOf(t, w)["1.1"]
	if !ok || d.Verdict != core.VerdictFailed || d.InlinedUsed != nil || d.InlinedUnused != nil {
		t.Fatalf("1.1 finalized %+v (%v), want failed with no lists", d, ok)
	}
}
