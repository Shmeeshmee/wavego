package queue

import (
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/config"
)

// A changed max_sessions applies from the next decision: a lease that waited for it is admitted.
func TestSetMemoryMaxSessionsNextDecision(t *testing.T) {
	e := newEnv(t, 48*G, 64*G)
	e.cfg.MaxSessions = 1
	q := e.open(t, 100)
	a := enq(t, q, "r1", "1.1", 2*G, 0)
	b := enq(t, q, "r1", "1.2", 2*G, 0)
	if ok, _, _ := q.TryAdmit(a); !ok {
		t.Fatal("the first lease was not admitted")
	}
	if ok, why, _ := q.TryAdmit(b); ok || !strings.HasPrefix(why, "max_sessions") {
		t.Fatalf("second lease: %v %q", ok, why)
	}
	m := e.cfg
	m.MaxSessions = 2
	q.SetMemory(m)
	if ok, why, _ := q.TryAdmit(b); !ok {
		t.Fatalf("after SetMemory the second lease waits: %q", why)
	}
}

// A changed reserve applies from the next decision, in both directions, and the default estimate too.
func TestSetMemoryReserveAndEstimate(t *testing.T) {
	e := newEnv(t, 10*G, 64*G)
	q := e.open(t, 100)
	a := enq(t, q, "r1", "1.1", 6*G, 0)
	if ok, why, _ := q.TryAdmit(a); ok || !strings.HasPrefix(why, "memory") {
		t.Fatalf("with a 6 GB reserve: %v %q", ok, why)
	}
	q.SetMemory(config.Memory{Reserve: 2 * G, DefaultEstimate: 3 * G, MaxSessions: 4})
	if ok, why, _ := q.TryAdmit(a); !ok {
		t.Fatalf("with a 2 GB reserve: %q", why)
	}
	if got := q.Estimate("p", "package", "", 0); got != 3*G {
		t.Errorf("estimate %d, want the new default of 3 GB", got)
	}
}
