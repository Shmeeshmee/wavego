package mcp

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// v2.35 SPEC H5: wave_queue names who shares the containers; a package's own stack has no such field.
func TestQueueShared(t *testing.T) {
	e := setup(t, 0)
	run := e.ids[3]
	lease := func(id, pkg string) core.Lease {
		return core.Lease{ID: id, State: "running", StartedAt: storetest.Start, LeaseRequest: core.LeaseRequest{RunID: run,
			Project: storetest.ProjectB, Pkg: core.PackageID(pkg), Kind: core.KindContainers, Class: "svc:db", Estimate: 2 << 30}}
	}
	e.queue.leases = append([]core.Lease{lease("c1", "3.1")}, e.queue.leases...)
	if out, _ := e.call(ToolQueue, nil); strings.Contains(out, "shared") {
		t.Errorf("shared services in a queue without any: %s", out)
	}
	e.queue.leases = append([]core.Lease{lease("c2", "")}, e.queue.leases...)
	out, isErr := e.call(ToolQueue, nil)
	var got queueOut
	if err := json.Unmarshal([]byte(out), &got); isErr || err != nil {
		t.Fatal(err, out)
	}
	l := got.Containers.List
	if len(l) != 2 || !strings.HasPrefix(l[0].Shared, "shared by ") || !strings.HasSuffix(l[0].Shared, " of "+run) || l[0].State != "up" ||
		l[1].Shared != "" || l[1].State != "testing" {
		t.Errorf("containers %+v", l)
	}
}

// wave_status says what a run's shared services do; a run without any has no such field.
func TestStatusShared(t *testing.T) {
	home := t.TempDir()
	want := map[string]string{storetest.SeedShared(t, home, false): "cache, db up for 16m00s, 3 databases made",
		storetest.SeedContainers(t, home, false): ""}
	st, err := store.OpenWith(home, store.Options{Clock: core.NewFakeClock(storetest.Start), NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for id, text := range want {
		r, err := st.OpenRun(id)
		if err != nil {
			t.Fatal(err)
		}
		s, err := r.State()
		if err != nil {
			t.Fatal(err)
		}
		o := statusOut(s, nil, storetest.Start.Add(18*time.Minute))
		b, _ := json.Marshal(o)
		if o.Shared != text || strings.Contains(string(b), "shared_services") != (text != "") {
			t.Errorf("%s: got %q, want %q", id, o.Shared, text)
		}
	}
}
