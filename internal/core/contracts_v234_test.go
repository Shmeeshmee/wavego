package core

import (
	"slices"
	"testing"
	"time"
)

func init() { v12Events[EvContainers] = true } // covered here, not in the full run of fold_test.go

func TestContainersEvent(t *testing.T) {
	if n := len(slices.DeleteFunc(slices.Clone(EventTypes), func(e string) bool { return e != EvContainers })); n != 1 || EvContainers != "containers" {
		t.Fatalf("%s listed %d times in EventTypes", EvContainers, n)
	}
	if KindContainers != "containers" {
		t.Fatal(KindContainers)
	}
	for _, c := range []struct {
		d    ContainersData
		want string
	}{
		{ContainersData{State: ContainersIdle}, `{"state":"idle"}`},
		{ContainersData{State: ContainersWaiting, Services: []string{"db"}, Place: 2}, `{"state":"waiting","services":["db"],"place":2}`},
		{ContainersData{State: ContainersUp, Lease: "l1", WaitedMS: 1500}, `{"state":"up","lease":"l1","waited_ms":1500}`},
		{ContainersData{State: ContainersStopped, Why: ContainersWhyWanted, Bytes: 9}, `{"state":"stopped","why":"wanted","bytes":9}`},
	} {
		if got := string(NewEvent(EvContainers, c.d).Data); got != c.want {
			t.Errorf("%s, want %s", got, c.want)
		}
	}
}

func TestFoldContainers(t *testing.T) {
	events := []Event{started(),
		ev(1, EvBatchStarted, 1, "", BatchStartedData{Packages: []PackageID{"1.1", "1.2"}, BaseHead: "a"}),
		ev(2, EvSessionStarted, 1, "1.1", SessionStartedData{Kind: KindPackage})}
	step := func(e Event, state string, since int, waited time.Duration) {
		t.Helper()
		events = append(events, e)
		s := Fold(events)
		c := s.Pkg("1.1").Containers
		at := time.Time{}
		if since > 0 {
			at = t0.Add(time.Duration(since) * time.Second)
		}
		if c.State != state || !c.Since.Equal(at) || c.Waited != waited {
			t.Fatalf("after %s: %+v, want %s since %d s, waited %s", e.Data, c, state, since, waited)
		}
		if state != "" && !slices.Equal(c.Services, []string{"cache", "db"}) {
			t.Fatalf("services %v", c.Services)
		}
		if o := s.Pkg("1.2").Containers; o.State != "" || o.Services != nil {
			t.Fatalf("another package's containers: %+v", o)
		}
	}
	svc := []string{"cache", "db"}
	step(ev(3, EvContainers, 1, "1.1", ContainersData{State: ContainersWaiting, Services: svc, Place: 2}), ContainersWaiting, 3, 0)
	// A new place in the queue is the same wait.
	step(ev(5, EvContainers, 1, "1.1", ContainersData{State: ContainersWaiting, Services: svc, Place: 1}), ContainersWaiting, 3, 0)
	step(ev(8, EvContainers, 1, "1.1", ContainersData{State: ContainersUp, Services: svc, Lease: "l1", WaitedMS: 5000}), ContainersUp, 8, 5*time.Second)
	step(ev(9, EvContainers, 1, "1.1", ContainersData{State: ContainersIdle}), ContainersIdle, 9, 5*time.Second)
	step(ev(10, EvContainers, 1, "1.1", ContainersData{State: ContainersStopped, Why: ContainersWhyIdle, Bytes: 1 << 30}), ContainersStopped, 10, 5*time.Second)
	step(ev(12, EvContainers, 1, "1.1", ContainersData{State: ContainersUp, WaitedMS: 2000}), ContainersUp, 12, 7*time.Second)
	step(ev(13, EvContainers, 1, "1.1", ContainersData{State: ContainersFailed, Why: "db (unhealthy)"}), ContainersFailed, 13, 7*time.Second)
	// Data without a state changes nothing.
	step(ev(14, EvContainers, 1, "1.1", nil), ContainersFailed, 13, 7*time.Second)
	// A package that ends while its check had given up its turn waits no more.
	step(ev(15, EvContainers, 1, "1.1", ContainersData{State: ContainersWaiting}), ContainersWaiting, 15, 7*time.Second)
	step(ev(16, EvPkgFinalized, 1, "1.1", PkgFinalizedData{Verdict: VerdictDone}), "", 0, 7*time.Second)
}
