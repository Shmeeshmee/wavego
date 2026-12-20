package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/sched"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// TestResumeNoteFlag (v2.12 SPEC Q5): --note reaches the resume with its text, - reads it from stdin, and an
// empty note is refused.
func TestResumeNoteFlag(t *testing.T) {
	var got resumeRequest
	old := startResume
	startResume = func(cmd *cobra.Command, r resumeRequest) error { got = r; return nil }
	t.Cleanup(func() { startResume = old })
	if _, errOut, code := run(t, "resume", "x", "--note", "use the second option", "--detach"); code != 0 ||
		got.Note != "use the second option" || !got.Detach || got.Target != "x" {
		t.Fatalf("exit %d %+v: %s", code, got, errOut)
	}
	if _, errOut, code := run(t, "resume", "x", "--note", "  "); code != core.ExitUsage || !strings.Contains(errOut, "--note is empty") {
		t.Fatalf("empty note: exit %d: %s", code, errOut)
	}
	got = resumeRequest{}
	if _, _, code := run(t, "resume", "x"); code != 0 || got.Note != "" {
		t.Fatalf("without --note: %d %+v", code, got)
	}

	cmd := newResumeCmd()
	cmd.SetArgs([]string{"x", "--note", "-"})
	cmd.SetIn(strings.NewReader("from stdin\nsecond line\n"))
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	if err := cmd.Execute(); err != nil || got.Note != "from stdin\nsecond line\n" {
		t.Fatalf("stdin: %v %q", err, got.Note)
	}
}

// TestResumeNoteWritten: the note is written to notes/resume-<n>.md of the run folder and marked for the
// resume; a resume without a note unmarks it; a dry run writes nothing.
func TestResumeNoteWritten(t *testing.T) {
	home := t.TempDir()
	st, err := store.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, err := st.CreateRun(core.RunMeta{Project: "p", Repo: t.TempDir(), PlanDir: "docs/x", Prefix: "px", Feature: "feat/px"})
	if err != nil {
		t.Fatal(err)
	}
	d := sched.Deps{Store: st}
	pending := filepath.Join(r.Dir(), "notes", "pending")
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)

	dry := resumeRequest{Note: "a note", Options: sched.Options{DryRun: true}}
	if err := resumeNote(cmd, d, r.ID(), dry); err != nil || !strings.Contains(out.String(), "would be given") {
		t.Fatalf("dry run: %v %q", err, out.String())
	}
	if _, err := os.Stat(filepath.Join(r.Dir(), "notes")); !os.IsNotExist(err) {
		t.Fatal("a dry run wrote the note")
	}
	if err := resumeNote(cmd, d, r.ID(), resumeRequest{Note: " keep the old column \n"}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(r.Dir(), "notes", "resume-1.md"))
	if err != nil || string(b) != "keep the old column\n" {
		t.Fatalf("note file %q %v", b, err)
	}
	if p, err := os.ReadFile(pending); err != nil || strings.TrimSpace(string(p)) != "resume-1.md" {
		t.Fatalf("pending %q %v", p, err)
	}
	if !strings.Contains(out.String(), filepath.Join(r.Dir(), "notes", "resume-1.md")) {
		t.Errorf("output %q", out.String())
	}
	if err := resumeNote(cmd, d, r.ID(), resumeRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pending); !os.IsNotExist(err) {
		t.Error("a resume without a note left the earlier note marked")
	}
	if _, err := os.Stat(filepath.Join(r.Dir(), "notes", "resume-1.md")); err != nil {
		t.Error("the note file of the owner was removed")
	}
}
