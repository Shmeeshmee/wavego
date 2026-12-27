package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// gitEnv makes git in this test read no real configuration and commit as a test identity.
func gitEnv(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(k, "fakegh-test")
	}
	for _, k := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(k, "fakegh-test@example.com")
	}
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// remoteWith makes a bare repository with main (README.md) and one branch per file in branches, each one
// commit on main that writes its file, and returns it.
func remoteWith(t *testing.T, branches map[string]string) string {
	t.Helper()
	root := t.TempDir()
	remote, work := filepath.Join(root, "remote.git"), filepath.Join(root, "work")
	gitIn(t, root, "init", "-q", "--bare", "-b", "main", remote)
	gitIn(t, root, "init", "-q", "-b", "main", work)
	write := func(name, text string) {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(work, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(work, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("README.md", "# test\n")
	gitIn(t, work, "add", "-A")
	gitIn(t, work, "commit", "-q", "-m", "init")
	gitIn(t, work, "push", "-q", remote, "main")
	for branch, file := range branches {
		gitIn(t, work, "checkout", "-q", "-b", branch, "main")
		write(file, "change on "+branch+"\n")
		gitIn(t, work, "add", "-A")
		gitIn(t, work, "commit", "-q", "-m", "change on "+branch)
		gitIn(t, work, "push", "-q", remote, branch)
		gitIn(t, work, "checkout", "-q", "main")
	}
	return remote
}

func call(t *testing.T, dir string, args ...string) (string, string, int) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(args, dir, &out, &errb)
	return out.String(), errb.String(), code
}

// TestCreateEditAndMergeInRemote: pr create writes the next pull request with new-pr.json's fields for its
// head and prints its URL; a second create for the same head and a head the remote lacks are refused; pr edit
// by URL records a review request; with merge_in_remote a squash merge puts the head's change on
// the base in the remote, and a merge that conflicts is refused and changes nothing.
func TestCreateEditAndMergeInRemote(t *testing.T) {
	gitEnv(t)
	remote := remoteWith(t, map[string]string{"feat/a": "a.txt", "feat/b": "b.txt", "feat/c": "a.txt"})
	t.Setenv(RemoteEnv, remote)
	dir := t.TempDir()
	writeJSON(t, dir, "user.json", User{Login: "octo-user"})
	writeJSON(t, dir, "repo.json", Repo{NameWithOwner: "octo-user/example-app", MergeInRemote: true})
	writeJSON(t, dir, prFile(4), PR{Number: 4, Title: "old", Author: "octo-user", Head: "feat/old", Base: "main", State: "merged"})
	writeJSON(t, dir, "new-pr.json", NewPR{
		Default: PR{Checks: []Check{{Name: "test", State: "pass"}}},
		ByHead:  map[string]PR{"feat/b": {Comments: []Comment{{ID: 7, Author: "octo-reviewer", Body: "/hold"}}}},
	})
	body := filepath.Join(t.TempDir(), "body.md")
	if err := os.WriteFile(body, []byte("the body\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, stderr, code := call(t, dir, "pr", "create", "--base", "main", "--head", "feat/a", "--title", "Add a", "--body-file", body)
	if code != 0 || !strings.HasSuffix(strings.TrimSpace(out), "/octo-user/example-app/pull/5") {
		t.Fatalf("pr create: exit %d, %q %q", code, out, stderr)
	}
	a, err := (&fake{dir: dir}).pr("5")
	if err != nil {
		t.Fatal(err)
	}
	if a.Title != "Add a" || a.Body != "the body\n" || a.Author != "octo-user" || a.Base != "main" || a.Head != "feat/a" ||
		len(a.Checks) != 1 || len(a.Comments) != 0 || a.PushedAt.IsZero() || !open(a) {
		t.Errorf("pull request 5: %+v", a)
	}
	if _, _, code := call(t, dir, "pr", "create", "--base", "main", "--head", "feat/b", "--title", "Add b", "--body", "b"); code != 0 {
		t.Fatal("pr create feat/b failed")
	}
	if b, _ := (&fake{dir: dir}).pr("6"); len(b.Comments) != 1 || b.Comments[0].Body != "/hold" || b.Comments[0].At.IsZero() || len(b.Checks) != 0 {
		t.Errorf("pull request 6 does not have feat/b's fields: %+v", b)
	}
	if _, stderr, code := call(t, dir, "pr", "create", "--base", "main", "--head", "feat/a", "--title", "again"); code == 0 ||
		!strings.Contains(stderr, "already exists") {
		t.Errorf("a second pull request for feat/a: exit %d, %q", code, stderr)
	}
	if _, _, code := call(t, dir, "pr", "create", "--base", "main", "--head", "feat/none", "--title", "none"); code == 0 {
		t.Error("a pull request for a head the remote lacks was created")
	}

	url := strings.TrimSpace(out)
	if out, stderr, code := call(t, dir, "pr", "edit", url, "--add-reviewer", "@copilot"); code != 0 || strings.TrimSpace(out) != url {
		t.Errorf("pr edit --add-reviewer: exit %d, %q %q", code, out, stderr)
	}
	if c := changes(t, dir); len(c) != 3 || c[2] != (Change{Op: "request_review", Number: 5, Login: "@copilot"}) {
		t.Errorf("the edit recorded %+v, want a request_review of @copilot on #5", c)
	}
	if out, _, code := call(t, dir, "api", "repos/{owner}/{repo}/pulls/5/requested_reviewers"); code != 0 || strings.Contains(out, "opilot") {
		t.Errorf("requested reviewers after the edit: %q; the request is recorded, \"requested\" is the test's", out)
	}
	if p, err := (&fake{dir: dir}).pr("5"); err != nil || len(p.Reviews) != 1 || p.Reviews[0].Author != CopilotLogin || !p.Reviews[0].Bot {
		t.Errorf("Copilot did not review at once: %+v, %v", p.Reviews, err)
	}
	if out, _, code := call(t, dir, "pr", "view", url, "--json", "state"); code != 0 || !strings.Contains(out, `"OPEN"`) {
		t.Errorf("pr view by URL: exit %d, %q", code, out)
	}

	before := gitIn(t, filepath.Dir(remote), "--git-dir", remote, "rev-parse", "main")
	if _, stderr, code := call(t, dir, "pr", "merge", "5", "-R", "octo-user/example-app", "--squash"); code != 0 {
		t.Fatalf("merge 5: %s", stderr)
	}
	after := gitIn(t, filepath.Dir(remote), "--git-dir", remote, "rev-parse", "main")
	if parent := gitIn(t, filepath.Dir(remote), "--git-dir", remote, "rev-parse", "main^"); parent != before {
		t.Errorf("the squash commit's parent is %s, want the old main %s", parent, before)
	}
	if got := gitIn(t, filepath.Dir(remote), "--git-dir", remote, "show", "main:a.txt"); got != "change on feat/a" {
		t.Errorf("a.txt on main after the merge: %q", got)
	}
	if subj := gitIn(t, filepath.Dir(remote), "--git-dir", remote, "log", "-1", "--format=%s", "main"); subj != "Add a (#5)" {
		t.Errorf("the squash commit says %q", subj)
	}

	// feat/c writes a.txt from the old main: it conflicts with what #5 merged.
	if _, _, code := call(t, dir, "pr", "create", "--base", "main", "--head", "feat/c", "--title", "Add c"); code != 0 {
		t.Fatal("pr create feat/c failed")
	}
	if _, stderr, code := call(t, dir, "pr", "merge", "7", "--merge"); code == 0 || !strings.Contains(stderr, "not mergeable") {
		t.Errorf("a conflicting merge: exit %d, %q", code, stderr)
	}
	if now := gitIn(t, filepath.Dir(remote), "--git-dir", remote, "rev-parse", "main"); now != after {
		t.Error("a refused merge moved main")
	}
	if c, _ := (&fake{dir: dir}).pr("7"); !open(c) {
		t.Error("a refused merge marked the pull request merged")
	}
	var ops []string
	for _, c := range changes(t, dir) {
		ops = append(ops, c.Op)
	}
	if want := []string{"create", "create", "request_review", "merge", "create"}; !slices.Equal(ops, want) {
		t.Errorf("changes %q, want %q", ops, want)
	}
}
