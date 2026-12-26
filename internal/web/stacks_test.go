package web

import (
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// stackQueue is the fixture's queue with container leases, whose memory is measured.
type stackQueue struct {
	*fakeQueue
	use core.ContainerUse
}

func (q stackQueue) SetIdle(string, time.Time, time.Time) error { return nil }
func (q stackQueue) Touch(string) error                         { return nil }
func (q stackQueue) Place(string) (int, int, error)             { return 0, 0, nil }
func (q stackQueue) SetScore(string, int64) error               { return nil }
func (q stackQueue) IdleToStop(int) ([]core.Lease, error)       { return nil, nil }
func (q stackQueue) Containers() (core.ContainerUse, error)     { return q.use, nil }
func (q stackQueue) SetContainers(int, time.Duration)           {}

// stackLease is a container lease that was asked for, or is up, for ago.
func stackLease(f *fixture, id, run, pkg, state string, ago time.Duration, services ...string) core.Lease {
	at := f.clk.Now().Add(-ago)
	return core.Lease{ID: id, State: state, OwnerPID: 7, EnqueuedAt: at, StartedAt: at, LeaseRequest: core.LeaseRequest{
		RunID: run, Project: storetest.ProjectA, Pkg: core.PackageID(pkg), Kind: core.KindContainers, Estimate: 2 << 30, Services: services}}
}

// Two running stacks, an idle one and two requests that wait: the line, who holds what and who waits. They are no
// sessions of the page's other parts.
func TestQueueContainers(t *testing.T) {
	t.Parallel()
	f := setup(t)
	run := f.ids[3]
	idle := stackLease(f, "s3", run, "2.1", "running", 10*time.Minute, "db")
	idle.Idle = f.clk.Now().Add(-2 * time.Minute)
	idle.HoldUntil = f.clk.Now().Add(5 * time.Minute)
	full := stackLease(f, "w2", run, "2.2", "queued", time.Minute)
	full.Reason = "containers.max: 3 of 3 stacks are up on this machine"
	f.q.leases = append(f.q.leases, stackLease(f, "s1", run, "3.1", "running", 4*time.Minute, "cache", "db"),
		stackLease(f, "s2", "", "", "running", 3*time.Minute, "db"), idle,
		stackLease(f, "w1", run, "3.2", "queued", 40*time.Second, "db"), full)
	s, err := New(Options{Store: f.st, Queue: stackQueue{f.q, core.ContainerUse{Stacks: 3, Bytes: 78 * (1 << 30) / 10, Waiting: 2}}, Clock: f.clk})
	if err != nil {
		t.Fatal(err)
	}
	f.srv.Config.Handler = s

	part := partOf(t, f.page(t, "/"), "queue-containers")
	held := idle.HoldUntil.In(time.Local).Format("15:04")
	for _, want := range []string{
		"<h2>Containers: 3 stacks, 7.8 GB, 2 waiting</h2>",
		`<a href="/runs/` + run + `/3.1">3.1</a>`,
		"cache, db, testing, up for 4 min",
		"<strong>" + storetest.ProjectA + "</strong>", // a check outside a run has no page
		"db, idle for 2 min, held until " + held + ", up for 10 min",
		"db, waiting for 40 s, 2G estimated: not tried yet",
		"all services, waiting for 1 min, 2G estimated: containers.max: 3 of 3 stacks are up on this machine",
	} {
		if !strings.Contains(part, want) {
			t.Errorf("no %q in\n%s", want, part)
		}
	}
	var p QueuePage
	f.api(t, "/api/queue", &p)
	if len(p.Running) != 1 || len(p.Waiting) != 1 || len(p.Others) != 0 {
		t.Errorf("containers count as sessions: %+v %+v %+v", p.Running, p.Waiting, p.Others)
	}
	if c := p.Containers; c == nil || len(c.Up) != 3 || len(c.Waiting) != 2 || c.Waiting[0].ID != "w1" || !p.Live {
		t.Errorf("containers %+v", c)
	}
	if !strings.HasPrefix(p.Line, "1 session running, ") || p.Line != queueLine(p.Running, p.Containers.Bytes, 0) {
		t.Errorf("line %q", p.Line)
	}
}

// Without a container lease the page has nothing of them.
func TestQueueWithoutContainers(t *testing.T) {
	t.Parallel()
	f := setup(t)
	if body := f.page(t, "/"); strings.Contains(body, "queue-containers") || strings.Contains(body, "Containers:") {
		t.Error("containers are drawn on a machine without any")
	}
	var p QueuePage
	if m := f.api(t, "/api/queue", &p); m["containers"] != nil {
		t.Errorf("the JSON has containers: %v", m["containers"])
	}
}

// A queue that does not measure containers gives the sum of the estimates; only waiting requests are none up.
func TestContainersLine(t *testing.T) {
	t.Parallel()
	f := setup(t)
	s, err := New(Options{Store: f.st, Queue: f.q, Clock: f.clk})
	if err != nil {
		t.Fatal(err)
	}
	up, wait := stackLease(f, "a", "", "", "running", 0), stackLease(f, "b", "", "", "queued", 0)
	for want, leases := range map[string][]core.Lease{
		"Containers: 1 stack, 2 GB":            {up},
		"Containers: 2 stacks, 4 GB":           {up, up},
		"Containers: none up, 1 waiting":       {wait},
		"Containers: 1 stack, 2 GB, 1 waiting": {up, wait},
	} {
		if got := s.containersNow(leases, f.clk.Now()).Line; got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

// A package that waits for containers says so in the run's table, in its box' tooltip and on its own page, until
// they are up.
func TestRunPageWaitsForContainers(t *testing.T) {
	t.Parallel()
	const words = "waits for containers (db, cache)"
	f := setup(t)
	g := rgStart(t, f, []core.Package{rgPkg("1.1", "Loop"), rgPkg("1.2", "Page")})
	g.emit(core.EvBatchStarted, "", core.BatchStartedData{Packages: []core.PackageID{"1.1", "1.2"}})
	for _, id := range []core.PackageID{"1.1", "1.2"} {
		g.emit(core.EvSessionStarted, id, core.SessionStartedData{Kind: "package", PID: 1, Model: storetest.Model, SessionID: "s-" + string(id)})
	}
	url := "/runs/" + g.r.ID()
	before := f.page(t, url)
	if strings.Contains(before, "waits for containers") || strings.Contains(before, "waits-for") {
		t.Error("a package waits for containers before it asked")
	}
	g.emit(core.EvContainers, "1.1", core.ContainersData{State: core.ContainersWaiting, Services: []string{"db", "cache"}, Place: 1})
	page := f.page(t, url, `<span class="why waits-for">`+words+`</span>`)
	if n := strings.Count(page, `class="why waits-for"`); n != 1 {
		t.Errorf("%d packages wait for containers", n)
	}
	graph := partOf(t, page, "run-graph")
	if box := rgBox(t, graph, "1.1"); !strings.Contains(box, "<title>1.1: Loop; running, "+words+"</title>") {
		t.Errorf("the tooltip does not say it: %s", box)
	}
	if box := rgBox(t, graph, "1.2"); !strings.Contains(box, "<title>1.2: Page; running</title>") {
		t.Errorf("another package's tooltip changed: %s", box)
	}
	f.page(t, url+"/1.1", `<span class="waits-for">`+words+`</span>`)
	g.emit(core.EvContainers, "1.1", core.ContainersData{State: core.ContainersUp, Services: []string{"db", "cache"}, WaitedMS: 1000})
	for _, u := range []string{url, url + "/1.1"} {
		if strings.Contains(f.page(t, u), "waits-for") {
			t.Errorf("%s: it still waits when they are up", u)
		}
	}
}

// A wait of the session before, which was stopped, is over.
func TestWaitOfAnEarlierSession(t *testing.T) {
	t.Parallel()
	p := core.PkgState{Status: core.PkgRunning, Containers: core.PkgContainers{State: core.ContainersWaiting, Since: tlAt(5)}}
	p.Session.Started = tlAt(1)
	if got := waitsForContainers(p); got != "waits for containers" {
		t.Errorf("got %q", got)
	}
	p.Session.Started = tlAt(9)
	if got := waitsForContainers(p); got != "" {
		t.Errorf("after a new session: %q", got)
	}
}

// The wait and the time a stack was up are thin lines under the bar, with their words and legend; they are no work,
// so they do not keep an idle gap from being cut.
func TestTimelineContainers(t *testing.T) {
	t.Parallel()
	row := gapRow("1.1", 0, 60)
	plain := viewOf(gapTimeline(60, row))
	row.Spans = append(row.Spans, core.Span{State: store.SpanContainersWait, Start: tlAt(10), End: tlAt(14), Label: "db", OK: true},
		core.Span{State: store.SpanContainersUp, Start: tlAt(14), End: tlAt(30), Label: "db", OK: true})
	body, _ := tlFragment(t, &fakeTLQuery{tl: gapTimeline(60, row)})
	y := `y="` + num(tlAxis+tlRow-(tlRow-tlBar)/4-tlStack/2) + `"`
	for _, want := range []string{
		`<rect class="bar bar-containers-wait" x="16.7%" ` + y + ` width="6.7%" height="3.0"><title>waiting for containers (db), started ` + fmtTime(tlAt(10)) + `, lasted 4m0s</title>`,
		`<rect class="bar bar-containers-up" x="23.3%" ` + y + ` width="26.7%" height="3.0"><title>containers up (db), started ` + fmtTime(tlAt(14)) + `, lasted 16m0s</title>`,
		`<span class="key key-containers-wait"></span> waiting for containers</span>`,
		`<span class="key key-containers-up"></span> containers up</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q in\n%s", want, body)
		}
	}
	css := readStatic(t, "timeline.css")
	for _, c := range []string{".bar-containers-wait, .key-containers-wait {", ".bar-containers-up, .key-containers-up {"} {
		if !strings.Contains(css, c) {
			t.Errorf("timeline.css lacks %s", c)
		}
	}
	v := viewOf(gapTimeline(60, row))
	if v.Rows[0].Bars[0] != plain.Rows[0].Bars[0] || v.Height != plain.Height || len(plain.Legend) != 1 {
		t.Errorf("the lines moved the bar: %+v, %+v", v.Rows[0].Bars[0], plain)
	}

	long := gapRow("1.1", 0, 60, 600, 660)
	long.Spans = append(long.Spans, core.Span{State: store.SpanContainersUp, Start: tlAt(50), End: tlAt(610), OK: true})
	if v := viewOf(gapTimeline(660, long)); len(v.Gaps) != 1 {
		t.Errorf("containers that were up fill the idle gap: %+v", v.Gaps)
	}
}
