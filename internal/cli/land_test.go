package cli

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/land"
)

// TestLandArgs shows that the background process of `land --detach` gets the same land without --detach.
func TestLandArgs(t *testing.T) {
	got := landArgs(land.Options{PRs: []int{3, 4}, NoMerge: true, Max: 2, Budget: 7.5})
	want := []string{"land", "--pr", "3", "--pr", "4", "--no-merge", "--max", "2", "--budget", "7.5"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%q, want %q", got, want)
	}
	if got := landArgs(land.Options{All: true}); !reflect.DeepEqual(got, []string{"land", "--all"}) {
		t.Fatalf("%q", got)
	}
	if got := landArgs(land.Options{All: true, Reviewed: true}); !reflect.DeepEqual(got, []string{"land", "--all", "--reviewed"}) {
		t.Fatalf("%q", got)
	}
}

// TestLandReviewedFlag shows that --reviewed reaches the land's options, and is off without it.
func TestLandReviewedFlag(t *testing.T) {
	var got landRequest
	old := startLand
	startLand = func(_ *cobra.Command, r landRequest) error { got = r; return nil }
	t.Cleanup(func() { startLand = old })

	if _, errOut, code := run(t, "land", "--pr", "3", "--reviewed"); code != 0 || !got.Options.Reviewed {
		t.Fatalf("exit %d %+v: %s", code, got, errOut)
	}
	if _, errOut, code := run(t, "land", "--pr", "3"); code != 0 || got.Options.Reviewed {
		t.Fatalf("exit %d %+v: %s", code, got, errOut)
	}
	if out, _, _ := run(t, "land", "--help"); !strings.Contains(out, "--reviewed") || !strings.Contains(out, "say-so") {
		t.Fatalf("help:\n%s", out)
	}
}

// TestLandStartedLine shows that detach finds the run id in the land's first line.
func TestLandStartedLine(t *testing.T) {
	m := landStarted.FindSubmatch([]byte("10:00:00 land land-20261205-100000: 2 pull request(s), at most 3 session(s) at once\n"))
	if m == nil || string(m[1]) != "land-20261205-100000" {
		t.Fatalf("%q", m)
	}
}

// TestLandCheckRunsInTheWorktree shows that the land's check function runs a command through `wavego check`
// in the folder it is given, passes or fails with it, and ends it at the timeout.
func TestLandCheckRunsInTheWorktree(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "marker"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	ok, out := landCheck(context.Background(), dir, []string{"sh", "-c", "test -f marker"}, time.Minute)
	if !ok || !strings.Contains(out, "ok  test -f marker") {
		t.Fatalf("in the worktree: %v %q", ok, out)
	}
	ok, out = landCheck(context.Background(), dir, []string{"sh", "-c", "echo broken; exit 3"}, time.Minute)
	if ok || !strings.Contains(out, "FAIL echo broken; exit 3 (exit 3") || !strings.Contains(out, "broken") || !strings.Contains(out, "log: ") {
		t.Fatalf("a failure: %v %q", ok, out)
	}
	ok, out = landCheck(context.Background(), dir, []string{"sh", "-c", "sleep 5"}, 200*time.Millisecond)
	if ok || !strings.Contains(out, "land.local_timeout") {
		t.Fatalf("the timeout: %v %q", ok, out)
	}
}
