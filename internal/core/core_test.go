package core

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestPlanResolve(t *testing.T) {
	p := &Plan{
		Defaults: Settings{Model: "plan-model"},
		Packages: []Package{
			{ID: "1.1", Settings: Settings{Effort: "high"}},
			{ID: "1.10", Settings: Settings{Model: "own", Effort: "low"}},
		},
	}
	cfg := Settings{Model: "cfg-model", Effort: "medium"}
	if got := p.Resolve("1.1", cfg); got != (Settings{"plan-model", "high"}) {
		t.Fatal(got)
	}
	if got := p.Resolve("1.10", cfg); got != (Settings{"own", "low"}) {
		t.Fatal(got)
	}
	if got := (&Plan{}).Resolve("x", cfg); got != cfg {
		t.Fatal(got)
	}
	if _, ok := p.Package("1.2"); ok {
		t.Fatal("found a missing package")
	}
	if pk, ok := p.Package("1.10"); !ok || pk.Model != "own" {
		t.Fatal(pk)
	}
	if !PRBatch.Valid() || PRMode("x").Valid() {
		t.Fatal("PRMode.Valid")
	}
}

func TestExitCode(t *testing.T) {
	cases := map[error]int{
		nil:                              ExitOK,
		ErrStopped:                       ExitStopped,
		errors.New("x"):                  ExitStopped,
		ErrNotImplemented:                ExitStopped,
		UsageErr(errors.New("bad flag")): ExitUsage,
		fmt.Errorf("w: %w", UsageErr(ErrStopped)): ExitUsage,
		&ExitError{Code: 7}:                       7,
		fmt.Errorf("w: %w", &ExitError{Code: 0}):  0,
		ErrInterrupted:                            ExitInterrupted,
		fmt.Errorf("w: %w", context.Canceled):     ExitInterrupted,
	}
	for err, want := range cases {
		if got := ExitCode(err); got != want {
			t.Errorf("ExitCode(%v) = %d, want %d", err, got, want)
		}
	}
	if UsageErr(nil) != nil {
		t.Fatal("UsageErr(nil) is not nil")
	}
}

func TestIntegrationPkg(t *testing.T) {
	if IntegrationPkg(3) != "batch-3" || IntegrationBatch("batch-3") != 3 || IntegrationBatch("1.1") != 0 ||
		IntegrationBatch("batch-0") != 0 || IntegrationBatch("batch-") != 0 {
		t.Fatal("integration package names")
	}
}

func TestFakeClock(t *testing.T) {
	c := NewFakeClock(t0)
	a := c.After(time.Minute)
	b := c.After(2 * time.Minute)
	now := c.After(0)
	select {
	case <-now:
	default:
		t.Fatal("After(0) did not fire")
	}
	c.Advance(90 * time.Second)
	select {
	case got := <-a:
		if !got.Equal(t0.Add(90 * time.Second)) {
			t.Fatal(got)
		}
	default:
		t.Fatal("a did not fire")
	}
	select {
	case <-b:
		t.Fatal("b fired early")
	default:
	}
	if c.Waiters() != 1 || c.Since(t0) != 90*time.Second {
		t.Fatal(c.Waiters(), c.Since(t0))
	}
	c.Set(t0) // never backwards
	if !c.Now().Equal(t0.Add(90 * time.Second)) {
		t.Fatal(c.Now())
	}
	c.Set(t0.Add(time.Hour))
	<-b
	var _ Clock = c
	var _ Clock = RealClock{}
	if (RealClock{}).Since(time.Now().Add(-time.Second)) < time.Second {
		t.Fatal("real clock")
	}
}

func TestExecRunner(t *testing.T) {
	r := ExecRunner{Env: []string{"WAVEGO_X=yes"}}
	out, _, exit, err := r.Run(context.Background(), t.TempDir(), "sh", "-c", `echo "$WAVEGO_X"; pwd >/dev/null; echo e >&2; exit 3`)
	if err != nil || exit != 3 || out != "yes\n" {
		t.Fatalf("%q %d %v", out, exit, err)
	}
	_, se, exit, err := r.Run(context.Background(), "", "sh", "-c", "echo oops >&2")
	if err != nil || exit != 0 || se != "oops\n" {
		t.Fatalf("%q %d %v", se, exit, err)
	}
	if _, _, _, err := r.Run(context.Background(), "", "no-such-tool-wavego"); err == nil {
		t.Fatal("missing tool: no error")
	}
}

func TestFakeRunner(t *testing.T) {
	var f FakeRunner
	var _ Runner = &f
	f.On("git rev-parse", Response{Stdout: "abc\n"})
	f.On("git rev-parse --show-toplevel", Response{Stdout: "/r\n"})
	f.OnFunc("docker", func(c Call) Response { return Response{Exit: 1, Stderr: c.Dir} })
	ctx := context.Background()
	if out, _, _, _ := f.Run(ctx, "/d", "git", "rev-parse", "HEAD"); out != "abc\n" {
		t.Fatal(out)
	}
	if out, _, _, _ := f.Run(ctx, "/d", "git", "rev-parse", "--show-toplevel"); out != "/r\n" {
		t.Fatal(out)
	}
	if _, se, exit, _ := f.Run(ctx, "/w", "docker", "ps"); exit != 1 || se != "/w" {
		t.Fatal(exit, se)
	}
	if out, _, exit, err := f.Run(ctx, "", "gh", "pr"); out != "" || exit != 0 || err != nil {
		t.Fatal("unmatched call")
	}
	lines := f.Lines()
	if len(lines) != 4 || lines[0] != "git rev-parse HEAD" || f.Calls()[2].Dir != "/w" {
		t.Fatal(lines)
	}
}
