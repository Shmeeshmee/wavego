package questions

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/report"
)

// TestOnlyWhatAsksIsListed: items that ask nothing are left out after numbering, so the ids of the others, and
// the answers given to them before, stay.
func TestOnlyWhatAsksIsListed(t *testing.T) {
	w := newWorld(t)
	defaults = report.Defaults
	r := w.newRun("/r/a", "a", "1.1", "1.2")
	w.report(r, "1.1", "none. I applied no default", "Should lands count in the basis? Right now they don't.",
		"Next run: package 2.1.", "I kept Node 20. Next run: package 2.1.", "The table has no index.")
	w.report(r, "1.2", "None.")
	e, id := w.env(), func(n int) string { return DefaultID(r.ID(), "1.1", n) }

	// As the version before wrote it, when it listed every item.
	if err := appendRecord(runAnswers(r), Record{Time: w.clk.Now(), ID: id(5), Kind: string(core.QuestionDefault), Run: r.ID(),
		Pkg: "1.1", By: core.AnsweredByPage, Verdict: core.ConfirmVerdict, Question: "The table has no index."}); err != nil {
		t.Fatal(err)
	}
	qs := list(t, e, false)
	if want := []string{id(2), id(4)}; !slices.Equal(ids(qs), want) {
		t.Fatalf("ids %q, want %q", ids(qs), want)
	}
	if qs[1].Text != "I kept Node 20." {
		t.Errorf("text %q", qs[1].Text)
	}
	if res, err := answer(e, id(4), core.ConfirmVerdict, ""); err != nil || !strings.Contains(res.Did, "Node 20") {
		t.Errorf("confirm: %+v %v", res, err)
	}
	if got := ids(list(t, e, false)); !slices.Equal(got, []string{id(2)}) {
		t.Errorf("left %q", got)
	}
	if _, err := answer(e, id(5), core.ConfirmVerdict, ""); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Errorf("answered before: %v", err)
	}
}

// TestStoppedShowsTheWholeDiagnosis: cause and next step come from triage.md with their line breaks; from the
// event when the file is gone.
func TestStoppedShowsTheWholeDiagnosis(t *testing.T) {
	w := newWorld(t)
	seed(w)
	b := w.runs["b"]
	find := func() core.Question {
		t.Helper()
		for _, q := range list(t, w.env(), false) {
			if q.ID == StoppedID(b.ID()) {
				return q
			}
		}
		t.Fatal("the stopped run is not listed")
		return core.Question{}
	}
	next := "Fix this first.\n\n1. Rename `total` in api.go\n2. Run:\n\n   make check\n\nThen resume."
	path := filepath.Join(b.Dir(), core.TriageFile)
	write := func(md string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(md), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("## Cause\nThe plan names a field that is gone.\n\n## Kind\nplan error\n\n## Next step\n" + next + "\n\n## Confidence\nhigh\n")
	if q := find(); q.Cause != "The plan names a field that is gone." || q.NextStep != next {
		t.Errorf("cause %q\nnext %q", q.Cause, q.NextStep)
	}
	write("## Cause\nThe plan names a field that is gone.\n")
	if q := find(); q.Cause != "The plan names a field that is gone." || q.NextStep != "fix the test" {
		t.Errorf("half a file: %q, %q", q.Cause, q.NextStep)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if q := find(); q.Cause != "code error" || q.NextStep != "fix the test" {
		t.Errorf("no file: %q, %q", q.Cause, q.NextStep)
	}
}
