package core

import (
	"slices"
	"testing"
	"time"
)

func init() { v12Events[EvShared] = true } // covered here, not in the full run of fold_test.go

func TestSharedEvent(t *testing.T) {
	if n := len(slices.DeleteFunc(slices.Clone(EventTypes), func(e string) bool { return e != EvShared })); n != 1 || EvShared != "shared" {
		t.Fatalf("%s listed %d times in EventTypes", EvShared, n)
	}
	for _, c := range []struct {
		d    SharedData
		want string
	}{
		{SharedData{State: SharedUp, Services: []string{"db"}, Project: "wavego-example-app-x1", TookMS: 1500},
			`{"state":"up","services":["db"],"project":"wavego-example-app-x1","took_ms":1500}`},
		{SharedData{State: SharedCreated, Package: "1.1", TookMS: 20}, `{"state":"created","package":"1.1","took_ms":20}`},
		{SharedData{State: SharedDropped, Package: "1.1"}, `{"state":"dropped","package":"1.1"}`},
		{SharedData{State: SharedStopped}, `{"state":"stopped"}`},
		{SharedData{State: SharedFailed, Why: "no room"}, `{"state":"failed","why":"no room"}`},
	} {
		if got := string(NewEvent(EvShared, c.d).Data); got != c.want {
			t.Errorf("%s, want %s", got, c.want)
		}
	}
}

func TestFoldShared(t *testing.T) {
	events := []Event{started()}
	if s := Fold(events).Shared; s.State != "" || s.Services != nil || s.Databases != 0 || !s.Since.IsZero() {
		t.Fatalf("a run without shared services: %+v", s)
	}
	step := func(e Event, state string, since, databases int) {
		t.Helper()
		events = append(events, e)
		s := Fold(events).Shared
		at := time.Time{}
		if since > 0 {
			at = t0.Add(time.Duration(since) * time.Second)
		}
		if s.State != state || !s.Since.Equal(at) || s.Databases != databases || !slices.Equal(s.Services, []string{"cache", "db"}) {
			t.Fatalf("after %s %s: %+v, want %q since %d s, %d databases", e.Type, e.Data, s, state, since, databases)
		}
	}
	step(ev(3, EvShared, 0, "", SharedData{State: SharedUp, Services: []string{"cache", "db"}}), SharedUp, 3, 0)
	step(ev(4, EvShared, 0, "", SharedData{State: SharedCreated, Package: "1.1"}), SharedUp, 3, 1)
	step(ev(5, EvShared, 0, "", SharedData{State: SharedCreated, Package: "1.2"}), SharedUp, 3, 2)
	step(ev(6, EvShared, 0, "", SharedData{State: SharedDropped, Package: "1.1"}), SharedUp, 3, 2)
	// One package's failing create leaves the services up.
	step(ev(7, EvShared, 0, "", SharedData{State: SharedFailed, Package: "1.3", Why: "exit 1"}), SharedUp, 3, 2)
	step(ev(8, EvShared, 0, "", nil), SharedUp, 3, 2)
	step(ev(9, EvShared, 0, "", SharedData{State: SharedStopped}), SharedStopped, 9, 2)
	step(ev(10, EvShared, 0, "", SharedData{State: SharedFailed, Why: "db (unhealthy)"}), SharedFailed, 10, 2)
	step(ev(11, EvShared, 0, "", SharedData{State: SharedUp}), SharedUp, 11, 2)
	// A resumed run starts them again.
	again := started()
	again.Time = t0.Add(20 * time.Second)
	step(again, "", 0, 2)
	step(ev(21, EvShared, 0, "", SharedData{State: SharedUp}), SharedUp, 21, 2)
}

func TestServiceClassOwn(t *testing.T) {
	for want, services := range map[string][]string{
		"svc:db":       {"own:db"},
		"svc:cache,db": {"own:db", "cache", "db"},
		ClassStack:     {"all", "own:db"},
	} {
		if got := ServiceClass(services, true); got != want {
			t.Errorf("ServiceClass(%q) = %q, want %q", services, got, want)
		}
	}
	if s, own := OwnService("own:db"); s != "db" || !own {
		t.Errorf("own:db: %q %v", s, own)
	}
	if s, own := OwnService("db"); s != "db" || own {
		t.Errorf("db: %q %v", s, own)
	}
}
