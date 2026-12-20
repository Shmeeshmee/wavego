package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/forge"
)

// inProcess is a core.Runner that answers every gh call with fakegh's run, in this process.
type inProcess struct{ dir string }

func (r inProcess) Run(_ context.Context, _ string, name string, args ...string) (string, string, int, error) {
	if name != "gh" {
		return "", "", 127, nil
	}
	var out, errb bytes.Buffer
	code := run(args, r.dir, &out, &errb)
	return out.String(), errb.String(), code, nil
}

func writeJSON(t *testing.T, dir, name string, v any) {
	t.Helper()
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func changes(t *testing.T, dir string) []Change {
	t.Helper()
	f, err := os.Open(filepath.Join(dir, "changes.jsonl"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []Change
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var c Change
		if err := json.Unmarshal(sc.Bytes(), &c); err != nil {
			t.Fatal(err)
		}
		out = append(out, c)
	}
	return out
}

var t0 = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

// fixture writes a signed-in user, a repository and two pull requests.
func fixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeJSON(t, dir, "user.json", User{Login: "octo-user"})
	writeJSON(t, dir, "repo.json", Repo{NameWithOwner: "octo-user/example-app"})
	writeJSON(t, dir, prFile(1), PR{Number: 1, Title: "Add a", Author: "octo-user", Head: "feat/demo-a", Base: "main",
		HeadSHA: "abc", PushedAt: t0,
		Reviews: []Review{{Author: "octo-reviewer", State: "CHANGES_REQUESTED", Body: "see the notes", At: t0.Add(time.Hour)},
			{Author: "review-bot", Bot: true, State: "COMMENTED", At: t0.Add(2 * time.Hour)}},
		Comments: []Comment{
			{ID: 11, Author: "octo-user", Body: "/land", At: t0.Add(3 * time.Hour)},
			{ID: 12, Thread: "T1", Author: "octo-reviewer", Path: "a.go", Line: 7, Body: "rename x", At: t0.Add(time.Hour)},
			{ID: 13, Thread: "T1", Author: "review-bot", Bot: true, Path: "a.go", Line: 7, Body: "agreed", At: t0.Add(2 * time.Hour)},
		},
		Checks: []Check{{Name: "test", State: "fail", RunID: "77"}, {Name: "lint", State: "pass"}},
		Logs:   map[string]string{"77": "line 1\nline 2\nFAIL: TestA\n"},
	})
	writeJSON(t, dir, prFile(2), PR{Number: 2, Title: "Add b", Author: "someone-else", Head: "feat/demo-b", Base: "feat/demo-a",
		Mergeable: "CONFLICTING", UpdateConflict: true, PushedAt: t0})
	return dir
}

// TestForgeReadsFakegh: internal/forge reads every answer of fakegh as it reads gh's.
func TestForgeReadsFakegh(t *testing.T) {
	dir := fixture(t)
	f := forge.New(t.TempDir(), inProcess{dir})

	me, err := f.Me()
	if err != nil || me != "octo-user" {
		t.Fatalf("Me = %q, %v", me, err)
	}
	all, err := f.Open("")
	if err != nil || len(all) != 2 {
		t.Fatalf("Open = %+v, %v", all, err)
	}
	mine, err := f.Open("octo-user")
	if err != nil || len(mine) != 1 || mine[0].Number != 1 {
		t.Fatalf("Open(octo-user) = %+v, %v", mine, err)
	}
	p, err := f.Get(1)
	if err != nil {
		t.Fatal(err)
	}
	if p.Head != "feat/demo-a" || p.Base != "main" || p.HeadSHA != "abc" || p.Mergeable != core.MergeableYes ||
		p.URL != "https://github.com/octo-user/example-app/pull/1" || p.Author != "octo-user" {
		t.Errorf("Get(1) = %+v", p)
	}
	if p2, _ := f.Get(2); p2.Mergeable != core.MergeableConflict {
		t.Errorf("Get(2).Mergeable = %q", p2.Mergeable)
	}
	revs, err := f.Reviews(1)
	if err != nil || len(revs) != 2 || revs[0].State != core.ReviewChangesRequested || revs[0].Author != "octo-reviewer" || !revs[1].Bot {
		t.Errorf("Reviews = %+v, %v", revs, err)
	}
	cs, err := f.Comments(1)
	if err != nil || len(cs) != 3 {
		t.Fatalf("Comments = %+v, %v", cs, err)
	}
	if cs[0].ID != "12" || cs[0].ThreadID != "T1" || cs[0].Path != "a.go" || cs[0].Line != 7 || cs[0].Bot {
		t.Errorf("first comment = %+v", cs[0])
	}
	if !cs[1].Bot || cs[2].ID != "11" || cs[2].ThreadID != "" || cs[2].Body != "/land" {
		t.Errorf("comments = %+v", cs)
	}
	checks, err := f.Checks(1)
	if err != nil || len(checks) != 2 || checks[0].State != core.CheckFail || checks[0].RunID != "77" || checks[1].State != core.CheckPass {
		t.Errorf("Checks = %+v, %v", checks, err)
	}
	if none, err := f.Checks(2); err != nil || len(none) != 0 {
		t.Errorf("Checks of a pull request without checks = %+v, %v; want none", none, err)
	}
	log, err := f.FailedLog(checks[0], 0)
	if err != nil || !strings.Contains(log, "FAIL: TestA") {
		t.Errorf("FailedLog = %q, %v", log, err)
	}
	if at, err := f.LastPush(1); err != nil || !at.Equal(t0) {
		t.Errorf("LastPush = %v, %v", at, err)
	}

	if changes(t, dir) != nil {
		t.Fatal("reading changed something")
	}
	if err := f.Reply(1, cs[0], "renamed"); err != nil {
		t.Fatal(err)
	}
	if err := f.Reply(1, cs[2], "thanks"); err != nil {
		t.Fatal(err)
	}
	if err := f.Resolve("T1"); err != nil {
		t.Fatal(err)
	}
	if err := f.RequestReview(1, "octo-reviewer"); err != nil {
		t.Fatal(err)
	}
	if err := f.UpdateBranch(1); err != nil {
		t.Fatal(err)
	}
	if err := f.UpdateBranch(2); err == nil {
		t.Error("UpdateBranch of a conflicting pull request did not fail")
	}
	if err := f.SetBase(2, "release"); err != nil {
		t.Fatal(err)
	}
	if err := f.Merge(1, "squash", true); err != nil {
		t.Fatal(err)
	}
	if err := f.Merge(1, "squash", true); err == nil {
		t.Error("a second merge of the same pull request did not fail")
	}
	got := changes(t, dir)
	want := []Change{
		{Op: "reply", Number: 1, Thread: "T1", Body: "renamed"},
		{Op: "reply", Number: 1, Body: "> @octo-user wrote:\n>\n> /land\n\nthanks"},
		{Op: "resolve", Number: 1, Thread: "T1"},
		{Op: "request_review", Number: 1, Login: "octo-reviewer"},
		{Op: "update_branch", Number: 1},
		{Op: "update_branch", Number: 2},
		{Op: "set_base", Number: 2, Base: "release"},
		{Op: "merge", Number: 1, Method: "squash", Delete: true},
	}
	if len(got) != len(want) {
		t.Fatalf("changes = %+v\nwant %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("change %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	if open, _ := f.Open(""); len(open) != 1 || open[0].Number != 2 || open[0].Base != "release" {
		t.Errorf("after the merge Open = %+v, want only #2", open)
	}
	if cs, _ := f.Comments(1); !cs[0].Resolved {
		t.Errorf("thread T1 not resolved after Resolve: %+v", cs[0])
	}
}

// TestSignedOut: without a sign-in every call exits 4 with gh's words, and forge says to sign in.
func TestSignedOut(t *testing.T) {
	dir := t.TempDir()
	writeJSON(t, dir, "user.json", User{Login: "octo-user", SignedOut: true})
	var out, errb bytes.Buffer
	if code := run([]string{"auth", "status"}, dir, &out, &errb); code != 4 || !strings.Contains(errb.String(), "gh auth login") {
		t.Errorf("auth status: exit %d, stderr %q", code, errb.String())
	}
	if _, err := forge.New(t.TempDir(), inProcess{dir}).Me(); err == nil || !strings.Contains(err.Error(), "gh auth login") {
		t.Errorf("Me: %v, want a sign-in error", err)
	}
}

// TestCallsRecordedAndUnknownRefused: every call is recorded; an unknown call and --admin fail.
func TestCallsRecordedAndUnknownRefused(t *testing.T) {
	dir := fixture(t)
	var out, errb bytes.Buffer
	if code := run([]string{"auth", "status"}, dir, &out, &errb); code != 0 || !strings.Contains(out.String(), "octo-user") {
		t.Errorf("auth status: exit %d, %q", code, out.String())
	}
	if code := run([]string{"release", "create", "v1"}, dir, &out, &errb); code == 0 {
		t.Error("an unknown command succeeded")
	}
	if code := run([]string{"pr", "merge", "1", "--squash", "--admin"}, dir, &out, &errb); code == 0 {
		t.Error("a merge with --admin succeeded")
	}
	out.Reset()
	if code := run([]string{"pr", "edit", "--help"}, dir, &out, &errb); code != 0 || !strings.Contains(out.String(), "--add-reviewer") {
		t.Errorf("pr edit --help: exit %d, %q", code, out.String())
	}
	b, err := os.ReadFile(filepath.Join(dir, "calls.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(b), "\n"); n != 4 {
		t.Errorf("%d calls recorded, want 4:\n%s", n, b)
	}
	if changes(t, dir) != nil {
		t.Error("a refused merge was recorded as a change")
	}
	if code := run([]string{"auth", "status"}, "", &out, &errb); code == 0 {
		t.Error("fakegh without FAKEGH_DIR succeeded")
	}
}
