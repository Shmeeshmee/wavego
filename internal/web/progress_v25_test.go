package web

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// TestPkgPageLastProgress shows the package view of a running package with its last progress, "last
// progress 2 min ago (CPU)", from the progress the supervisor keeps (v2.5 SPEC §2), and none for a package
// that is not running.
func TestPkgPageLastProgress(t *testing.T) {
	home := t.TempDir()
	ids := storetest.Seed(t, home)
	clk := core.NewFakeClock(storetest.Start.Add(9*24*time.Hour + time.Hour))
	st, err := store.OpenWith(home, store.Options{Clock: clk, NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	now := clk.Now()
	s, err := New(Options{Store: st, Queue: &fakeQueue{}, Clock: clk, Progress: func(run string) map[core.PackageID]core.Progress {
		if run != ids[3] {
			return nil
		}
		return map[core.PackageID]core.Progress{
			"3.1": {At: now.Add(-2 * time.Minute), Kind: core.ProgressCPU},
			"3.2": {At: now.Add(-time.Minute), Kind: core.ProgressFiles},
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	f := &fixture{ids: ids, st: st, srv: srv, clk: clk}

	f.page(t, "/runs/"+ids[3]+"/3.1", `<span class="progress">last progress 2 min ago (CPU)</span>`)
	if html := f.page(t, "/runs/"+ids[3]+"/3.2"); strings.Contains(html, "last progress") {
		t.Errorf("3.2 is not running, yet its page shows a last progress")
	}
	if _, _, body := f.get(t, "/api/runs/"+ids[3]+"/3.1"); !strings.Contains(body, `"progress":"last progress 2 min ago (CPU)"`) {
		t.Errorf("the JSON of 3.1 lacks its progress: %s", body)
	}
}

func TestProgressText(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		p    core.Progress
		want string
	}{
		{core.Progress{}, ""},
		{core.Progress{At: now.Add(-2*time.Minute - 59*time.Second), Kind: core.ProgressCPU}, "last progress 2 min ago (CPU)"},
		{core.Progress{At: now.Add(-5 * time.Second), Kind: core.ProgressOutput}, "last progress 5 s ago (output)"},
		{core.Progress{At: now.Add(-2 * time.Hour), Kind: core.ProgressCommit}, "last progress 2 h 0 min ago (commit)"},
	} {
		if got := progressText(c.p, now); got != c.want {
			t.Errorf("%+v: got %q, want %q", c.p, got, c.want)
		}
	}
}
