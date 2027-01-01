package sched

import (
	"context"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// capKilled is a session that ended at its memory cap after n kills.
func capKilled(n int) func(core.SessionSpec) core.SessionResult {
	return func(core.SessionSpec) core.SessionResult {
		return core.SessionResult{Exit: -1, Signal: "SIGKILL", OOM: true, CapKills: n, KillCause: core.KillCap,
			Error: "killed by the memory cap of 8G: validate (pid 4231) had 7.9G"}
	}
}

// TestCapHitPeak: a session that hit its cap has a peak of at least the cap, on record, and the queue learns nothing
// from it, also when the session survived the kill.
func TestCapHitPeak(t *testing.T) {
	for _, survived := range []bool{false, true} {
		w := newWorld(t, "1.1")
		w.launc.scripts["1.1"] = func(s core.SessionSpec) core.SessionResult {
			if survived {
				writeReport(s, "STATUS: done")
				return core.SessionResult{CapKills: 1}
			}
			return capKilled(1)(s)
		}
		d := w.deps()
		d.Cfg.Memory.Cap = true
		_, _ = Run(context.Background(), d, w.opts())
		st, _ := w.store.only(t).State()
		p := st.Pkg("1.1")
		if p.Session.PeakBytes < 8<<30 || !p.Session.PeakCapped {
			t.Errorf("survived %v: peak %d, capped %v", survived, p.Session.PeakBytes, p.Session.PeakCapped)
		}
		if !survived && (p.Status != core.PkgFailed || p.Stage != core.StageOOM || !strings.Contains(p.Reason, "validate (pid 4231)")) {
			t.Errorf("package %+v", p)
		}
		if survived && p.Status != core.PkgDone {
			t.Errorf("a session that survived the kill ended as %s: %s", p.Status, p.Reason)
		}
		w.queue.mu.Lock()
		if got, learned := w.queue.peaks["lease-1"]; learned { // lease-2 is the integration, which hit no cap
			t.Errorf("survived %v: the queue learned %d from the package", survived, got)
		}
		w.queue.mu.Unlock()
	}
}

// TestUnknownKillIsNotTheCap: a SIGKILL nobody can explain is no memory failure.
func TestUnknownKillIsNotTheCap(t *testing.T) {
	w := newWorld(t, "1.1")
	w.launc.scripts["1.1"] = func(core.SessionSpec) core.SessionResult {
		return core.SessionResult{Exit: -1, Signal: "SIGKILL", KillCause: core.KillUnknown, Error: "killed by SIGKILL; the cause is not known"}
	}
	_ = w.wait(w.start(w.opts()))
	st, _ := w.store.only(t).State()
	if p := st.Pkg("1.1"); p.Stage != core.StageSession || !strings.Contains(p.Reason, "not known") {
		t.Errorf("package %+v", p)
	}
}

// TestResumeRaisesOneCap: --mem raises the cap and the estimate of its package for that resume, and is refused for a
// package the plan lacks and for a size that raises nothing.
func TestResumeRaisesOneCap(t *testing.T) {
	w := newWorld(t, "1.1 1.2")
	w.launc.scripts["1.1"] = capKilled(1)
	w.launc.scripts["1.2"] = capKilled(1)
	d := w.deps()
	d.Cfg.Memory.Cap = true
	_, _ = Run(context.Background(), d, w.opts())
	id := w.store.only(t).ID()
	for _, c := range []struct {
		caps map[core.PackageID]int64
		want string
	}{
		{map[core.PackageID]int64{"9.9": 16 << 30}, "9.9 is no package"},
		{map[core.PackageID]int64{"1.1": 8 << 30}, "8G for 1.1 is not above its memory cap of 8G"},
	} {
		if err := Resume(context.Background(), d, id, Options{MemCaps: c.caps}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: %v, want %q", c.caps, err, c.want)
		}
	}
	off := d
	off.Cfg.Memory.Cap = false
	if err := Resume(context.Background(), off, id, Options{MemCaps: map[core.PackageID]int64{"1.1": 18 << 30}}); err == nil || !strings.Contains(err.Error(), "memory.cap is off") {
		t.Errorf("caps off: %v", err)
	}
	w.launc.mu.Lock()
	w.launc.scripts, w.launc.specs = map[core.PackageID]func(core.SessionSpec) core.SessionResult{}, nil
	w.launc.mu.Unlock()
	w.queue.mu.Lock()
	w.queue.reqs = nil
	w.queue.mu.Unlock()
	if err := Resume(context.Background(), d, id, Options{MemCaps: map[core.PackageID]int64{"1.1": 18 << 30}}); err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, s := range w.launc.specs {
		if pkg, want := pkgOf(s), map[core.PackageID]int64{"1.1": 18 << 30, "1.2": 8 << 30}[pkgOf(s)]; want > 0 {
			if seen++; s.MemMax != want {
				t.Errorf("%s: cap %d, want %d", pkg, s.MemMax, want)
			}
		}
	}
	if seen != 2 {
		t.Errorf("%d sessions resumed, want 2", seen)
	}
	for _, q := range w.queue.reqs {
		if q.Pkg == "1.1" && q.Estimate != 12<<30 || q.Pkg == "1.2" && q.Estimate != 2<<30 {
			t.Errorf("%s: estimate %d", q.Pkg, q.Estimate)
		}
	}
}

// TestResumeCapAboveThePackagesOwn: a package whose estimate gives it more than 8G needs a --mem above that cap, and is
// told which it is; one the check lets through is the cap its session gets.
func TestResumeCapAboveThePackagesOwn(t *testing.T) {
	w := newWorld(t, "1.1")
	w.queue.estimate = func(string) int64 { return 10 << 30 }
	w.launc.scripts["1.1"] = capKilled(1)
	d := w.deps()
	d.Cfg.Memory.Cap = true
	_, _ = Run(context.Background(), d, w.opts())
	id := w.store.only(t).ID()
	resume := func(size int64) error {
		return Resume(context.Background(), d, id, Options{MemCaps: map[core.PackageID]int64{"1.1": size}})
	}
	for _, size := range []int64{9 << 30, 12 << 30, 15 << 30} {
		if err := resume(size); err == nil || !strings.Contains(err.Error(), "for 1.1 is not above its memory cap of 15G") {
			t.Errorf("%d: %v", size, err)
		}
	}
	w.launc.mu.Lock()
	w.launc.scripts, w.launc.specs = map[core.PackageID]func(core.SessionSpec) core.SessionResult{}, nil
	w.launc.mu.Unlock()
	if err := resume(16 << 30); err != nil {
		t.Fatal(err)
	}
	seen := false
	for _, s := range w.launc.specs {
		if pkgOf(s) == "1.1" {
			if seen = true; s.MemMax != 16<<30 {
				t.Errorf("cap %d, want 16G", s.MemMax)
			}
		}
	}
	if !seen {
		t.Error("1.1 was not resumed")
	}
}

// TestCheckpointStageOfKills: a kill for memory is checkpointed as oom; one nobody can explain only when the session
// had a cap, and never as oom.
func TestCheckpointStageOfKills(t *testing.T) {
	for _, c := range []struct {
		cause  string
		capped bool
		want   string
	}{
		{core.KillMachine, false, core.StageOOM},
		{core.KillOomd, true, core.StageOOM},
		{core.KillUnknown, true, core.StageSession},
		{core.KillUnknown, false, ""},
	} {
		if got := checkpointStage(sessionEnd{res: core.SessionResult{Signal: "SIGKILL", KillCause: c.cause}, capped: c.capped}); got != c.want {
			t.Errorf("%s, capped %v: %q, want %q", c.cause, c.capped, got, c.want)
		}
	}
}
