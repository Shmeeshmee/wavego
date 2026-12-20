package cli

import (
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// stopRun makes a run in a temporary WAVEGO_HOME whose run.started names pid.
func stopRun(t *testing.T, pid int) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("WAVEGO_HOME", home)
	st, err := store.OpenWith(home, store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	run, err := st.CreateRun(core.RunMeta{Repo: t.TempDir(), Prefix: "st"})
	if err != nil {
		t.Fatal(err)
	}
	if err := run.Emit(core.NewEvent(core.EvRunStarted, core.RunStartedData{ID: run.ID(), Prefix: "st", PID: pid})); err != nil {
		t.Fatal(err)
	}
	return run.ID()
}

func TestStopSignalsTheSupervisor(t *testing.T) {
	var got []syscall.Signal
	old := signalRun
	signalRun = func(pid int, sig syscall.Signal) error {
		if pid != os.Getpid() {
			t.Errorf("pid %d", pid)
		}
		got = append(got, sig)
		return nil
	}
	t.Cleanup(func() { signalRun = old })
	id := stopRun(t, os.Getpid())
	for _, args := range [][]string{{"stop", id}, {"stop", id, "--now"}} {
		var o, e strings.Builder
		if code := Main("test", args, &o, &e); code != 0 {
			t.Fatalf("%v: exit %d: %s", args, code, e.String())
		}
	}
	if len(got) != 2 || got[0] != syscall.SIGUSR1 || got[1] != syscall.SIGUSR2 {
		t.Errorf("signals %v", got)
	}
}

func TestStopRefusesAGoneSupervisor(t *testing.T) {
	old := signalRun
	signalRun = func(int, syscall.Signal) error { t.Error("signalled"); return nil }
	t.Cleanup(func() { signalRun = old })
	id := stopRun(t, 0)
	var o, e strings.Builder
	if code := Main("test", []string{"stop", id}, &o, &e); code != core.ExitUsage || !strings.Contains(e.String(), "wavego resume "+id) {
		t.Errorf("exit %d: %s", code, e.String())
	}
}

// TestStopCancelsAWaitingRun: stop on a run that waits for another cancels it; nothing is signalled.
func TestStopCancelsAWaitingRun(t *testing.T) {
	old := signalRun
	signalRun = func(int, syscall.Signal) error { t.Error("signalled"); return nil }
	t.Cleanup(func() { signalRun = old })
	home := t.TempDir()
	t.Setenv("WAVEGO_HOME", home)
	st, err := store.OpenWith(home, store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	run, err := st.CreateRun(core.RunMeta{Repo: t.TempDir(), Prefix: "wt"})
	if err != nil {
		t.Fatal(err)
	}
	_ = run.Emit(core.NewEvent(core.EvRunWaiting, core.RunWaitingData{After: "pa-20261204-100000", Branch: "feat/demo"}))
	st.Close()
	var o, e strings.Builder
	if code := Main("test", []string{"stop", run.ID()}, &o, &e); code != 0 || !strings.Contains(o.String(), "cancelled") {
		t.Fatalf("exit %d: %s %s", code, o.String(), e.String())
	}
	st, err = store.OpenWith(home, store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, _ := st.OpenRun(run.ID())
	if s, _ := r.State(); s.Status != core.RunCancelled || !strings.Contains(s.Reason, "wavego stop") {
		t.Errorf("state %s: %q", s.Status, s.Reason)
	}
}
