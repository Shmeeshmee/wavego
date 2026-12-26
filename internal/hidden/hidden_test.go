package hidden

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

func load(t *testing.T, s Store) Set {
	t.Helper()
	set, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	return set
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestHideRestore(t *testing.T) {
	t.Parallel()
	s := Store{Home: filepath.Join(t.TempDir(), "home")}
	run := Item{Kind: Run, ID: "ab1-20261223-1"}
	plan := Item{Kind: Plan, Project: "example-app", ID: "v2.1"}
	if set := load(t, s); set.Has(run) || len(set.List()) != 0 {
		t.Fatal("a missing file is not an empty set")
	}
	must(t, s.Hide(t0, "page", Entry{Item: run, Title: "A list"}))
	must(t, s.Hide(t0.Add(time.Hour), "chat", Entry{Item: run, Title: "Other"}, Entry{Item: plan}))
	set := load(t, s)
	if at, ok := set.At(run); !ok || !at.Equal(t0) {
		t.Errorf("hidden again: at %v %v, want the first time", at, ok)
	}
	l := set.List()
	if len(l) != 2 || l[0].Item != plan || l[1].Title != "A list" || l[1].By != "page" || l[0].By != "chat" {
		t.Errorf("list %+v", l)
	}
	if set.Has(Item{Kind: Plan, Project: "other", ID: "v2.1"}) || set.Has(Item{Kind: Flow, ID: run.ID}) {
		t.Error("another project's plan or another kind is hidden too")
	}
	if !set.Has(Item{Kind: Run, Project: "example-app", ID: run.ID}) {
		t.Error("a run is not found when its project is given")
	}
	must(t, s.Restore(run, Item{Kind: Flow, ID: "never hidden"}))
	if set := load(t, s); set.Has(run) || !set.Has(plan) {
		t.Error("restore took off the wrong mark")
	}
	must(t, s.Hide(t0.Add(2*time.Hour), "page", Entry{Item: run}))
	if at, _ := load(t, s).At(run); !at.Equal(t0.Add(2 * time.Hour)) {
		t.Errorf("hidden after a restore: at %v", at)
	}
}

func TestHideRefusesABadItem(t *testing.T) {
	t.Parallel()
	s := Store{Home: t.TempDir()}
	for _, it := range []Item{{Kind: Run}, {Kind: "report", ID: "x"}, {Kind: Plan, ID: "v1"}, {Kind: Ticket, ID: "github:1"}} {
		if err := s.Hide(t0, "page", Entry{Item: Item{Kind: Run, ID: "good"}}, Entry{Item: it}); err == nil {
			t.Errorf("%+v was taken", it)
		}
	}
	if len(load(t, s).List()) != 0 {
		t.Error("a refused call wrote something")
	}
}

func TestZeroSet(t *testing.T) {
	t.Parallel()
	var set Set
	if _, ok := set.At(Item{Kind: Run, ID: "x"}); ok || set.Has(Item{}) || len(set.List()) != 0 {
		t.Error("the zero set holds something")
	}
}

func TestBrokenFile(t *testing.T) {
	t.Parallel()
	s := Store{Home: t.TempDir()}
	for i, name := range []string{"hidden.json.broken", "hidden.json.broken-2"} {
		bad := fmt.Sprintf(`[{"kind":"run" %d`, i)
		must(t, os.WriteFile(s.path(), []byte(bad), 0o644))
		if i == 0 {
			if len(load(t, s).List()) != 0 {
				t.Error("a broken file holds something")
			}
		} else {
			must(t, s.Hide(t0, "page", Entry{Item: Item{Kind: Run, ID: "r"}}))
		}
		if b, err := os.ReadFile(filepath.Join(s.Home, name)); err != nil || string(b) != bad {
			t.Errorf("%s: %q %v", name, b, err)
		}
	}
	if !load(t, s).Has(Item{Kind: Run, ID: "r"}) {
		t.Error("the hide on a broken file was lost")
	}
}

func TestTwoWriters(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	const writers, each = 4, 15
	var wg sync.WaitGroup
	errs := make(chan error, writers*each)
	for w := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s := Store{Home: home}
			for i := range each {
				errs <- s.Hide(t0, "page", Entry{Item: Item{Kind: Question, ID: fmt.Sprintf("%d-%d", w, i)}})
				if _, err := s.Load(); err != nil {
					errs <- err
				}
			}
		}()
	}
	go func() { wg.Wait(); close(errs) }()
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	if n := len(load(t, Store{Home: home}).List()); n != writers*each {
		t.Errorf("%d items, want %d", n, writers*each)
	}
	left, _ := filepath.Glob(filepath.Join(home, "*"))
	if s := strings.Join(left, " "); strings.Contains(s, ".tmp") || strings.Contains(s, ".broken") {
		t.Errorf("left over: %s", s)
	}
}
