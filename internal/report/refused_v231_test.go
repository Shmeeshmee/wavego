package report_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/report"
)

// TestOwnerAnswersLeaveOutRefused: a refused try is not an answer of the owner, nor is the earlier line of the
// same id and time it takes back; the same question answered again later is listed once.
func TestOwnerAnswersLeaveOutRefused(t *testing.T) {
	const run = "demo-20261205-090000"
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "answers.jsonl"), strings.Join([]string{
		`{"time":"2026-12-05T09:01:00Z","id":"p:` + run + `:1.1","by":"page","verdict":"answer","text":"other package"}`,
		`{"time":"2026-12-05T09:02:00Z","id":"p:` + run + `:1.2","by":"page","verdict":"answer","text":"first try"}`,
		`{"time":"2026-12-05T09:02:00Z","id":"p:` + run + `:1.2","by":"page","verdict":"answer","text":"first try","refused":"not trusted"}`,
		`{"time":"2026-12-05T09:03:00Z","id":"s:` + run + `","by":"cli","verdict":"answer","text":"go on","refused":"not trusted"}`,
		`{"time":"2026-12-05T09:04:00Z","id":"p:` + run + `:1.2","by":"page","verdict":"answer","text":"second try"}`,
	}, "\n")+"\n")
	got := report.FromEvents(run, dir, nil).OwnerAnswers()
	if len(got) != 2 || !strings.HasSuffix(got[0], ": other package") || !strings.HasSuffix(got[1], ": second try") {
		t.Errorf("owner's answers = %q, want the other package's and the second try", got)
	}
}
