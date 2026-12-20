package notify

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
)

var msg = Message{
	Kind: "finished", RunID: "demo-20260101-000000", Project: "example-app", Plan: "feat/demo",
	Status: "finished", Reason: "all packages done", ReportPath: "/home/user/report.md",
	Done: 3, Total: 4, Cost: 1.5, Duration: 90*time.Minute + 2*time.Second + 300*time.Millisecond,
}

// fakeWorld makes notify-send installed (or not) and the environment hold env only, with no runtime dir
// added (mem's tests cover how mem.SessionEnv finds the user's bus).
func fakeWorld(t *testing.T, installed bool, env ...string) {
	t.Helper()
	t.Setenv("WAVEGO_HOME", t.TempDir())
	oldLook, oldEnv, oldSE, oldLimit := lookPath, environ, sessionEnv, limit
	t.Cleanup(func() { lookPath, environ, sessionEnv, limit = oldLook, oldEnv, oldSE, oldLimit })
	lookPath = func(name string) (string, error) {
		if installed && name == "notify-send" {
			return "/usr/bin/notify-send", nil
		}
		return "", errors.New("not found")
	}
	environ = func() []string { return env }
	sessionEnv = func(env []string) []string { return env }
}

func TestDesktopNotifySend(t *testing.T) {
	fakeWorld(t, true, "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus")
	r := &core.FakeRunner{}
	res := Send(context.Background(), config.Notify{Desktop: true}, r, msg)
	if len(res) != 1 || res[0].Kind != "desktop" || !res[0].OK {
		t.Fatalf("results %+v", res)
	}
	calls := r.Calls()
	if len(calls) != 1 || calls[0].Name != "env" {
		t.Fatalf("calls %v", r.Lines())
	}
	a := calls[0].Args
	i := indexOf(a, "notify-send")
	if i < 0 || len(a) != i+4 {
		t.Fatalf("args %q", a)
	}
	if indexOf(a[:i], "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus") < 0 {
		t.Errorf("bus not passed: %q", a)
	}
	title, text := a[i+2], a[i+3]
	for _, want := range []string{"example-app", "feat/demo", "finished"} {
		if !strings.Contains(title, want) {
			t.Errorf("title %q lacks %q", title, want)
		}
	}
	for _, want := range []string{"3 of 4", "$1.50", "1h30m2s"} {
		if !strings.Contains(text, want) {
			t.Errorf("text %q lacks %q", text, want)
		}
	}
}

func TestDesktopSkippedWithoutProgram(t *testing.T) {
	fakeWorld(t, false, "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus")
	r := &core.FakeRunner{}
	res := Send(context.Background(), config.Notify{Desktop: true}, r, msg)
	if len(res) != 1 || res[0].OK || !strings.HasPrefix(res[0].Detail, "skipped") {
		t.Fatalf("results %+v", res)
	}
	if len(r.Calls()) != 0 {
		t.Fatalf("ran %v", r.Lines())
	}
}

func TestDesktopSkippedWithoutBus(t *testing.T) {
	fakeWorld(t, true, "PATH=/usr/bin")
	r := &core.FakeRunner{}
	res := Send(context.Background(), config.Notify{Desktop: true}, r, msg)
	if len(res) != 1 || res[0].OK || !strings.Contains(res[0].Detail, "skipped: no session bus") {
		t.Fatalf("results %+v", res)
	}
	if len(r.Calls()) != 0 {
		t.Fatalf("ran %v", r.Lines())
	}
}

func TestCommandThroughShellWithVariables(t *testing.T) {
	fakeWorld(t, false)
	r := &core.FakeRunner{}
	res := Send(context.Background(), config.Notify{Command: "echo hi"}, r, msg)
	if len(res) != 1 || res[0].Kind != "command" || !res[0].OK {
		t.Fatalf("results %+v", res)
	}
	calls := r.Calls()
	if len(calls) != 1 || calls[0].Name != "env" {
		t.Fatalf("calls %v", r.Lines())
	}
	a := calls[0].Args
	n := len(a)
	if n < 3 || a[n-3] != "sh" || a[n-2] != "-c" || a[n-1] != "echo hi" {
		t.Fatalf("not through the shell: %q", a)
	}
	want := []string{
		"WAVEGO_RUN_ID=demo-20260101-000000", "WAVEGO_STATUS=finished", "WAVEGO_PROJECT=example-app",
		"WAVEGO_REASON=all packages done", "WAVEGO_COST=1.50", "WAVEGO_REPORT=/home/user/report.md",
	}
	for _, w := range want {
		if indexOf(a[:n-3], w) < 0 {
			t.Errorf("missing %q in %q", w, a)
		}
	}
}

// blockingRunner never returns on its own, as a command that ignores its context.
type blockingRunner struct{ release chan struct{} }

func (b blockingRunner) Run(ctx context.Context, dir, name string, args ...string) (string, string, int, error) {
	<-b.release
	return "", "", 0, nil
}

func TestCommandAbandonedAfterLimit(t *testing.T) {
	fakeWorld(t, false)
	limit = 20 * time.Millisecond
	b := blockingRunner{release: make(chan struct{})}
	defer close(b.release)
	start := time.Now()
	res := Send(context.Background(), config.Notify{Command: "sleep 100"}, b, msg)
	if time.Since(start) > 150*time.Millisecond {
		t.Fatalf("not abandoned: took %v", time.Since(start))
	}
	if len(res) != 1 || res[0].OK || !strings.Contains(res[0].Detail, "abandoned") {
		t.Fatalf("results %+v", res)
	}
}

func TestBothOffRunsNothing(t *testing.T) {
	fakeWorld(t, true, "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus")
	r := &core.FakeRunner{}
	if res := Send(context.Background(), config.Notify{}, r, msg); len(res) != 0 {
		t.Fatalf("results %+v", res)
	}
	if len(r.Calls()) != 0 {
		t.Fatalf("ran %v", r.Lines())
	}
}

func TestOneFailureDoesNotStopTheOther(t *testing.T) {
	fakeWorld(t, true, "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus")
	cfg := config.Notify{Desktop: true, Command: "notify-me"}

	r := &core.FakeRunner{}
	r.On("env DBUS_SESSION_BUS_ADDRESS", core.Response{Exit: 1, Stderr: "no server\nmore"})
	res := Send(context.Background(), cfg, r, msg)
	if len(res) != 2 || res[0].OK || res[0].Detail != "exit 1: no server" || !res[1].OK {
		t.Fatalf("desktop failing: %+v", res)
	}

	r = &core.FakeRunner{}
	r.On("env WAVEGO_RUN_ID", core.Response{Err: errors.New("cannot start")})
	res = Send(context.Background(), cfg, r, msg)
	if len(res) != 2 || !res[0].OK || res[1].OK || res[1].Detail != "cannot start" {
		t.Fatalf("command failing: %+v", res)
	}
	if len(r.Calls()) != 2 {
		t.Fatalf("calls %v", r.Lines())
	}
}

func TestMessageWithoutReason(t *testing.T) {
	m := msg
	m.Reason = ""
	if strings.Contains(Text(m), "\n") {
		t.Fatalf("text %q", Text(m))
	}
}

func indexOf(a []string, s string) int {
	for i, v := range a {
		if v == s {
			return i
		}
	}
	return -1
}

// TestTextOfAWaitingLand: the notification of a finished land names how many pull requests wait on the
// owner; with none waiting, and for a plan run, it reads as before.
func TestTextOfAWaitingLand(t *testing.T) {
	m := msg
	m.Plan, m.Done, m.Total = core.LandPrefix, 4, 4
	m.Land = &core.LandCounts{Total: 4, Merged: 2, Waiting: 1, Left: 1}
	if got := Text(m); !strings.HasPrefix(got, "4 pull requests: 2 merged, 1 waiting on you, 1 left · $1.50 · 1h30m2s") {
		t.Fatalf("text %q", got)
	}
	m.Land = &core.LandCounts{Total: 1, Waiting: 1}
	if got := Text(m); !strings.HasPrefix(got, "1 pull request: 1 waiting on you · ") {
		t.Fatalf("text %q", got)
	}
	m.Land = &core.LandCounts{Total: 4, Merged: 3, Left: 1}
	if got := Text(m); !strings.HasPrefix(got, "4 of 4 packages done · ") {
		t.Fatalf("none waiting: %q", got)
	}
	if got := Text(msg); !strings.HasPrefix(got, "3 of 4 packages done · $1.50 · 1h30m2s") {
		t.Fatalf("plan run: %q", got)
	}
	if got := LandText(core.LandCounts{}); got != "no pull requests" {
		t.Fatalf("empty: %q", got)
	}
	if got := LandText(core.LandCounts{Total: 6, Merged: 1, Waiting: 3, Skipped: 1, Failed: 1}); got !=
		"6 pull requests: 1 merged, 3 waiting on you, 1 skipped, 1 failed" {
		t.Fatalf("counts: %q", got)
	}
}
