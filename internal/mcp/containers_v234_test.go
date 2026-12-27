package mcp

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// v2.34 SPEC C6: wave_queue keeps the sessions apart from the containers, whose totals are the machine's and whose
// list is that of the allowed repositories; without containers it has no such field.
func TestQueueContainers(t *testing.T) {
	e := setup(t, 0)
	if out, _ := e.call(ToolQueue, nil); strings.Contains(out, "containers") {
		t.Errorf("containers in a queue without any: %s", out)
	}
	run := e.ids[3]
	at := storetest.Start
	lease := func(run, pkg, class, state string, est int64) core.Lease {
		l := core.Lease{ID: "c" + pkg, LeaseRequest: core.LeaseRequest{RunID: run, Project: storetest.ProjectB, Pkg: core.PackageID(pkg),
			Kind: core.KindContainers, Class: class, Estimate: est}, State: state, EnqueuedAt: at}
		if state == "running" {
			l.StartedAt = at.Add(time.Minute)
		}
		return l
	}
	idle := lease(run, "3.1", "svc:cache,db", "running", 2<<30)
	idle.Idle = at.Add(2 * time.Minute)
	waits := lease(run, "3.2", core.ClassStack, "queued", 6<<30)
	waits.Reason = "memory"
	e.queue.leases = append([]core.Lease{idle, lease("other-20261101-000000", "9.8", "svc:db", "running", 3<<30),
		lease("other-20261101-000000", "9.9", "svc:db", "queued", 2<<30), waits}, e.queue.leases...)
	out, isErr := e.call(ToolQueue, nil)
	if isErr {
		t.Fatal(out)
	}
	var got queueOut
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	want := &containersOut{Stacks: 2, GB: 5, Waiting: 2, List: []stackOut{
		{Run: run, Pkg: "3.1", Project: storetest.ProjectB, Services: "cache, db", State: "idle", EstimateGB: 2,
			Since: "2026-11-23T09:01:00Z", IdleSince: "2026-11-23T09:02:00Z"},
		{Place: 2, Run: run, Pkg: "3.2", Project: storetest.ProjectB, Services: "all", State: "waiting", EstimateGB: 6,
			Since: "2026-11-23T09:00:00Z", Reason: "memory"}}}
	if !reflect.DeepEqual(got.Containers, want) {
		t.Errorf("containers %+v\nwant %+v", got.Containers, want)
	}
	if len(got.Running) != 1 || len(got.Waiting) != 1 || got.Waiting[0].Pos != 2 || got.OtherWaiting != 1 || got.OtherRunning != 0 {
		t.Errorf("the sessions changed with the containers: %s", out)
	}
	s := server{d: Deps{OpenQueue: func() (core.Queue, error) { return e.queue, nil }}}
	if pos := s.queuePositions(); pos[run+"/3.2"] != 2 || pos[stackKey(run, "3.2")] != 2 {
		t.Errorf("positions %v", pos)
	}
}

// wave_status says of a running package that it waits for containers and its place, and keeps the waits of an ended one.
func TestStatusContainers(t *testing.T) {
	home := t.TempDir()
	id := storetest.SeedContainers(t, home, false)
	st, err := store.OpenWith(home, store.Options{Clock: core.NewFakeClock(storetest.Start), NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, err := st.OpenRun(id)
	if err != nil {
		t.Fatal(err)
	}
	s, err := r.State()
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		text   string
		place  int
		waited int64
	}
	got := map[string]row{}
	for _, p := range statusOut(s, map[string]int{stackKey(id, "1.3"): 2}, storetest.Start.Add(18*time.Minute)).Batches[0].Packages {
		got[p.ID] = row{p.Containers, p.ContainersPlace, p.ContainersWaitedMS}
	}
	want := map[string]row{"1.1": {"", 0, 120000}, "1.2": {"containers idle (all) for 4m00s", 0, 30000},
		"1.3": {"waits for containers (db) for 2m00s", 2, 0}, "1.4": {}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}
