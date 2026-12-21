package land

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/landrule"
)

// viewedOrder returns the forge's PRFiles, MarkViewed and Merge calls in order, by method name.
func viewedOrder(w *world) []string {
	var out []string
	for _, c := range w.calls("PRFiles", "MarkViewed", "Merge") {
		out = append(out, c[:strings.IndexByte(c, '(')])
	}
	return out
}

// Before a merge the land marks the matching files not viewed yet, and only those (v2.22 SPEC V1).
func TestLandMarksViewedBeforeMerge(t *testing.T) {
	w := newWorld(t)
	w.cfg.PR.AutoViewed = []string{"*_test.go", "*.md"}
	w.pr(3, "feat/demo", "main")
	w.forge.FilesOf = map[int][]core.PRFile{3: {{Path: "a.go"}, {Path: "a_test.go"}, {Path: "README.md", Viewed: true}}}
	w.decide(3, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	id, err := w.land(Options{PRs: []int{3}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 3); f.Verdict != core.VerdictMerged {
		t.Fatalf("%+v", f)
	}
	if got := w.forge.Viewed[3]; !slices.Equal(got, []string{"a_test.go"}) {
		t.Fatalf("marked %v", got)
	}
	if got := viewedOrder(w); !slices.Equal(got, []string{"PRFiles", "MarkViewed", "Merge"}) {
		t.Fatalf("order %v", got)
	}
}

// pushForge makes a_test.go read unviewed again once the land pushed: the push changed it.
type pushForge struct {
	core.Forge
	w       *world
	flipped bool
}

func (f *pushForge) PRFiles(number int) ([]core.PRFile, error) {
	if !f.flipped && len(f.w.pushed()) > 0 {
		f.flipped = true
		f.w.forge.Lock()
		for i := range f.w.forge.FilesOf[number] {
			if f.w.forge.FilesOf[number][i].Path == "a_test.go" {
				f.w.forge.FilesOf[number][i].Viewed = false
			}
		}
		f.w.forge.Unlock()
	}
	return f.Forge.PRFiles(number)
}

// After a fix push a file the push changed is marked again; the mark before the merge then finds nothing.
func TestLandMarksAgainAfterPush(t *testing.T) {
	w := newWorld(t)
	w.cfg.PR.AutoViewed = []string{"*_test.go"}
	w.forgeWrap = func(f core.Forge) core.Forge { return &pushForge{Forge: f, w: w} }
	w.pr(4, "feat/demo", "main")
	w.forge.FilesOf = map[int][]core.PRFile{4: {{Path: "a.go"}, {Path: "a_test.go", Viewed: true}}}
	w.decide(4, landrule.Decision{Action: landrule.FixMerge, Answer: landrule.AnswerApproved, Fix: []core.Comment{comment("c1", "t1", me)}})
	w.script(4, func(int, core.SessionSpec) act {
		return act{commit: true, report: "REPLY c1 fixed: ok\nSTATUS: done\n"}
	})
	id, err := w.land(Options{PRs: []int{4}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 4); f.Verdict != core.VerdictMerged || len(w.pushed()) != 1 {
		t.Fatalf("%+v pushes %v", f, w.pushed())
	}
	if got := w.forge.Viewed[4]; !slices.Equal(got, []string{"a_test.go"}) {
		t.Fatalf("marked %v", got)
	}
	if got := viewedOrder(w); !slices.Equal(got, []string{"PRFiles", "MarkViewed", "PRFiles", "Merge"}) {
		t.Fatalf("order %v", got)
	}
}

// A failed mark is a warning in the land's report, never a failure: the pull request still merges.
func TestLandMarkFailureIsWarning(t *testing.T) {
	w := newWorld(t)
	w.cfg.PR.AutoViewed = []string{"*_test.go"}
	w.pr(5, "feat/demo", "main")
	w.forge.FilesOf = map[int][]core.PRFile{5: {{Path: "a_test.go"}}}
	w.forge.Errs["MarkViewed"] = errors.New("HTTP 403")
	w.decide(5, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	id, err := w.land(Options{PRs: []int{5}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 5); f.Verdict != core.VerdictMerged {
		t.Fatalf("%+v", f)
	}
	var warned bool
	for _, e := range w.events(id) {
		if e.Type == core.EvWarning && strings.Contains(string(e.Data), "HTTP 403") && strings.Contains(string(e.Data), "viewed") {
			warned = true
		}
	}
	if !warned {
		t.Fatalf("no warning: %v", w.types(id, 5))
	}
}

// An empty pr.auto_viewed makes no call.
func TestLandNoGlobsNoCall(t *testing.T) {
	w := newWorld(t)
	w.cfg.PR.AutoViewed = []string{}
	w.pr(6, "feat/demo", "main")
	w.forge.FilesOf = map[int][]core.PRFile{6: {{Path: "a_test.go"}}}
	w.decide(6, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	if _, err := w.land(Options{PRs: []int{6}}); err != nil {
		t.Fatal(err)
	}
	if got := w.calls("PRFiles", "MarkViewed"); len(got) != 0 {
		t.Fatalf("calls %v", got)
	}
}
