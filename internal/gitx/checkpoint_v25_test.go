package gitx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A checkpoint commits changed and new files with its message, leaves ignored files out, pushes nothing and
// leaves a clean tree (v2.5 SPEC §3).
func TestCheckpointCommitsChangesNotIgnored(t *testing.T) {
	dir, r := newRepo(t)
	remote := filepath.Join(filepath.Dir(dir), "remote.git")
	run(t, filepath.Dir(dir), "init", "-q", "--bare", remote)
	run(t, dir, "remote", "add", "origin", remote)
	commit(t, dir, ".gitignore", "*.log\nbuild/\n")
	run(t, dir, "push", "-q", "origin", "feat/p")
	pushed := run(t, remote, "rev-parse", "--short", "feat/p")

	write(t, filepath.Join(dir, "a.txt"), "changed\n")
	if err := os.MkdirAll(filepath.Join(dir, "sub", "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "sub", "new.go"), "package sub\n")
	write(t, filepath.Join(dir, "debug.log"), "noise\n")
	write(t, filepath.Join(dir, "sub", "build", "out"), "binary\n")

	msg := "tp(1.2): " + CheckpointMarker + "stalled)\n\nstalled: no output for 15m"
	c, made, err := Checkpoint(dir, msg)
	if err != nil || !made || c == "" {
		t.Fatalf("checkpoint %q %v %v", c, made, err)
	}
	if head, _ := r.Head("HEAD"); head != c {
		t.Errorf("HEAD %s, checkpoint %s", head, c)
	}
	files := strings.Fields(run(t, dir, "show", "--name-only", "--format=", c))
	if strings.Join(files, " ") != "a.txt sub/new.go" {
		t.Errorf("committed files %v", files)
	}
	if body := run(t, dir, "log", "-1", "--format=%B"); body != msg {
		t.Errorf("message %q", body)
	}
	if got := run(t, dir, "rev-list", "--count", "HEAD"); got != "3" {
		t.Errorf("%s commits; the checkpoint must be one new commit", got)
	}
	if st := run(t, dir, "status", "--porcelain"); st != "" {
		t.Errorf("tree not clean: %q", st)
	}
	if got := run(t, remote, "rev-parse", "--short", "feat/p"); got != pushed {
		t.Errorf("the remote moved to %s", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "debug.log")); err != nil {
		t.Errorf("the ignored file is gone: %v", err)
	}
}

func TestCheckpointNothingToCommit(t *testing.T) {
	dir, r := newRepo(t)
	write(t, filepath.Join(dir, ".gitignore"), "*.log\n")
	run(t, dir, "add", ".gitignore")
	run(t, dir, "commit", "-q", "-m", "ignore")
	before, _ := r.Head("HEAD")
	write(t, filepath.Join(dir, "only.log"), "ignored\n")
	c, made, err := Checkpoint(dir, "tp(1.2): "+CheckpointMarker+"stalled)")
	if err != nil || made || c != "" {
		t.Fatalf("checkpoint %q %v %v", c, made, err)
	}
	if after, _ := r.Head("HEAD"); after != before {
		t.Errorf("HEAD moved from %s to %s", before, after)
	}
}

func TestCheckpointNotARepository(t *testing.T) {
	isolate(t)
	if _, made, err := Checkpoint(t.TempDir(), "x"); err == nil || made {
		t.Fatalf("made %v err %v", made, err)
	}
}
