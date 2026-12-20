package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/report"
)

// TestAskThenResume: a package commits, asks and ends with a STATUS: question report; resumed in the same
// session, it records the prompt it got (the answer) and reports done (v2.12 SPEC Q2, Q3).
func TestAskThenResume(t *testing.T) {
	f := newFixture(t)
	wt := f.worktree("2.1")
	reportFile := filepath.Join(f.root, "store", "2.1", "report.md")
	env := []string{"WAVEGO_PKG=2.1", "WAVEGO_REPORT=" + reportFile}
	f.script("2.1.json", `[{"write": "a.txt", "text": "a\n"}, {"commit": "t(2.1): first part"},
		{"ask": ["Dollars or tokens?", "Keep the old flag?"], "default": "dollars, and keep it"},
		{"write": "never.txt", "text": "x\n"}]`)
	r := f.run(wt, env, streamArgs("--session-id", sid)...)
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	head := gitT(t, wt, f.env, "rev-parse", "--short", "HEAD")
	want := "PACKAGE: 2.1\nSTATUS: question\nCOMMIT: " + head + "\nQUESTION:\n1. Dollars or tokens?\n2. Keep the old flag?\n" +
		"DEFAULT: dollars, and keep it\nQUESTIONS FOR A PERSON: none\n"
	if b, err := os.ReadFile(reportFile); err != nil || string(b) != want {
		t.Errorf("report %v:\n%s\nwant:\n%s", err, b, want)
	}
	if qs, def, ok := report.ParseQuestion(want); !ok || !slices.Equal(qs, []string{"Dollars or tokens?", "Keep the old flag?"}) ||
		def != "dollars, and keep it" {
		t.Errorf("wavego reads the question as %q %q %v", qs, def, ok)
	}
	if res := r.last(); kind(res) != "result" || res["result"] != want || res["is_error"] != false {
		t.Errorf("final line %v", res)
	}
	if _, err := os.Stat(filepath.Join(wt, "never.txt")); err == nil {
		t.Error("a step after ask ran")
	}
	if st := gitT(t, wt, f.env, "status", "--porcelain"); st != "" {
		t.Errorf("worktree not clean: %s", st)
	}

	answer := "The owner answered your question:\n\n1. dollars\n2. drop it\n\nContinue the package from where you stopped."
	r = f.run(wt, env, "-p", "--output-format", "stream-json", "--verbose", "--resume", sid, answer)
	if r.code != 0 {
		t.Fatalf("resume exit %d: %s", r.code, r.stderr)
	}
	if b, err := os.ReadFile(filepath.Join(f.fakeDir, "2.1.resumed.md")); err != nil || string(b) != answer {
		t.Errorf("recorded prompt %v %q", err, b)
	}
	if b, err := os.ReadFile(reportFile); err != nil || string(b) != "PACKAGE: 2.1\nSTATUS: done\n" {
		t.Errorf("report after resume %v %q", err, b)
	}
	for _, l := range r.lines {
		if l["session_id"] != sid {
			t.Errorf("session id %v, want the resumed one", l["session_id"])
		}
	}
}

// TestAskWithoutDefaultAndRecordPrompt: ask with no default writes no DEFAULT: line; record_prompt in a
// script writes the prompt where it says, and a resume script that asks again ends with a question again.
func TestAskWithoutDefaultAndRecordPrompt(t *testing.T) {
	f := newFixture(t)
	wt := f.worktree("3.1")
	report := filepath.Join(f.root, "store", "3.1", "report.md")
	env := []string{"WAVEGO_PKG=3.1", "WAVEGO_REPORT=" + report}
	f.script("3.1.resume.json", `[{"record_prompt": "seen/3.1.txt"}, {"ask": ["Which name?"]}]`)
	r := f.run(wt, env, "-p", "--resume", sid, "the answer")
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	b, err := os.ReadFile(report)
	if err != nil || !strings.Contains(string(b), "STATUS: question\n") || !strings.Contains(string(b), "QUESTION:\n1. Which name?\n") ||
		strings.Contains(string(b), "DEFAULT:") {
		t.Errorf("report %v %q", err, b)
	}
	if b, err := os.ReadFile(filepath.Join(f.fakeDir, "seen", "3.1.txt")); err != nil || string(b) != "the answer" {
		t.Errorf("recorded prompt %v %q", err, b)
	}
	f.script("3.1.json", `[{"ask": "not a list"}]`)
	if r := f.run(wt, env, "-p", "go"); r.code != 2 || !strings.Contains(r.stderr, "ask step") {
		t.Errorf("a bad ask step: exit %d %s", r.code, r.stderr)
	}
}
