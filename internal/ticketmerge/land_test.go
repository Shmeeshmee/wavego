package ticketmerge

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

type fakeRunner struct {
	dir, name      string
	args           []string
	stdout, stderr string
	exit           int
	err            error
}

func (r *fakeRunner) Run(_ context.Context, dir, name string, args ...string) (string, string, int, error) {
	r.dir, r.name, r.args = dir, name, args
	return r.stdout, r.stderr, r.exit, r.err
}

func fake(t *testing.T, r *fakeRunner) {
	t.Helper()
	oldR, oldS := runner, self
	runner, self = r, func() (string, error) { return "/opt/bin/wavego", nil }
	t.Cleanup(func() { runner, self = oldR, oldS })
}

func TestLandArgsAreAReviewedDetachedLand(t *testing.T) {
	want := strings.Fields("land --pr 12 --reviewed --detach")
	if got := LandArgs(12); !slices.Equal(got, want) {
		t.Errorf("LandArgs %q, want %q", got, want)
	}
}

func TestLandRunsWavegoAndReturnsTheRun(t *testing.T) {
	r := &fakeRunner{stdout: "land land-20261214-210117 started in the background (pid 42); follow it with " +
		"`wavego status land-20261214-210117`\n"}
	fake(t, r)
	id, err := Land(context.Background(), "/srv/repo", 12)
	if err != nil || id != "land-20261214-210117" {
		t.Fatalf("Land = %q, %v", id, err)
	}
	if r.dir != "/srv/repo" || r.name != "/opt/bin/wavego" || !slices.Equal(r.args, strings.Fields("land --pr 12 --reviewed --detach")) {
		t.Errorf("ran %q %q in %q", r.name, r.args, r.dir)
	}
}

func TestLandWithoutARunID(t *testing.T) {
	fake(t, &fakeRunner{stdout: "land started in the background (pid 42) and has not named its run yet\n"})
	if id, err := Land(context.Background(), "/srv/repo", 3); id != "" || err != nil {
		t.Errorf("Land = %q, %v", id, err)
	}
}

func TestLandFails(t *testing.T) {
	fake(t, &fakeRunner{exit: 2, stderr: "one\ntwo\nland: not a repository\n"})
	if _, err := Land(context.Background(), "/srv/repo", 3); err == nil || !strings.Contains(err.Error(), "exit 2") ||
		!strings.Contains(err.Error(), "not a repository") {
		t.Errorf("exit 2: %v", err)
	}
	boom := errors.New("boom")
	fake(t, &fakeRunner{err: boom})
	if _, err := Land(context.Background(), "/srv/repo", 3); !errors.Is(err, boom) {
		t.Errorf("run error: %v", err)
	}
	r := &fakeRunner{}
	fake(t, r)
	if _, err := Land(context.Background(), "/srv/repo", 0); err == nil || r.args != nil {
		t.Errorf("pr 0: %v, ran %q", err, r.args)
	}
	if _, err := Land(context.Background(), "", 3); err == nil || r.args != nil {
		t.Errorf("no repo: %v, ran %q", err, r.args)
	}
}
