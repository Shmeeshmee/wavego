package sched

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// The checks of a session read the plan's own: in WAVEGO_SERVICES.
func TestServicesWords(t *testing.T) {
	for _, c := range []struct{ names, want string }{
		{"none", "none"}, {"db cache", "cache,db"}, {"own:db cache", "cache,own:db"}, {"db own:db", "own:db"},
		{"all", "all"}, {"all own:db own:cache own:db", "all,own:cache,own:db"},
	} {
		names := strings.Fields(c.names)
		if got := (services{names: names, set: true, stack: core.ServiceClass(names, true)}).words(); got != c.want {
			t.Errorf("%s: %q, want %q", c.names, got, c.want)
		}
	}
	if got := (services{stack: core.ServiceClass(nil, false)}).words(); got != "all" {
		t.Errorf("without the setting: %q", got)
	}
}

// The brief of a real run says what is shared.
func TestSharedInTheBrief(t *testing.T) {
	w, _, _ := sharedWorld(t, nil, "1.1")
	w.launc.gate = false
	if err := w.wait(w.start(w.opts())); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(w.store.only(t).PkgDir("1.1"), "brief.md"))
	if err != nil || !strings.Contains(string(b), "Shared services (`db`)") || !strings.Contains(string(b), "`DATABASE_URL`") {
		t.Fatalf("%v\n%s", err, b)
	}
}

// Without the main checkout the shared services have no name: nothing is removed. That the main checkout's own
// compose project is never removed is shared's TestRemoveServerRefusesCheckouts.
func TestRemoveSharedRefusesTheMainCheckout(t *testing.T) {
	w := newWorld(t, "1.1")
	run := killedRun(t, w)
	if err := removeShared(w.dock, run, prefix, ""); err == nil || w.gone() != "" || !sharedLeft(run) {
		t.Fatalf("%v, removed %q", err, w.gone())
	}
}

// What a package had on an earlier start of the services is gone with it: there is nothing to drop.
func TestSharedDropOnlyOfThisStart(t *testing.T) {
	w, q, dropped := sharedWorld(t, nil, "1.1")
	w.launc.gate = false
	w.launc.scripts["1.1"] = func(sp core.SessionSpec) core.SessionResult {
		w.use(q, "1.1")
		run := w.store.only(t)
		writeFile(t, filepath.Join(run.Dir(), sharedDir, sharedStateFile), `{"state":"up","start":"b"}`)
		writeFile(t, filepath.Join(run.PkgDir("1.1"), sharedNoteFile), `{"made":true,"start":"a"}`)
		writeReport(sp, "STATUS: done")
		return core.SessionResult{}
	}
	if _, err := Run(context.Background(), w.deps(), w.opts()); err != nil {
		t.Fatal(err)
	}
	if dropped() != "" || strings.Contains(w.sharedEvents(), "dropped") || w.gone() != w.sharedProj() {
		t.Fatalf("dropped %q, events %q, removed %q", dropped(), w.sharedEvents(), w.gone())
	}
}
