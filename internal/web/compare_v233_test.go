package web

import (
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// TestCompareCountsJoins: the session time of a graph run includes its join sessions (v2.33).
func TestCompareCountsJoins(t *testing.T) {
	t.Parallel()
	f := setup(t)
	join := core.JoinPkg(1)
	evs := append(session("1.1", 60000, 3, core.Usage{}, core.PkgDone),
		ev(core.EvJoinStarted, 1, join, core.JoinStartedData{K: 1, Why: core.JoinCheck}))
	evs = append(evs, session(join, 30000, 2, core.Usage{}, "")...)
	r := f.planRun(t, "g1", "docs/g1", nil, []core.PackageID{"1.1"}, evs...)
	var j CompareJSON
	f.api(t, "/api/compare?a="+r.ID(), &j)
	if j.A == nil || j.A.SessionMS != 90000 {
		t.Fatalf("side a %+v, want 90 s of sessions", j.A)
	}
}
