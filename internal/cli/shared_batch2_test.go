package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/dockerx"
	"github.com/Shmeeshmee/wavego/internal/queue"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

func TestWatchNamesTheSharedServices(t *testing.T) {
	for _, pkg := range []core.PackageID{"", queue.SharedPkg} {
		l := core.Lease{LeaseRequest: core.LeaseRequest{RunID: "r1", Project: "example-app", Pkg: pkg, Kind: core.KindContainers}}
		got := strings.Join(queueLines(watchQueueState{Waiting: []core.Lease{l}}, watchNow, 200, false), "\n")
		if !strings.Contains(got, "example-app shared services of run r1: waits its turn") {
			t.Errorf("%q: %s", pkg, got)
		}
	}
}

// gc removes the shared services of a run that ended without removing them.
func TestGCSharedServices(t *testing.T) {
	home := t.TempDir()
	id := storetest.SeedShared(t, home, true)
	st, err := store.OpenWith(home, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	run, err := st.OpenRun(id)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	put(t, filepath.Join(run.Dir(), "shared", "state.json"), `{"state":"up"}`, 0o644)
	r := &core.FakeRunner{}
	old := checkDocker
	checkDocker = func() core.Docker {
		return dockerx.NewWith(r, func(n string) (string, error) { return "/usr/bin/" + n, nil })
	}
	t.Cleanup(func() { checkDocker = old })

	out, errOut, code := gcRun(t, home, "--dry-run")
	if code != 0 || !strings.Contains(out, "would remove the shared services of run "+id) || len(r.Lines()) != 0 {
		t.Fatalf("exit %d, %s%s, calls %v", code, out, errOut, r.Lines())
	}
	out, errOut, code = gcRun(t, home)
	if code != 0 || !strings.Contains(out, "removed the shared services of run "+id) || errOut != "" {
		t.Fatalf("exit %d, %s%s", code, out, errOut)
	}
	if out, _, _ = gcRun(t, home); strings.Contains(out, "shared services") {
		t.Fatalf("a second time: %s", out)
	}
}
