package web

import (
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// TestQueueTicketPlanLabel (v2.9 SPEC Q3): the Queue page shows a ticket's planning session as
// "ticket plan #<n>", running or waiting, without a link (there is no run page behind it); a triage
// session shows as before.
func TestQueueTicketPlanLabel(t *testing.T) {
	t.Parallel()
	f := setup(t)
	now := time.Now()
	f.q.leases = []core.Lease{
		{ID: "L1", State: "running", StartedAt: now, LeaseRequest: core.LeaseRequest{RunID: "issue-12", Project: "demo",
			Pkg: core.TicketPlanPkg(12), Kind: core.KindTicketPlan, Estimate: 1 << 30}},
		{ID: "L2", State: "running", StartedAt: now, LeaseRequest: core.LeaseRequest{RunID: "wgo1-r1", Project: "demo",
			Pkg: core.PackageID(core.KindTriage), Kind: core.KindTriage, Estimate: 1 << 30}},
		{ID: "L3", State: "queued", EnqueuedAt: now, LeaseRequest: core.LeaseRequest{RunID: "issue-13", Project: "demo",
			Pkg: core.TicketPlanPkg(13), Kind: core.KindTicketPlan, Estimate: 1 << 30}},
	}
	body := f.page(t, "/")
	for _, want := range []string{"<strong>ticket plan #12</strong>", "<td>ticket plan #13 ", ">triage</a>", ">ticketplan</span>"} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	for _, bad := range []string{`href="/runs/issue-12`, `href="/runs/issue-13`} {
		if strings.Contains(body, bad) {
			t.Errorf("the page links a planning session: %q", bad)
		}
	}
}
