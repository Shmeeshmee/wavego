package web

import (
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// TestChecksTableMemoryCap: a check killed at its memory cap shows "memory cap" in the checks table; the
// other checks do not.
func TestChecksTableMemoryCap(t *testing.T) {
	f := setup(t)
	id := f.ids[0]
	r, err := f.st.OpenRun(id)
	if err != nil {
		t.Fatal(err)
	}
	ev := core.NewEvent(core.EvCheckFinished, core.CheckFinishedData{Name: "go test ./big", OK: false, Exit: 137, DurationMS: 2000,
		Log: "checks/2-go-test-big.log", OOM: true, MemCap: 64 << 20})
	ev.Pkg = "1.1"
	if err := r.Emit(ev); err != nil {
		t.Fatal(err)
	}
	body := f.page(t, "/runs/"+id+"/1.1", "go test ./big")
	if n := strings.Count(body, "<strong>no</strong>: memory cap"); n != 1 {
		t.Errorf("%d checks with the memory cap, want 1", n)
	}
	var p PkgPage
	f.api(t, "/api/runs/"+id+"/1.1", &p)
	if len(p.Checks) != 3 || !p.Checks[2].OOM || p.Checks[0].OOM {
		t.Errorf("checks %+v", p.Checks)
	}
}
