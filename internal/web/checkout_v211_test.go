package web

import (
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// TestRunPageShowsRunCheckout: the run page names the folder the run works in, its own run checkout or the
// main checkout (shared), and a run without run.checkout (before v2.11) reads as the main checkout, shared
// (v2.11 SPEC R1).
func TestRunPageShowsRunCheckout(t *testing.T) {
	t.Parallel()
	f := setup(t)
	started := func(prefix string) core.Event {
		return ev(core.EvRunStarted, 0, "", core.RunStartedData{Project: storetest.ProjectA, Repo: storetest.RepoA,
			Plan: "docs/" + prefix, Prefix: prefix, Feature: "feat/" + prefix, PR: core.PRNone, Max: 1,
			Batches: [][]core.PackageID{{"1.1"}}})
	}
	own := storetest.RepoA + "-c1-run"
	cases := []struct {
		name   string
		evs    []core.Event
		path   string
		shared bool
		text   string
	}{
		{"c1", []core.Event{started("c1"), ev(core.EvRunCheckout, 0, "", core.RunCheckoutData{Path: own, Created: true})},
			own, false, "(run checkout)"},
		{"c2", []core.Event{started("c2"), ev(core.EvRunCheckout, 0, "", core.RunCheckoutData{Path: storetest.RepoA, Shared: true})},
			storetest.RepoA, true, "(your folder, shared)"},
		{"c3", []core.Event{started("c3")}, storetest.RepoA, true, "(your folder, shared)"},
	}
	for _, c := range cases {
		r := f.newRun(t, c.name, c.evs...)
		var p RunPage
		f.api(t, "/api/runs/"+r.ID(), &p)
		if p.Checkout.Path != c.path || p.Checkout.Shared != c.shared {
			t.Errorf("%s: checkout %+v, want %s shared %t", c.name, p.Checkout, c.path, c.shared)
		}
		body := f.page(t, "/runs/"+r.ID(), `works in <code class="checkout"`, ">"+c.path+"</code>", c.text)
		if c.shared && strings.Contains(body, "(run checkout)") {
			t.Errorf("%s: a shared checkout reads as the run's own", c.name)
		}
	}
}
