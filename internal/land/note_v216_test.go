package land

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/landrule"
)

// runOptions reads the options a land run recorded in its run.json.
func runOptions(t *testing.T, w *world, id string) map[string]string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(mustRun(t, w, id).Dir(), "run.json"))
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Options map[string]string `json:"options"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	return f.Options
}

// noteWorld is a pull request whose CI fails after the first fix, so the land runs two fix sessions.
func noteWorld(t *testing.T) *world {
	w := newWorld(t)
	w.pr(7, "feat/demo", "main")
	w.forge.Lock()
	w.forge.ChecksOf[7] = []core.Check{{Name: "test", State: "fail", RunID: "r1"}}
	w.forge.Logs["r1"] = "FAIL TestX"
	w.forge.Unlock()
	w.decide(7, landrule.Decision{Action: landrule.FixMerge, Answer: landrule.AnswerApproved,
		Fix: []core.Comment{comment("c1", "t1", me)}})
	w.script(7, func(int, core.SessionSpec) act { return act{commit: true, report: "REPLY c1 fixed: done\n"} })
	return w
}

// TestNoteReachesEveryFixSession (v2.16 SPEC N1): every fix session of the land gets the note, trimmed; the
// run records it in its options and says it as it starts.
func TestNoteReachesEveryFixSession(t *testing.T) {
	w := noteWorld(t)
	id, err := w.land(Options{PRs: []int{7}, Note: "  keep the old function name\n"})
	if err != nil {
		t.Fatal(err)
	}
	if len(w.briefs) != 2 {
		t.Fatalf("briefs %d", len(w.briefs))
	}
	for i, b := range w.briefs {
		if b.Note != "keep the old function name" {
			t.Errorf("brief %d has the note %q", i+1, b.Note)
		}
	}
	if got := runOptions(t, w, id)["note"]; got != "keep the old function name" {
		t.Errorf("the run's options have the note %q", got)
	}
	if out := w.out.String(); !strings.Contains(out, "note from the owner, given to every fix session: keep the old function name") {
		t.Errorf("the output does not say the note:\n%s", out)
	}
}

// TestNoNoteChangesNothing: without a note, or with an empty one, no brief has a note and the run's options
// have no "note".
func TestNoNoteChangesNothing(t *testing.T) {
	for _, note := range []string{"", " \n\t "} {
		w := noteWorld(t)
		id, err := w.land(Options{PRs: []int{7}, Note: note})
		if err != nil {
			t.Fatal(err)
		}
		for i, b := range w.briefs {
			if b.Note != "" {
				t.Errorf("note %q: brief %d has the note %q", note, i+1, b.Note)
			}
		}
		if v, ok := runOptions(t, w, id)["note"]; ok {
			t.Errorf("note %q: the run's options have the note %q", note, v)
		}
		if strings.Contains(w.out.String(), "note from the owner") {
			t.Errorf("note %q: the output speaks of a note:\n%s", note, w.out.String())
		}
	}
}

// TestNoteTooLongIsRefused: a note of more than 2000 characters is refused with its length, before any run.
func TestNoteTooLongIsRefused(t *testing.T) {
	w := noteWorld(t)
	id, err := w.land(Options{PRs: []int{7}, Note: strings.Repeat("é", 2001)})
	var ue *core.UsageError
	if err == nil || !errors.As(err, &ue) || !strings.Contains(err.Error(), "2001") || !strings.Contains(err.Error(), "2000") {
		t.Fatalf("err %v", err)
	}
	if id != "" || w.launch.starts(7) != 0 {
		t.Fatalf("run %q sessions %d", id, w.launch.starts(7))
	}
}
