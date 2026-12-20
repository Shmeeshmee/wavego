package pr

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

const prURL = "https://github.com/o/r/pull/42"

func argAfter(c core.Call, flag string) string {
	for i, a := range c.Args {
		if a == flag && i+1 < len(c.Args) {
			return c.Args[i+1]
		}
	}
	return ""
}

func count(lines []string, prefix string) int {
	n := 0
	for _, l := range lines {
		if strings.HasPrefix(l, prefix) {
			n++
		}
	}
	return n
}

func noForbidden(t *testing.T, lines []string) {
	t.Helper()
	for _, l := range lines {
		for _, w := range []string{"merge", "--force", "--admin"} {
			if strings.Contains(l, w) {
				t.Errorf("command %q contains %q", l, w)
			}
		}
	}
}

func TestOpenCreatesAndRequestsCopilot(t *testing.T) {
	f := &core.FakeRunner{}
	f.On("gh pr list", core.Response{Stdout: "[]\n"})
	var body string
	f.OnFunc("gh pr create", func(c core.Call) core.Response {
		b, err := os.ReadFile(argAfter(c, "--body-file"))
		if err != nil {
			t.Errorf("body file: %v", err)
		}
		body = string(b)
		return core.Response{Stdout: "Creating pull request\n" + prURL + "\n"}
	})
	res, err := NewWith("/repo", f).Open(core.PRRequest{Head: "feat/x", Base: "main", Title: "T x", Body: "the body"})
	if err != nil {
		t.Fatal(err)
	}
	if res.URL != prURL || res.Updated || res.Copilot != CopilotRequested {
		t.Fatalf("result %+v", res)
	}
	if body != "the body" {
		t.Errorf("body %q", body)
	}
	var create core.Call
	for _, c := range f.Calls() {
		if c.Dir != "/repo" || c.Name != "gh" {
			t.Errorf("call %+v not gh in repo root", c)
		}
		if c.Line() != "" && strings.HasPrefix(c.Line(), "gh pr create") {
			create = c
		}
	}
	if argAfter(create, "--base") != "main" || argAfter(create, "--head") != "feat/x" || argAfter(create, "--title") != "T x" {
		t.Errorf("create %v", create.Args)
	}
	lines := f.Lines()
	if n := count(lines, "gh pr edit "+prURL+" --add-reviewer @copilot"); n != 1 {
		t.Errorf("copilot requested %d times: %v", n, lines)
	}
	if count(lines, "gh api") != 0 {
		t.Errorf("REST call sent although the first request worked: %v", lines)
	}
	if _, err := os.Stat(argAfter(create, "--body-file")); !os.IsNotExist(err) {
		t.Errorf("body file left behind")
	}
	noForbidden(t, lines)
}

func TestOpenUpdatesExisting(t *testing.T) {
	f := &core.FakeRunner{}
	f.On("gh pr list", core.Response{Stdout: `[{"url":"` + prURL + `"}]`})
	res, err := NewWith("/repo", f).Open(core.PRRequest{Head: "pr/p/batch-2", Base: "pr/p/batch-1", Title: "T", Body: "b"})
	if err != nil {
		t.Fatal(err)
	}
	if res.URL != prURL || !res.Updated || res.Copilot != CopilotAlready {
		t.Fatalf("result %+v", res)
	}
	lines := f.Lines()
	if count(lines, "gh pr create") != 0 {
		t.Errorf("duplicate PR created: %v", lines)
	}
	if count(lines, "gh pr edit "+prURL+" --base pr/p/batch-1 --title T --body-file") != 1 {
		t.Errorf("PR not updated: %v", lines)
	}
	for _, l := range lines {
		if strings.Contains(l, "--add-reviewer") || strings.HasPrefix(l, "gh api") {
			t.Errorf("review requested on an existing PR: %q", l)
		}
	}
	noForbidden(t, lines)
}

func TestCopilotFallsBackToREST(t *testing.T) {
	f := &core.FakeRunner{}
	f.On("gh pr list", core.Response{Stdout: "[]"})
	f.On("gh pr create", core.Response{Stdout: prURL + "\n"})
	f.On("gh pr edit "+prURL+" --add-reviewer", core.Response{Exit: 1, Stderr: "no such reviewer"})
	res, err := NewWith("/repo", f).Open(core.PRRequest{Head: "h", Base: "b", Title: "t"})
	if err != nil || res.Copilot != CopilotRequested {
		t.Fatalf("res %+v err %v", res, err)
	}
	lines := f.Lines()
	want := "gh api --method POST repos/{owner}/{repo}/pulls/42/requested_reviewers -f reviewers[]=" + CopilotBot
	if count(lines, want) != 1 {
		t.Errorf("REST call missing: %v", lines)
	}
	noForbidden(t, lines)
}

func TestCopilotBothFail(t *testing.T) {
	f := &core.FakeRunner{}
	f.On("gh pr list", core.Response{Stdout: "[]"})
	f.On("gh pr create", core.Response{Stdout: prURL + "\n"})
	f.On("gh pr edit", core.Response{Exit: 1})
	f.On("gh api", core.Response{Err: errors.New("boom")})
	res, err := NewWith("/repo", f).Open(core.PRRequest{Head: "h", Base: "b", Title: "t"})
	if err != nil {
		t.Fatalf("error returned: %v", err)
	}
	if res.URL != prURL || res.Copilot != CopilotFailed {
		t.Fatalf("result %+v", res)
	}
	noForbidden(t, f.Lines())
}

func TestOpenErrors(t *testing.T) {
	f := &core.FakeRunner{}
	f.On("gh pr list", core.Response{Stdout: "[]"})
	f.On("gh pr create", core.Response{Exit: 1, Stderr: "auth"})
	if _, err := NewWith("/repo", f).Open(core.PRRequest{Head: "h", Base: "b"}); err == nil {
		t.Error("create failure not reported")
	}
	if _, err := NewWith("/repo", f).Open(core.PRRequest{Head: "h"}); err == nil {
		t.Error("missing base accepted")
	}
	g := &core.FakeRunner{}
	g.On("gh pr list", core.Response{Stdout: "not json"})
	if _, err := NewWith("/repo", g).Open(core.PRRequest{Head: "h", Base: "b"}); err == nil {
		t.Error("bad list output accepted")
	}
}

func TestMerged(t *testing.T) {
	f := &core.FakeRunner{}
	f.On("gh pr view "+prURL, core.Response{Stdout: `{"state":"MERGED"}`})
	f.On("gh pr view other", core.Response{Stdout: `{"state":"OPEN"}`})
	f.On("gh pr view bad", core.Response{Exit: 1})
	p := NewWith("/repo", f)
	if m, err := p.Merged(prURL); err != nil || !m {
		t.Errorf("merged: %v %v", m, err)
	}
	if m, err := p.Merged("other"); err != nil || m {
		t.Errorf("open: %v %v", m, err)
	}
	if _, err := p.Merged("bad"); err == nil {
		t.Error("failure not reported")
	}
	noForbidden(t, f.Lines())
}

func TestNewUsesExecRunner(t *testing.T) {
	p, ok := New("/repo").(*publisher)
	if !ok {
		t.Fatal("not a publisher")
	}
	if _, ok := p.run.(core.ExecRunner); !ok || p.root != "/repo" {
		t.Errorf("publisher %+v", p)
	}
}
