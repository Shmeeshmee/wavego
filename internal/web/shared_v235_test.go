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

// sharedFixture is a page over one run whose packages share services, 18 minutes after its start.
func sharedFixture(t *testing.T, finish bool) (*fixture, string) {
	t.Helper()
	home := t.TempDir()
	run := storetest.SeedShared(t, home, finish)
	clk := core.NewFakeClock(storetest.Start.Add(18 * time.Minute))
	st, err := store.OpenWith(home, store.Options{Clock: clk, NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	f := &fixture{st: st, q: &fakeQueue{}, clk: clk}
	s, err := New(Options{Store: st, Queue: f.q, Token: testToken, Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	f.srv = httptest.NewServer(s)
	t.Cleanup(f.srv.Close)
	return f, run
}

// The Queue page names who shares the containers, with a link to the run; no one check has them.
func TestQueueShared(t *testing.T) {
	t.Parallel()
	f, run := sharedFixture(t, false)
	f.q.leases = []core.Lease{stackLease(f, "s1", run, "", "running", 16*time.Minute, "cache", "db"),
		stackLease(f, "s2", run, "1.3", "running", time.Minute, "db"), stackLease(f, "w1", "gone", "", "queued", time.Minute, "db")}
	part := partOf(t, f.page(t, "/"), "queue-containers")
	for _, want := range []string{
		`<strong>shared by 2 packages of <a href="/runs/` + run + `">` + run + `</a></strong> <span class="meta">cache, db, up for 16 min, 2G estimated</span>`,
		`<a href="/runs/` + run + `/1.3">1.3</a>`,
		`db, testing, up for 1 min`,
		`<strong>shared by the packages of gone</strong>`,
	} {
		if !strings.Contains(part, want) {
			t.Errorf("no %q in\n%s", want, part)
		}
	}
	if n := strings.Count(part, "shared by"); n != 2 {
		t.Errorf("%d leases are shared", n)
	}
}

// The run page has one line of the shared services, and nothing for a run without any.
func TestRunPageShared(t *testing.T) {
	t.Parallel()
	for finish, want := range map[bool]string{false: "cache, db up for 16 min, 3 databases made", true: "cache, db were up for 17 min, 3 databases made"} {
		f, run := sharedFixture(t, finish)
		f.page(t, "/runs/"+run, `<p class="meta shared-services">Shared services: `+want+`</p>`)
	}
	f := setup(t)
	if body := strings.ToLower(f.page(t, "/runs/"+f.ids[0])); strings.Contains(body, "shared services") || strings.Contains(body, "shared-services") {
		t.Error("a run without shared services speaks of them")
	}
	var p RunPage
	if m := f.api(t, "/api/runs/"+f.ids[0], &p); m["shared_services"] != nil {
		t.Errorf("the JSON has shared services: %v", m["shared_services"])
	}
}

// The timeline has one thin row for them, under the others, which stay where they are.
func TestTimelineSharedRow(t *testing.T) {
	t.Parallel()
	row := gapRow("1.1", 0, 60)
	plain := viewOf(gapTimeline(60, row))
	tl := gapTimeline(60, row, core.TimelineRow{Kind: store.RowShared, Label: "shared services", Spans: []core.Span{
		{State: store.SpanContainersUp, Start: tlAt(15), End: tlAt(45), Label: "cache, db", OK: true}}})
	body, _ := tlFragment(t, &fakeTLQuery{tl: tl})
	for _, want := range []string{
		`<li class="row-label row-integration row-thin" title="the services the run's packages share">shared services</li>`,
		`<rect class="bar bar-containers-up" x="25.0%" y="` + num(tlAxis+tlRow+(tlThin-tlStack)/2) + `" width="50.0%" height="3.0"><title>containers up (cache, db), started ` + fmtTime(tlAt(15)) + `, lasted 30m0s</title>`,
	} {
		if !strings.Contains(strings.ReplaceAll(body, "&#39;", "'"), want) {
			t.Errorf("no %q in\n%s", want, body)
		}
	}
	v := viewOf(tl)
	if v.Height != plain.Height+tlThin || v.Rows[0].Bars[0] != plain.Rows[0].Bars[0] || plain.Rows[0].Thin {
		t.Errorf("the row moved the others: %+v, %+v", v, plain)
	}
	if css := readStatic(t, "timeline.css"); !strings.Contains(css, ".timeline-labels .row-thin { height: "+strings.TrimSuffix(num(tlThin), ".0")+"px;") {
		t.Error("the label of the thin row has another height than the row")
	}
}
