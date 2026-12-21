package pr

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/core/forgetest"
)

var testGlobs = []string{"*_test.go", "*.md", "docs/**", "go.sum"}

func filesFake() *forgetest.Fake {
	f := forgetest.New("me")
	f.FilesOf = map[int][]core.PRFile{42: {
		{Path: "a.go"}, {Path: "a_test.go"}, {Path: "README.md", Viewed: true}, {Path: "docs/x.txt"}, {Path: "go.sum"}, {Path: "b.go"},
	}}
	return f
}

// Only the matching files not viewed yet are marked; already viewed ones count without a mark.
func TestMarkViewedOnlyMatchingUnviewed(t *testing.T) {
	f := filesFake()
	marked, total, matched, err := MarkViewed(f, 42, testGlobs)
	if err != nil {
		t.Fatal(err)
	}
	if marked != 4 || total != 6 || !slices.Equal(matched, testGlobs) {
		t.Fatalf("marked %d total %d matched %v", marked, total, matched)
	}
	if got := f.Viewed[42]; !slices.Equal(got, []string{"a_test.go", "docs/x.txt", "go.sum"}) {
		t.Fatalf("marked paths %v", got)
	}
	// Again: everything matching is viewed, so no mutation.
	before := len(f.CallLog())
	if marked, _, _, err := MarkViewed(f, 42, testGlobs); err != nil || marked != 4 {
		t.Fatalf("again: %d %v", marked, err)
	}
	for _, l := range f.CallLog()[before:] {
		if strings.HasPrefix(l, "MarkViewed") {
			t.Fatalf("marked again with nothing to mark: %v", f.CallLog()[before:])
		}
	}
}

// A file changed since its mark (unviewed again after a push) is marked again.
func TestMarkViewedAgainAfterPush(t *testing.T) {
	f := filesFake()
	if _, _, _, err := MarkViewed(f, 42, testGlobs); err != nil {
		t.Fatal(err)
	}
	f.FilesOf[42][1].Viewed = false // a_test.go changed by a push
	f.Viewed = nil
	if _, _, _, err := MarkViewed(f, 42, testGlobs); err != nil {
		t.Fatal(err)
	}
	if got := f.Viewed[42]; !slices.Equal(got, []string{"a_test.go"}) {
		t.Fatalf("marked again %v", got)
	}
}

// An empty glob list makes no call at all; no matching file makes no mark.
func TestMarkViewedNoGlobsNoCall(t *testing.T) {
	f := filesFake()
	if m, n, g, err := MarkViewed(f, 42, nil); m != 0 || n != 0 || g != nil || err != nil {
		t.Fatalf("%d %d %v %v", m, n, g, err)
	}
	if len(f.CallLog()) != 0 {
		t.Fatalf("calls %v", f.CallLog())
	}
	if m, n, g, err := MarkViewed(f, 42, []string{"*.png"}); m != 0 || n != 6 || g != nil || err != nil {
		t.Fatalf("%d %d %v %v", m, n, g, err)
	}
	if len(f.Viewed[42]) != 0 {
		t.Fatalf("marked %v", f.Viewed)
	}
}

func TestMarkViewedErrors(t *testing.T) {
	f := filesFake()
	f.Errs["PRFiles"] = errors.New("list down")
	if _, _, _, err := MarkViewed(f, 42, testGlobs); err == nil {
		t.Fatal("no error from a failed list")
	}
	f = filesFake()
	f.Errs["MarkViewed"] = errors.New("mark down")
	marked, total, _, err := MarkViewed(f, 42, testGlobs)
	if err == nil || marked != 1 || total != 6 {
		t.Fatalf("%d %d %v", marked, total, err)
	}
}

func TestViewedLine(t *testing.T) {
	got := ViewedLine(23, 31, []string{"*_test.go", "*.md", "go.sum"})
	if got != "Marked 23 of 31 files as viewed (tests, docs, lock files): *_test.go, *.md, go.sum" {
		t.Fatalf("line %q", got)
	}
	if got := ViewedLine(1, 1, []string{"*.md"}); got != "Marked 1 of 1 file as viewed (tests, docs, lock files): *.md" {
		t.Fatalf("one file %q", got)
	}
	if got := ViewedLine(0, 31, nil); got != "" {
		t.Fatalf("none %q", got)
	}
	if got := withLine("body\n\n", "L"); got != "body\n\nL\n" {
		t.Fatalf("withLine %q", got)
	}
}

func staticGlobs(g []string) func() ([]string, error) {
	return func() ([]string, error) { return g, nil }
}

// Opening a new pull request marks its matching files and edits the body once to end with the line.
func TestOpenMarksAndWritesLine(t *testing.T) {
	r := &core.FakeRunner{}
	r.On("gh pr list", core.Response{Stdout: "[]\n"})
	r.On("gh pr create", core.Response{Stdout: prURL + "\n"})
	var body string
	r.OnFunc("gh pr edit "+prURL+" --body-file", func(c core.Call) core.Response {
		b, _ := os.ReadFile(argAfter(c, "--body-file"))
		body = string(b)
		return core.Response{}
	})
	f := filesFake()
	p := NewViewing("/repo", r, f, staticGlobs(testGlobs))
	res, err := p.Open(core.PRRequest{Head: "feat/x", Base: "main", Title: "T", Body: "the body\n"})
	if err != nil || res.URL != prURL || res.Copilot != CopilotRequested {
		t.Fatalf("%+v %v", res, err)
	}
	if body != "the body\n\nMarked 4 of 6 files as viewed (tests, docs, lock files): *_test.go, *.md, docs/**, go.sum\n" {
		t.Fatalf("body %q", body)
	}
	if !slices.Equal(f.Viewed[42], []string{"a_test.go", "docs/x.txt", "go.sum"}) {
		t.Fatalf("marked %v", f.Viewed)
	}
	if w := p.(Warner).Warnings(); len(w) != 0 {
		t.Fatalf("warnings %v", w)
	}
	noForbidden(t, r.Lines())
}

// Updating an open pull request marks first and writes the body with the line in its one edit.
func TestOpenUpdateWritesLine(t *testing.T) {
	r := &core.FakeRunner{}
	r.On("gh pr list", core.Response{Stdout: `[{"url":"` + prURL + `"}]`})
	var body string
	r.OnFunc("gh pr edit", func(c core.Call) core.Response {
		b, _ := os.ReadFile(argAfter(c, "--body-file"))
		body = string(b)
		return core.Response{}
	})
	p := NewViewing("/repo", r, filesFake(), staticGlobs(testGlobs))
	if _, err := p.Open(core.PRRequest{Head: "feat/x", Base: "main", Title: "T", Body: "b"}); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(body, "\n\nMarked 4 of 6 files as viewed (tests, docs, lock files): *_test.go, *.md, docs/**, go.sum\n") {
		t.Fatalf("body %q", body)
	}
	if n := count(r.Lines(), "gh pr edit"); n != 1 {
		t.Fatalf("edits %d: %v", n, r.Lines())
	}
}

// A failed mark never fails the open: it is a warning, and the body keeps no line.
func TestOpenMarkFailureIsWarning(t *testing.T) {
	r := &core.FakeRunner{}
	r.On("gh pr list", core.Response{Stdout: "[]\n"})
	r.On("gh pr create", core.Response{Stdout: prURL + "\n"})
	f := filesFake()
	f.Errs["PRFiles"] = errors.New("HTTP 502")
	p := NewViewing("/repo", r, f, staticGlobs(testGlobs))
	res, err := p.Open(core.PRRequest{Head: "feat/x", Base: "main", Title: "T", Body: "b"})
	if err != nil || res.URL != prURL {
		t.Fatalf("%+v %v", res, err)
	}
	w := p.(Warner).Warnings()
	if len(w) != 1 || !strings.Contains(w[0], "HTTP 502") || !strings.Contains(w[0], prURL) {
		t.Fatalf("warnings %v", w)
	}
	if len(p.(Warner).Warnings()) != 0 {
		t.Fatal("warnings not forgotten")
	}
	if n := count(r.Lines(), "gh pr edit "+prURL+" --body-file"); n != 0 {
		t.Fatalf("body edited without a line: %v", r.Lines())
	}
}

// An empty pr.auto_viewed makes no forge call and leaves the body alone; NewWith marks nothing.
func TestOpenNoGlobsNoCall(t *testing.T) {
	r := &core.FakeRunner{}
	r.On("gh pr list", core.Response{Stdout: "[]\n"})
	r.On("gh pr create", core.Response{Stdout: prURL + "\n"})
	f := filesFake()
	if _, err := NewViewing("/repo", r, f, staticGlobs([]string{})).Open(core.PRRequest{Head: "h", Base: "main", Title: "T", Body: "b"}); err != nil {
		t.Fatal(err)
	}
	if len(f.CallLog()) != 0 || count(r.Lines(), "gh pr edit "+prURL+" --body-file") != 0 {
		t.Fatalf("calls %v %v", f.CallLog(), r.Lines())
	}
}
