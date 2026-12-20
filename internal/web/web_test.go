package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// fakeQueue is a queue with one running and one waiting lease, paused while until is set.
type fakeQueue struct {
	leases    []core.Lease
	until     time.Time
	reason    string
	estimates []core.EstimateRow
}

func (q *fakeQueue) Estimate(string, string, string, int64) int64 { return 0 }
func (q *fakeQueue) Enqueue(core.LeaseRequest) (string, error)    { return "", nil }
func (q *fakeQueue) TryAdmit(string) (bool, string, error)        { return false, "", nil }
func (q *fakeQueue) Used(string, int64) error                     { return nil }
func (q *fakeQueue) Release(string, int64) error                  { return nil }
func (q *fakeQueue) Snapshot() ([]core.Lease, error)              { return q.leases, nil }
func (q *fakeQueue) Pause(time.Time, string) error                { return nil }
func (q *fakeQueue) Estimates() ([]core.EstimateRow, error)       { return q.estimates, nil }
func (q *fakeQueue) Paused() (time.Time, string, bool)            { return q.until, q.reason, !q.until.IsZero() }
func (q *fakeQueue) Close() error                                 { return nil }

const streamLines = `{"type":"system","subtype":"init","model":"claude-opus-5-5","session_id":"s"}
{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"SECRET-PONDERING about the plan","signature":"x"}]},"parent_tool_use_id":null}
{"type":"assistant","message":{"content":[{"type":"text","text":"I will read the file."}]},"parent_tool_use_id":null}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"toolu_1","name":"Read","input":{"file_path":"/x/a.txt"}}]},"parent_tool_use_id":null}
{"type":"user","message":{"content":[{"tool_use_id":"toolu_1","type":"tool_result","content":[{"type":"text","text":"banana split"}]}]},"parent_tool_use_id":null}
{"type":"user","message":{"content":[{"tool_use_id":"toolu_2","type":"tool_result","content":"boom","is_error":true}]},"parent_tool_use_id":"toolu_9","agent_id":"agent7"}
not json at all
{"type":"result","subtype":"success","is_error":false,"result":"all done","num_turns":3,"duration_ms":6415,"total_cost_usd":0.34,"terminal_reason":"completed"}
`

type fixture struct {
	ids []string
	st  *store.Store
	srv *httptest.Server
	q   *fakeQueue
	clk *core.FakeClock
}

func setup(t *testing.T) *fixture {
	t.Helper()
	home := t.TempDir()
	ids := storetest.Seed(t, home)
	clk := core.NewFakeClock(storetest.Start.Add(9*24*time.Hour + time.Hour))
	st, err := store.OpenWith(home, store.Options{Clock: clk, NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	r, err := st.OpenRun(ids[0])
	if err != nil {
		t.Fatal(err)
	}
	pd := filepath.Join(r.Dir(), "packages", "1.1")
	write(t, filepath.Join(r.Dir(), "RUN-REPORT.md"), "# Run report of a1\nall packages done\n")
	write(t, filepath.Join(pd, "report.md"), "PACKAGE: 1.1 Plan\nSTATUS: done\n")
	write(t, filepath.Join(pd, "stream.jsonl"), streamLines)
	write(t, filepath.Join(pd, "mem.jsonl"),
		`{"ts":"2026-11-23T09:00:10Z","cgroup_bytes":1073741824,"docker_bytes":0}
{"ts":"2026-11-23T09:00:15Z","cgroup_bytes":3221225472,"docker_bytes":0}
`)
	write(t, filepath.Join(pd, "checks", "1-go-test.log"), "--- FAIL: TestX\nLOG-CONTENT\n")
	write(t, filepath.Join(r.Dir(), "batches", "1", "stream.jsonl"), `{"type":"assistant","message":{"content":[{"type":"text","text":"merging batch one"}]}}`+"\n")

	now := clk.Now()
	q := &fakeQueue{leases: []core.Lease{
		{ID: "lease-run", LeaseRequest: core.LeaseRequest{RunID: ids[3], Project: storetest.ProjectB, Pkg: "3.1", Kind: core.KindPackage,
			Estimate: 4 << 30}, State: "running", StartedAt: now.Add(-time.Minute), OwnerPID: 4242},
		{ID: "lease-wait", LeaseRequest: core.LeaseRequest{RunID: ids[3], Project: storetest.ProjectB, Pkg: "3.2", Kind: core.KindPackage,
			Estimate: 4 << 30}, State: "queued", EnqueuedAt: now.Add(-30 * time.Second), OwnerPID: 4242,
			Reason: "needs 4G, 2G free"},
	}}
	s, err := New(Options{Store: st, Queue: q, Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return &fixture{ids: ids, st: st, srv: srv, q: q, clk: clk}
}

func write(t *testing.T, path, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) get(t *testing.T, path string) (int, string, string) {
	t.Helper()
	resp, err := http.Get(f.srv.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header.Get("Content-Type"), string(b)
}

func (f *fixture) page(t *testing.T, path string, want ...string) string {
	t.Helper()
	code, ct, body := f.get(t, path)
	if code != http.StatusOK || !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("GET %s: %d %s\n%s", path, code, ct, body)
	}
	for _, w := range want {
		if !strings.Contains(body, w) {
			t.Errorf("GET %s: no %q in the page", path, w)
		}
	}
	return body
}

func (f *fixture) api(t *testing.T, path string, v any) map[string]any {
	t.Helper()
	code, ct, body := f.get(t, path)
	if code != http.StatusOK || ct != "application/json" {
		t.Fatalf("GET %s: %d %s\n%s", path, code, ct, body)
	}
	if err := json.Unmarshal([]byte(body), v); err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	return m
}

func TestQueuePage(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.page(t, "/", append(f.ids, "lease-run", "lease-wait", "needs 4G, 2G free", storetest.ProjectA, storetest.ProjectB,
		"feat/a1", "Active runs (1)")...)
	var p QueuePage
	f.api(t, "/api/queue", &p)
	if len(p.Running) != 1 || p.Running[0].Pkg != "3.1" || len(p.Waiting) != 1 || p.Waiting[0].Why != "needs 4G, 2G free" {
		t.Fatalf("queue %+v", p)
	}
	if len(p.Active) != 1 || p.Active[0].ID != f.ids[3] || len(p.Recent) != 3 {
		t.Fatalf("active %+v recent %+v", p.Active, p.Recent)
	}
	if p.Recent[2].ID != f.ids[0] || p.Recent[2].Tokens != 12200+24400+1250 || p.Recent[2].Packages != 2 {
		t.Fatalf("oldest run %+v", p.Recent[2])
	}
}

func TestQueueWithoutQueue(t *testing.T) {
	t.Parallel()
	f := setup(t)
	s, err := New(Options{Store: f.st})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "the queue is not open") {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
}

func TestRunPage(t *testing.T) {
	t.Parallel()
	f := setup(t)
	id := f.ids[0]
	unread, err := f.st.Runs(core.RunFilter{Unread: true})
	if err != nil || len(unread) != 4 {
		t.Fatalf("unread before: %d %v", len(unread), err)
	}
	f.page(t, "/runs/"+id, id, "1.1", "1.2", "batch-1", "12,200", "24,400", "$1.50", "$2.50", storetest.Model, "c0ffee1.1",
		"3G", "5G", "all packages done", `<section id="timeline"`, "run.started", "pr.opened")
	unread, _ = f.st.Runs(core.RunFilter{Unread: true})
	for _, r := range unread {
		if r.ID == id {
			t.Fatal("opening the run did not mark it read")
		}
	}
	if len(unread) != 3 {
		t.Fatalf("unread after: %d", len(unread))
	}

	var p RunPage
	m := f.api(t, "/api/runs/"+id, &p)
	if p.Run.ID != id || p.Live || len(p.Batches) != 1 || len(p.Batches[0].Packages) != 2 || p.Batches[0].Integration == nil {
		t.Fatalf("%+v", p)
	}
	p11 := p.Batches[0].Packages[0]
	if p11.ID != "1.1" || p11.Status != core.PkgDone || p11.Tokens != 12200 || p11.Model != storetest.Model || p11.Peak != 3<<30 ||
		p11.DurationMS != 60000 {
		t.Fatalf("1.1 %+v", p11)
	}
	for _, k := range []string{"timeline", "timeline_pager"} {
		if _, ok := m[k]; ok {
			t.Fatalf("the run JSON still has the old package times %q", k)
		}
	}
}

func TestRunningRunIsNotMarkedRead(t *testing.T) {
	t.Parallel()
	f := setup(t)
	id := f.ids[3]
	f.page(t, "/runs/"+id, id, "3.1", "3.2", "running", "queued", `data-live="1"`)
	unread, _ := f.st.Runs(core.RunFilter{Unread: true})
	found := false
	for _, r := range unread {
		found = found || r.ID == id
	}
	if !found {
		t.Fatal("a running run was marked read")
	}
	var p PkgPage
	f.api(t, "/api/runs/"+id+"/3.1", &p)
	if !p.Live || len(p.Tools) != 1 || p.Tools[0].Finished || p.Tools[0].Duration != "running" {
		t.Fatalf("%+v", p)
	}
}

func TestPackagePage(t *testing.T) {
	t.Parallel()
	f := setup(t)
	id := f.ids[0]
	body := f.page(t, "/runs/"+id+"/1.1", "STATUS: done", "Read something", "Bash something", "go test",
		"/runs/"+id+"/1.1/checks/1-go-test.log", "3,221,225,472", "SECRET-PONDERING", "I will read the file.",
		"banana split", "boom", "all done", "agent7", `data-chart="tools"`, `data-chart="mem_curve"`)
	re := regexp.MustCompile(`<details class="thinking"[^>]*>`)
	tags := re.FindAllString(body, -1)
	if len(tags) != 1 {
		t.Fatalf("thinking blocks: %q", tags)
	}
	if strings.Contains(tags[0], "open") {
		t.Fatalf("thinking is not folded: %s", tags[0])
	}
	think := strings.Index(body, "SECRET-PONDERING")
	if open := strings.LastIndex(body[:think], "<details"); open < 0 || strings.Contains(body[open:think], "</details>") {
		t.Fatal("the thinking text is not inside the folded block")
	}

	var p PkgPage
	m := f.api(t, "/api/runs/"+id+"/1.1", &p)
	if p.Pkg.ID != "1.1" || len(p.Tools) != 2 || p.Tools[1].Name != "Bash" || p.Tools[1].DurationMS != 2000 {
		t.Fatalf("tools %+v", p.Tools)
	}
	if len(p.Checks) != 2 || p.Checks[0].OK || !p.Checks[1].OK || p.Checks[0].LogURL == "" {
		t.Fatalf("checks %+v", p.Checks)
	}
	if len(p.Memory) != 2 || p.Memory[1].Bytes != 3<<30 || p.Memory[1].T != 5 {
		t.Fatalf("memory %+v", p.Memory)
	}
	kinds := []string{}
	for _, e := range p.Transcript {
		kinds = append(kinds, e.Kind)
	}
	want := "system thinking text tool_use tool_result tool_result result"
	if strings.Join(kinds, " ") != want {
		t.Fatalf("transcript kinds %q, want %q", kinds, want)
	}
	if !p.Transcript[5].Error || p.Transcript[5].Agent != "agent7" {
		t.Fatalf("subagent result %+v", p.Transcript[5])
	}
	for _, k := range []string{"tools", "memory", "transcript", "checks"} {
		if _, ok := m[k]; !ok {
			t.Fatalf("no %s in the JSON", k)
		}
	}

	code, ct, log := f.get(t, "/runs/"+id+"/1.1/checks/1-go-test.log")
	if code != 200 || !strings.HasPrefix(ct, "text/plain") || !strings.Contains(log, "LOG-CONTENT") {
		t.Fatalf("check log: %d %s %q", code, ct, log)
	}
	// An integration session has a page too.
	f.page(t, "/runs/"+id+"/batch-1", "merging batch one")
	// The page does not create folders.
	r, _ := f.st.OpenRun(id)
	if _, err := os.Stat(filepath.Join(r.Dir(), "packages", "1.2")); err == nil {
		t.Fatal("the page created a package folder")
	}
	f.page(t, "/runs/"+id+"/1.2", "no transcript", "no report yet")
	if _, err := os.Stat(filepath.Join(r.Dir(), "packages", "1.2")); err == nil {
		t.Fatal("the page created a package folder")
	}
}

// The old /graphs and /weekly pages answer with a permanent redirect to the Overview; a project parameter
// becomes a filter term, and their JSON is gone.
func TestOldPagesRedirectToOverview(t *testing.T) {
	t.Parallel()
	f := setup(t)
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, c := range []struct{ path, to string }{
		{"/graphs", "/overview"},
		{"/weekly", "/overview"},
		{"/graphs?project=" + storetest.ProjectA, "/overview?q=project%3A" + storetest.ProjectA},
		{"/weekly?project=example-app&project=other-app", "/overview?q=project%3Aexample-app%2Cother-app"},
		{"/graphs?project=", "/overview"},
		{"/weekly?project=my+app", "/overview?q=project%3A%22my+app%22"},
	} {
		resp, err := noFollow.Get(f.srv.URL + c.path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusMovedPermanently || resp.Header.Get("Location") != c.to {
			t.Errorf("GET %s: %d to %q, want 301 to %q", c.path, resp.StatusCode, resp.Header.Get("Location"), c.to)
		}
	}
	// Followed, the project is a chip of the filter.
	f.page(t, "/graphs?project="+storetest.ProjectA, "project:"+storetest.ProjectA)
	for _, p := range []string{"/api/graphs", "/api/weekly"} {
		if code, _, _ := f.get(t, p); code != http.StatusNotFound {
			t.Errorf("GET %s: %d, want 404", p, code)
		}
	}
	for _, name := range []string{"templates/graphs.html", "templates/weekly.html"} {
		if _, err := templateFS.ReadFile(name); err == nil {
			t.Errorf("%s is still embedded", name)
		}
	}
}

func TestNotFound(t *testing.T) {
	t.Parallel()
	f := setup(t)
	for _, p := range []string{"/runs/nope-20260101-000000", "/api/runs/nope-20260101-000000", "/runs/" + f.ids[0] + "/9.9",
		"/api/runs/" + f.ids[0] + "/9.9", "/runs/" + f.ids[0] + "/1.1/checks/nothing.log", "/no/such/page",
		"/runs/" + f.ids[0] + "/1.1/checks/..%2F..%2Frun.json", "/runs/" + f.ids[0] + "/1.1/checks/.hidden"} {
		code, _, body := f.get(t, p)
		if code != http.StatusNotFound {
			t.Errorf("GET %s: %d, want 404\n%s", p, code, body)
		}
	}
	code, ct, body := f.get(t, "/api/runs/nope-20260101-000000")
	if ct != "application/json" || !strings.Contains(body, `"error"`) || code != 404 {
		t.Fatalf("%d %s %s", code, ct, body)
	}
}

// Nothing a page loads (scripts, styles, images, frames) comes from another host.
func TestNoOtherHost(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.noOtherHost(t, "/", "/runs/"+f.ids[0], "/runs/"+f.ids[0]+"/1.1", "/runs/"+f.ids[3], "/overview", "/settings",
		"/runs/nope-20260101-000000")
	for _, s := range []string{"/static/app.js", "/static/style.css"} {
		code, _, body := f.get(t, s)
		if code != 200 || strings.Contains(body, "http://") || strings.Contains(body, "https://") {
			t.Fatalf("%s: %d, or it names another host", s, code)
		}
	}
	code, ct, body := f.get(t, "/static/chart.umd.min.js")
	if code != 200 || !strings.Contains(ct, "javascript") || !strings.Contains(body, "Chart.js") {
		t.Fatalf("chart library: %d %s", code, ct)
	}
}

// noOtherHost fails when one of the pages loads a script, a style, an image or a frame from another host.
func (f *fixture) noOtherHost(t *testing.T, pages ...string) {
	t.Helper()
	loads := regexp.MustCompile(`(?i)<(script|link|img|iframe|source|embed|object|video|audio)\b[^>]*>`)
	attr := regexp.MustCompile(`(?i)\b(src|href|data|srcset)\s*=\s*"([^"]*)"`)
	for _, p := range pages {
		_, _, body := f.get(t, p)
		tags := loads.FindAllString(body, -1)
		if len(tags) < 3 {
			t.Fatalf("%s: expected the style and the two scripts, got %q", p, tags)
		}
		for _, tag := range tags {
			for _, a := range attr.FindAllStringSubmatch(tag, -1) {
				if !strings.HasPrefix(a[2], "/") || strings.HasPrefix(a[2], "//") {
					t.Errorf("%s loads %q from elsewhere", p, a[2])
				}
			}
		}
		for _, bad := range []string{"url(http", "url(//", "@import", "fetch(\"http", "fetch('http"} {
			if strings.Contains(body, bad) {
				t.Errorf("%s contains %q", p, bad)
			}
		}
	}
}

func TestCheckAddr(t *testing.T) {
	t.Parallel()
	for _, a := range []string{"127.0.0.1:7878", "localhost:7878", "[::1]:7878", "127.0.0.2:80", "LOCALHOST:1"} {
		if err := CheckAddr(a); err != nil {
			t.Errorf("%s: %v", a, err)
		}
	}
	for _, a := range []string{"0.0.0.0:7878", ":7878", "192.168.1.5:7878", "[::]:7878", "example.com:80", "127.0.0.1", ""} {
		if err := CheckAddr(a); err == nil {
			t.Errorf("%s was accepted", a)
		}
	}
	if ln, err := Listen("0.0.0.0:0"); err == nil {
		ln.Close()
		t.Fatal("Listen accepted 0.0.0.0")
	} else if !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("error does not say what to do: %v", err)
	}
}

func TestServe(t *testing.T) {
	t.Parallel()
	f := setup(t)
	ln, err := Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Options{Store: f.st})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, ln, s) }()
	resp, err := http.Get("http://" + ln.Addr().String() + "/overview")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("%d", resp.StatusCode)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not stop")
	}
}

func TestNewNeedsStore(t *testing.T) {
	t.Parallel()
	if _, err := New(Options{}); err == nil {
		t.Fatal("no error without a store")
	}
}
