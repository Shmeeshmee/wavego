package report_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/queue"
	"github.com/Shmeeshmee/wavego/internal/report"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

func sharedView(t *testing.T, finish bool) *report.View {
	t.Helper()
	home := t.TempDir()
	id := storetest.SeedShared(t, home, finish)
	st, err := store.OpenWith(home, store.Options{Clock: core.NewFakeClock(now), NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	r, err := st.OpenRun(id)
	if err != nil {
		t.Fatal(err)
	}
	v, err := report.Load(r)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// v2.35 SPEC H5: the status and the run report of a run whose packages share services.
func TestSharedGolden(t *testing.T) {
	at := storetest.Start.Add(18 * time.Minute)
	for name, finish := range map[string]bool{"running": false, "finished": true} {
		t.Run(name, func(t *testing.T) {
			v := sharedView(t, finish)
			var status bytes.Buffer
			if err := v.WriteStatus(&status, at); err != nil {
				t.Fatal(err)
			}
			golden(t, "shared-status-"+name, status.String())
			golden(t, "shared-report-"+name, strings.ReplaceAll(v.Markdown(at), v.Dir, "RUNDIR"))
			b, err := report.JSON(v.Doc(at).Shared)
			if err != nil {
				t.Fatal(err)
			}
			golden(t, "shared-doc-"+name, string(b))
		})
	}
}

// A run without shared services says nothing of them, also when its packages have containers of their own.
func TestNoSharedText(t *testing.T) {
	f := setup(t)
	for name, v := range map[string]*report.View{"plain": f.view(t, f.finished), "containers": containersView(t, true)} {
		var status bytes.Buffer
		if err := v.WriteStatus(&status, now); err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(v.Doc(now))
		if err != nil {
			t.Fatal(err)
		}
		for what, s := range map[string]string{"status": status.String(), "report": v.Markdown(now), "json": string(b)} {
			if s = strings.ToLower(s); strings.Contains(s, "shared services") || strings.Contains(s, "shared_services") {
				t.Errorf("%s: the %s speaks of shared services:\n%s", name, what, s)
			}
		}
	}
}

func TestSharedText(t *testing.T) {
	at := storetest.Start
	db := []string{"cache", "db"}
	for want, c := range map[string]struct {
		status string
		sh     core.SharedState
		total  time.Duration
	}{
		"":                                   {status: core.RunRunning},
		"cache, db up for 2m00s":             {core.RunRunning, core.SharedState{State: core.SharedUp, Services: db, Since: at.Add(-2 * time.Minute)}, 0},
		"cache, db stopped, 1 database made": {core.RunDraining, core.SharedState{State: core.SharedStopped, Services: db, Databases: 1}, time.Hour},
		"failed to start":                    {core.RunRunning, core.SharedState{State: core.SharedFailed}, 0},
		"cache, db not started yet, 2 databases made":   {core.RunRunning, core.SharedState{Services: db, Databases: 2}, 0},
		"cache, db were up for 1h00m, 2 databases made": {core.RunStopped, core.SharedState{State: core.SharedUp, Services: db, Databases: 2}, time.Hour},
		"cache, db, 3 databases made":                   {core.RunFinished, core.SharedState{State: core.SharedStopped, Services: db, Databases: 3}, 0},
	} {
		if got := report.SharedText(core.RunState{Status: c.status, Shared: c.sh}, c.total, at, report.Dur); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

// A run's lease for its shared services has no package, or the run's state file names it; the packages that share
// are those of the plan that may use one of the services and do not have it as their own.
// The lease as a check asks for it: with queue.SharedPkg, also before the run folder names it.
func TestSharedLeaseByItsPackage(t *testing.T) {
	l := core.Lease{ID: "L1", LeaseRequest: core.LeaseRequest{RunID: "r1", Kind: core.KindContainers, Pkg: queue.SharedPkg, Class: "svc:db"}}
	if got := report.SharedLeaseText(l, ""); got != "shared by the packages of r1" {
		t.Errorf("got %q", got)
	}
}

func TestSharedLeaseText(t *testing.T) {
	v := sharedView(t, false)
	if err := os.Mkdir(filepath.Join(v.Dir, "shared"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(v.Dir, "shared", "state.json"), []byte(`{"state":"up","lease":"L7","ports":{"db:5432":40001}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	unset := t.TempDir()
	if err := os.WriteFile(filepath.Join(unset, "run.json"), []byte(`{"plan":{"Packages":[{"ID":"1.1"}]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	lease := func(id, run, pkg, class string) core.Lease {
		return core.Lease{ID: id, LeaseRequest: core.LeaseRequest{RunID: run, Pkg: core.PackageID(pkg), Kind: core.KindContainers, Class: class}}
	}
	session := lease("L1", "r1", "", core.ClassBare)
	session.Kind = core.KindTriage
	for name, c := range map[string]struct {
		l         core.Lease
		dir, want string
	}{
		"no package":      {lease("L1", "r1", "", "svc:cache,db"), v.Dir, "shared by 2 packages of r1"},
		"in the state":    {lease("L7", "r1", "1.1", "svc:db"), v.Dir, "shared by 2 packages of r1"},
		"only for all":    {lease("L1", "r1", "", "svc:other"), v.Dir, "shared by 1 package of r1"},
		"a package's own": {lease("L8", "r1", "1.3", "svc:db"), v.Dir, ""},
		"no plan":         {lease("L1", "r1", "", "svc:db"), "", "shared by the packages of r1"},
		"no services set": {lease("L1", "r1", "", "svc:db"), unset, "shared by 1 package of r1"},
		"outside a run":   {lease("L1", "", "", "svc:db"), "", ""},
		"a session":       {session, v.Dir, ""},
	} {
		if got := report.SharedLeaseText(c.l, c.dir); got != c.want {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
}
