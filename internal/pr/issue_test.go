package pr

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

var update = flag.Bool("update", false, "rewrite the golden files")

func TestForIssueTitleAndBody(t *testing.T) {
	req := core.PRRequest{Head: "feat/iss1", Base: "main", Title: "Fix the export", Body: "## Fix the export\n\nRun `r1`.\n"}
	got := ForIssue(req, 12, "Make the export keep the column order.")
	if got.Title != "Fix the export (#12)" {
		t.Errorf("title %q", got.Title)
	}
	lines := strings.Split(got.Body, "\n")
	if len(lines) < 4 || lines[0] != "Closes #12" || lines[1] != "" || lines[2] != "Make the export keep the column order." {
		t.Errorf("body starts %q", lines)
	}
	if !strings.HasSuffix(got.Body, req.Body) || got.Head != req.Head || got.Base != req.Base {
		t.Errorf("rest changed: %+v", got)
	}
	if again := ForIssue(got, 12, ""); again.Title != got.Title {
		t.Errorf("suffix added twice: %q", again.Title)
	}
	if b := ForIssue(req, 7, "").Body; !strings.HasPrefix(b, "Closes #7\n\n## Fix the export") {
		t.Errorf("body without summary %q", b)
	}
	if ti := ForIssue(core.PRRequest{}, 3, "").Title; ti != "(#3)" {
		t.Errorf("empty title %q", ti)
	}
}

// TestForIssueGolden: the request of a plan without the header is unchanged, byte for byte; with the header
// it is the golden text.
func TestForIssueGolden(t *testing.T) {
	req := core.PRRequest{Head: "pr/iss1/batch-2", Base: "pr/iss1/batch-1", Title: "Fix the export (batch 2)",
		Body: "## Fix the export\n\nRun `r1` of `plans/x`.\n\n| Batch | Package |\n|---|---|\n| 1 | 1.1 |\n"}
	for _, n := range []int{0, -1} {
		if got := ForIssue(req, n, "ignored"); got != req {
			t.Errorf("issue %d changed the request: %+v", n, got)
		}
	}
	got := ForIssue(req, 12, "Make the export keep the column order.")
	text := "title: " + got.Title + "\n\n" + got.Body
	path := filepath.Join("testdata", "issue.golden")
	if *update {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if text != string(want) {
		t.Errorf("got\n%s\nwant\n%s", text, want)
	}
}

// TestForIssueOpen: the publisher sends the issue's title and body and requests Copilot as for any request.
func TestForIssueOpen(t *testing.T) {
	f := &core.FakeRunner{}
	f.On("gh pr list", core.Response{Stdout: "[]\n"})
	var body, title string
	f.OnFunc("gh pr create", func(c core.Call) core.Response {
		b, _ := os.ReadFile(argAfter(c, "--body-file"))
		body, title = string(b), argAfter(c, "--title")
		return core.Response{Stdout: prURL + "\n"}
	})
	res, err := NewWith("/repo", f).Open(ForIssue(core.PRRequest{Head: "h", Base: "main", Title: "T", Body: "b"}, 5, "S."))
	if err != nil {
		t.Fatal(err)
	}
	if title != "T (#5)" || body != "Closes #5\n\nS.\n\nb" || res.Copilot != CopilotRequested {
		t.Errorf("title %q body %q copilot %q", title, body, res.Copilot)
	}
}
