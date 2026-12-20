package queue

import (
	"math"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
)

func enqClass(t *testing.T, q *Queue, pkg, class string, est int64) string {
	t.Helper()
	id, err := q.Enqueue(core.LeaseRequest{RunID: "r1", Project: "proj", Pkg: core.PackageID(pkg), Kind: core.KindPackage,
		Estimate: est, Class: class})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestLeaseCarriesClass(t *testing.T) {
	e := newEnv(t, 64*G, 64*G)
	q := e.open(t, 100)
	enqClass(t, q, "1.1", core.ClassBare, 2*G)
	leases, err := q.Snapshot()
	if err != nil || len(leases) != 1 || leases[0].Class != core.ClassBare {
		t.Fatalf("leases %+v, err %v", leases, err)
	}
}

func TestEstimateLearnedPerClass(t *testing.T) {
	e := newEnv(t, 64*G, 64*G)
	e.cfg.BareEstimate = 3 * G
	q := e.open(t, 100)

	// Before anything is learned: bare starts at memory.bare_estimate, every other class at the default.
	if got := q.Estimate("proj", core.KindPackage, core.ClassBare, 0); got != 3*G {
		t.Fatalf("unlearned bare = %s, want 3G", config.FormatSize(got))
	}
	if got := q.Estimate("proj", core.KindPackage, "svc:db", 0); got != 6*G {
		t.Fatalf("unlearned svc:db = %s, want the 6G default", config.FormatSize(got))
	}
	// The plan's # mem: still wins.
	if got := q.Estimate("proj", core.KindPackage, core.ClassBare, 5*G); got != 5*G {
		t.Fatalf("plan-fixed bare = %s", config.FormatSize(got))
	}

	// A stack peak of 10G, then a bare peak of 2.5G: the bare peak does not lower the stack estimate.
	if err := q.Release(enqClass(t, q, "1.1", core.ClassStack, 6*G), 10*G); err != nil {
		t.Fatal(err)
	}
	stack := q.Estimate("proj", core.KindPackage, core.ClassStack, 0)
	if err := q.Release(enqClass(t, q, "1.2", core.ClassBare, 3*G), 5*G/2); err != nil {
		t.Fatal(err)
	}
	if got := q.Estimate("proj", core.KindPackage, core.ClassStack, 0); got != stack {
		t.Fatalf("stack estimate %s after a bare peak, was %s", config.FormatSize(got), config.FormatSize(stack))
	}
	if got := q.Estimate("proj", core.KindPackage, "", 0); got != stack {
		t.Fatalf("class \"\" is not read as stack: %s", config.FormatSize(got))
	}
	wantBare := int64(math.Ceil(LearnFactor * float64(5*G/2)))
	if got := q.Estimate("proj", core.KindPackage, core.ClassBare, 0); got != wantBare {
		t.Fatalf("learned bare = %d, want %d", got, wantBare)
	}
	if got := q.Estimate("proj", core.KindPackage, "svc:db", 0); got != 6*G {
		t.Fatalf("svc:db learned from another class: %s", config.FormatSize(got))
	}

	// The rows name the class; the stack row keeps the key of every peak before v1.4.
	st := readFile(t, e.home)
	if len(st.Peaks["proj/package"]) != 1 || len(st.Peaks["proj/package#bare"]) != 1 {
		t.Fatalf("peaks %v", st.Peaks)
	}
	rows, err := q.Estimates()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Class != core.ClassBare || rows[1].Class != core.ClassStack ||
		rows[0].Estimate != wantBare || rows[1].Estimate != stack || rows[0].Source != core.EstimateLearned {
		t.Fatalf("rows %+v", rows)
	}
}

func TestEstimatesRowOfUnlearnedBareLease(t *testing.T) {
	e := newEnv(t, 64*G, 64*G)
	q := e.open(t, 100)
	enqClass(t, q, "1.1", core.ClassBare, 2*G)
	rows, err := q.Estimates()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Class != core.ClassBare || rows[0].Estimate != BareEstimate || rows[0].Source != core.EstimateDefault {
		t.Fatalf("rows %+v", rows)
	}
}
