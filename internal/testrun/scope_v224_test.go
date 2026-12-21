package testrun

import (
	"context"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/session"
)

// estLeaser gives leases that know the queue's estimate, as queue.Leaser's do.
type estLeaser struct{ est int64 }

type estLease struct {
	fakeLease
	est int64
}

func (l *estLease) Estimate() int64 { return l.est }

func (f *estLeaser) Acquire(ctx context.Context, run, pkg, kind, class string) (core.SessionLease, error) {
	return &estLease{fakeLease: fakeLease{stopped: make(chan struct{})}, est: f.est}, nil
}

// TestSessionScope (v2.24 X3): every test session is started in a memory-capped scope named
// wavego-<run>-<area>, its cap made from the queue's estimate as a package session's; with memory.cap off it
// is given no cap.
func TestSessionScope(t *testing.T) {
	r := newRig(t)
	r.file.Areas = r.file.Areas[:2]
	r.launch.body = func(spec core.SessionSpec) core.SessionResult {
		writeFindings(t, spec, `[]`)
		return core.SessionResult{}
	}
	d := r.deps()
	d.Leaser = &estLeaser{est: 10 << 30}
	id, err := Start(context.Background(), d, Options{Where: WhereStaging, Commit: r.commits[2]})
	if err != nil {
		t.Fatalf("Start: %v\n%s", err, r.out)
	}
	if len(r.launch.specs) != 2 {
		t.Fatalf("%d sessions, want 2", len(r.launch.specs))
	}
	for _, s := range r.launch.specs {
		area := s.Name[len("wavego-test-"):]
		if want := "wavego-" + id + "-" + area + ".scope"; s.Scope != want {
			t.Errorf("%s: scope %q, want %q", s.Name, s.Scope, want)
		}
		if want := session.CapFor(10 << 30); s.MemMax != want {
			t.Errorf("%s: memory cap %d, want %d", s.Name, s.MemMax, want)
		}
		if s.Kind != core.KindTest {
			t.Errorf("%s: kind %q", s.Name, s.Kind)
		}
	}

	// No estimate (a leaser without one): the floor of the cap.
	r2 := newRig(t)
	r2.file.Areas = r2.file.Areas[:1]
	r2.launch.body = r.launch.body
	if _, err := Start(context.Background(), r2.deps(), Options{Where: WhereStaging, Commit: r2.commits[2]}); err != nil {
		t.Fatal(err)
	}
	if s := r2.launch.specs[0]; s.MemMax != session.CapFor(0) || s.Scope == "" {
		t.Errorf("without an estimate: cap %d scope %q", s.MemMax, s.Scope)
	}

	// memory.cap off: a scope name but no cap, so the launcher makes no scope.
	r3 := newRig(t)
	r3.file.Areas = r3.file.Areas[:1]
	r3.launch.body = r.launch.body
	d3 := r3.deps()
	d3.Cfg.Memory.Cap = false
	if _, err := Start(context.Background(), d3, Options{Where: WhereStaging, Commit: r3.commits[2]}); err != nil {
		t.Fatal(err)
	}
	if s := r3.launch.specs[0]; s.MemMax != 0 {
		t.Errorf("memory.cap off: cap %d", s.MemMax)
	}
}

func TestScopeName(t *testing.T) {
	if got := ScopeName("test-20261221-1", "a b/c"); got != "wavego-test-20261221-1-a_b_c.scope" {
		t.Errorf("ScopeName: %q", got)
	}
}
