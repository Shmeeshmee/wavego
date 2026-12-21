package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/forge"
)

// TestViewedFiles: forge's PRFiles and MarkViewed read and write fakegh's files and viewed state; a file whose
// blob changed since its mark reads unviewed again, and a refused path is an error naming only that file.
func TestViewedFiles(t *testing.T) {
	dir := fixture(t)
	p := PR{Number: 3, Title: "Files", Author: "octo-user", Head: "feat/files", Base: "main", PushedAt: t0,
		Files:     []PRFile{{"a.go", "b1"}, {"a_test.go", "b2"}, {"docs/x.md", "b3"}, {"go.sum", "b4"}},
		MarkFails: []string{"go.sum"}}
	writeJSON(t, dir, prFile(3), p)
	f := forge.New(t.TempDir(), inProcess{dir})

	files, err := f.PRFiles(3)
	want := []core.PRFile{{Path: "a.go"}, {Path: "a_test.go"}, {Path: "docs/x.md"}, {Path: "go.sum"}}
	if err != nil || !reflect.DeepEqual(files, want) {
		t.Fatalf("PRFiles: %+v, %v; want %+v", files, err, want)
	}
	n, err := f.MarkViewed(3, []string{"a_test.go", "docs/x.md", "go.sum"})
	if n != 2 || err == nil || !strings.Contains(err.Error(), "Resource not accessible") {
		t.Fatalf("MarkViewed: %d, %v; want 2 marked and the refusal of go.sum", n, err)
	}
	var marks []string
	for _, c := range changes(t, dir) {
		if c.Op == "mark_viewed" && c.Number == 3 {
			marks = append(marks, c.Path)
		}
	}
	if !reflect.DeepEqual(marks, []string{"a_test.go", "docs/x.md"}) {
		t.Errorf("mark_viewed changes %q", marks)
	}
	files, _ = f.PRFiles(3)
	viewed := map[string]bool{}
	for _, x := range files {
		viewed[x.Path] = x.Viewed
	}
	if !reflect.DeepEqual(viewed, map[string]bool{"a.go": false, "a_test.go": true, "docs/x.md": true, "go.sum": false}) {
		t.Errorf("viewed state after the marks: %v", viewed)
	}

	// A push changes a_test.go: it reads unviewed again.
	var cur PR
	if err := (&fake{dir: dir}).readJSON(prFile(3), &cur); err != nil {
		t.Fatal(err)
	}
	cur.Files[1].SHA = "b2-new"
	writeJSON(t, dir, prFile(3), cur)
	files, _ = f.PRFiles(3)
	if files[1].Viewed || !files[2].Viewed {
		t.Errorf("after a change of a_test.go: %+v, want it unviewed and docs/x.md still viewed", files)
	}

	if n, err := f.MarkViewed(3, []string{"nope.txt"}); n != 0 || err == nil {
		t.Errorf("marking a file the pull request lacks: %d, %v; want an error", n, err)
	}
}

// TestFilesFromRemote: with no Files, a pull request's files are those changed from the merge base of its base
// and head in $FAKEGH_REMOTE, removed files included.
func TestFilesFromRemote(t *testing.T) {
	root := t.TempDir()
	work, remote := filepath.Join(root, "work"), filepath.Join(root, "remote.git")
	git := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(work, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(work, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git(root, "init", "-q", "--bare", "-b", "main", remote)
	git(root, "init", "-q", "-b", "main", work)
	write("old.md", "old\n")
	write("keep.go", "package a\n")
	git(work, "add", "-A")
	git(work, "commit", "-q", "-m", "base")
	git(work, "checkout", "-q", "-b", "feat/x")
	write("new_test.go", "package a\n")
	write("keep.go", "package a // changed\n")
	git(work, "rm", "-q", "old.md")
	git(work, "add", "-A")
	git(work, "commit", "-q", "-m", "change")
	git(work, "push", "-q", remote, "main", "feat/x")
	t.Setenv(RemoteEnv, remote)

	dir := fixture(t)
	writeJSON(t, dir, prFile(4), PR{Number: 4, Title: "x", Author: "octo-user", Head: "feat/x", Base: "main", PushedAt: t0})
	f := forge.New(t.TempDir(), inProcess{dir})
	files, err := f.PRFiles(4)
	want := []core.PRFile{{Path: "keep.go"}, {Path: "new_test.go"}, {Path: "old.md"}}
	if err != nil || !reflect.DeepEqual(files, want) {
		t.Fatalf("PRFiles: %+v, %v; want %+v", files, err, want)
	}
	if n, err := f.MarkViewed(4, []string{"new_test.go", "old.md"}); n != 2 || err != nil {
		t.Fatalf("MarkViewed: %d, %v", n, err)
	}
	files, _ = f.PRFiles(4)
	if files[0].Viewed || !files[1].Viewed || !files[2].Viewed {
		t.Errorf("viewed state %+v, want new_test.go and old.md viewed", files)
	}
}
