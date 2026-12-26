package web

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/nodetest"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// The Queue page of v2.6 (SPEC §1 V9, V10): the estimates as closed sections per project, empty tables as
// their sentence alone, and the running sessions' total row against the memory the queue may use.

// section is the markup of the page's section with the id.
func section(t *testing.T, body, id string) string {
	t.Helper()
	i := strings.Index(body, `<section id="`+id+`">`)
	if i < 0 {
		t.Fatalf("no section %s", id)
	}
	s := body[i:]
	return s[:strings.Index(s, "</section>")]
}

// TestQueueEstimatesClosedSections: each project's estimates are a details element, closed, whose heading
// names the project with its count and highest estimate; the pager counts projects, ten a page.
func TestQueueEstimatesClosedSections(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.q.estimates = []core.EstimateRow{
		{Project: storetest.ProjectA, Kind: core.KindPackage, Class: "stack", Estimate: 6 << 30, Source: core.EstimateDefault},
		{Project: storetest.ProjectA, Kind: core.KindIntegration, Class: "bare", Estimate: 3 << 30, Source: core.EstimateDefault},
		{Project: storetest.ProjectB, Kind: core.KindPackage, Class: "bare", Estimate: 2 << 30, Source: core.EstimateDefault},
	}
	sec := section(t, f.page(t, "/"), "estimates")
	groups := regexp.MustCompile(`<details class="est-group"[^>]*>`).FindAllString(sec, -1)
	if len(groups) != 2 {
		t.Fatalf("%d sections, want one per project:\n%s", len(groups), sec)
	}
	for _, g := range groups {
		if strings.Contains(g, " open") {
			t.Errorf("a section should be closed at first: %s", g)
		}
	}
	want := fmt.Sprintf(`<details class="est-group" id="est-%s" data-remember="estimates.%s">`, storetest.ProjectA, storetest.ProjectA)
	if groups[0] != want {
		t.Errorf("first section %s, want %s", groups[0], want)
	}
	for _, w := range []string{
		"<strong>" + storetest.ProjectA + `</strong></span> <span class="meta">2 estimates, highest 6G</span></summary>`,
		"<strong>" + storetest.ProjectB + `</strong></span> <span class="meta">1 estimate, highest 2G</span></summary>`,
	} {
		if !strings.Contains(sec, w) {
			t.Errorf("no heading %s in:\n%s", w, sec)
		}
	}
	// twelve projects: ten sections on the first page, the pager counting projects
	f.q.estimates = nil
	for i := range 12 {
		for _, k := range []string{core.KindPackage, core.KindIntegration} {
			f.q.estimates = append(f.q.estimates, core.EstimateRow{Project: fmt.Sprintf("p-%02d", i), Kind: k, Estimate: 1 << 30,
				Source: core.EstimateDefault})
		}
	}
	var p QueuePage
	f.api(t, "/api/queue", &p)
	if p.EstimatesPager.Total != 12 || p.EstimatesPager.To-p.EstimatesPager.From != 10 {
		t.Errorf("pager %+v: want 12 projects, 10 on the page", p.EstimatesPager)
	}
	sec = section(t, f.page(t, "/?page_estimates=2"), "estimates")
	if n := strings.Count(sec, `<details class="est-group"`); n != 2 || !strings.Contains(sec, `data-remember="estimates.p-11"`) {
		t.Errorf("page 2 shows %d sections:\n%s", n, sec)
	}
}

// TestQueueEmptyTablesSentenceOnly: an empty table is its sentence alone, without column headings.
func TestQueueEmptyTablesSentenceOnly(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.q.leases = nil
	r, err := f.st.OpenRun(f.ids[3])
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Emit(ev(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunStopped})); err != nil {
		t.Fatal(err)
	}
	body := f.page(t, "/?q=no-run-has-this-word")
	for id, sentence := range map[string]string{
		"now":       "Nothing runs at the moment. The next run you start shows up here.",
		"estimates": "There are no estimates yet: the queue learns them from the first sessions of a project.",
		"recent":    "No run here.",
	} {
		sec := section(t, body, id)
		if !strings.Contains(sec, `<p class="empty">`+sentence+`</p>`) {
			t.Errorf("%s: no sentence %q:\n%s", id, sentence, sec)
		}
		if strings.Contains(sec, "<thead>") || strings.Contains(sec, "<table") {
			t.Errorf("%s: an empty table shows column headings:\n%s", id, sec)
		}
	}
	// every table of the page draws its sentence outside a table
	tpl := readTemplate(t, "queue.html")
	if strings.Contains(tpl, `class="empty">`) && regexp.MustCompile(`<td[^>]*class="empty"`).MatchString(tpl) {
		t.Error("queue.html still puts an empty sentence in a table cell")
	}
	if strings.Contains(body, `<section id="waiting">`) {
		t.Error("the Waiting section shows though nothing waits")
	}
}

// TestQueueRunningTotal: the heading and the answer say how many sessions run, and their estimates summed
// against the memory the queue may use, the machine's total less the reserve ("6.0G of 24.5G").
func TestQueueRunningTotal(t *testing.T) {
	t.Parallel()
	f := setup(t)
	now := f.clk.Now()
	f.q.leases = []core.Lease{
		{ID: "lease-a", LeaseRequest: core.LeaseRequest{RunID: f.ids[3], Project: storetest.ProjectB, Pkg: "3.1", Kind: core.KindPackage,
			Estimate: 4 << 30}, State: "running", StartedAt: now.Add(-time.Minute), OwnerPID: 4242},
		{ID: "lease-b", LeaseRequest: core.LeaseRequest{RunID: f.ids[3], Project: storetest.ProjectB, Pkg: "3.2", Kind: core.KindPackage,
			Estimate: 2 << 30}, State: "running", StartedAt: now.Add(-time.Minute), OwnerPID: 4243},
	}
	s, err := New(Options{Store: f.st, Queue: f.q, Clock: f.clk, TotalMem: 61 << 29}) // 30.5G, less the default 6G reserve
	if err != nil {
		t.Fatal(err)
	}
	if body := getOK(t, s, "/"); !strings.Contains(body, "2 sessions running, 6 GB of 24.5 GB in use") {
		t.Error("the heading does not say the memory in use")
	}
	foot := queueOf(t, s, "/api/queue").RunningTotal
	if foot == nil || foot.Cells[0].Text != "6.0G of 24.5G" ||
		!strings.Contains(foot.Cells[0].Title, "against the 24.5G the queue may use (this machine's 30.5G less the 6.0G reserve)") {
		t.Errorf("the running total: %+v", foot)
	}
	// the reserve of the config file
	cfg := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(cfg, []byte("[memory]\nreserve = \"10.5G\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err = New(Options{Store: f.st, Queue: f.q, Clock: f.clk, TotalMem: 61 << 29, ConfigPath: cfg})
	if err != nil {
		t.Fatal(err)
	}
	if body := getOK(t, s, "/"); !strings.Contains(body, "6 GB of 20 GB in use") {
		t.Error("with a 10.5G reserve")
	}
	// the machine's memory unknown: the sum alone
	f.page(t, "/", "2 sessions running, 6 GB in use")
	var p QueuePage
	f.api(t, "/api/queue", &p)
	if p.RunningTotal == nil || p.RunningTotal.Label != "Total of 2 sessions" {
		t.Errorf("running total %+v", p.RunningTotal)
	}
	if sizeOne(6<<30) != "6.0G" || sizeOne(512<<20) != "512.0M" || sizeOne(100) != "100" {
		t.Error("sizeOne")
	}
}

// TestQueueScript: queue.js is on the Queue page, and remembers the sections opened with wavego.ui.remember,
// again after a refresh.
func TestQueueScript(t *testing.T) {
	if !strings.Contains(readTemplate(t, "queue.html"), `{{define "scripts"}}<script src="/static/queue.js" defer></script>{{end}}`) {
		t.Error("queue.html does not load queue.js")
	}
	js := readStatic(t, "queue.js")
	for _, w := range []string{"details[data-remember]", "ui.remember", "wavego.onRefresh", "'toggle'"} {
		if !strings.Contains(js, w) {
			t.Errorf("queue.js lacks %s", w)
		}
	}
	css := readStatic(t, "pages.css")
	if !strings.Contains(css, ".est-group > summary") || regexp.MustCompile(`#[0-9a-fA-F]{3,6}\b`).MatchString(css) {
		t.Error("pages.css: the estimate sections' style, from the tokens")
	}
	ui, _ := filepath.Abs(filepath.Join("static", "ui.js"))
	q, _ := filepath.Abs(filepath.Join("static", "queue.js"))
	f := filepath.Join(t.TempDir(), "queue_test.js")
	if err := os.WriteFile(f, []byte(queueNodeTest), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := nodetest.Run(t, "", f, ui, q)
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("node: %v\n%s", err, out)
	}
}

const queueNodeTest = `
const assert = require('assert');
const store = {};
Object.defineProperty(globalThis, 'localStorage', { configurable: true, value: {
  getItem: k => (k in store ? store[k] : null), setItem: (k, v) => { store[k] = String(v); }, removeItem: k => { delete store[k]; } } });
const ui = require(process.argv[2]);
const queue = require(process.argv[3]);
function details(project) {
  const d = { open: false, attrs: { class: 'est-group', 'data-remember': project }, listeners: {} };
  d.getAttribute = k => (k in d.attrs ? d.attrs[k] : null);
  d.setAttribute = (k, v) => { d.attrs[k] = String(v); };
  d.addEventListener = (t, fn) => { (d.listeners[t] = d.listeners[t] || []).push(fn); };
  d.toggle = () => { d.open = !d.open; (d.listeners.toggle || []).forEach(fn => fn({})); };
  return d;
}
function doc(list) { return { querySelectorAll: sel => (assert.strictEqual(sel, 'details[data-remember]'), list) }; }
store[queue.KEY + 'beta'] = 'open';
let a = details('alpha'), b = details('beta');
assert.strictEqual(queue.init(doc([a, b]), ui), 2);
assert.strictEqual(a.open, false, 'closed at first');
assert.strictEqual(b.open, true, 'the remembered one opens');
a.toggle();
assert.strictEqual(store[queue.KEY + 'alpha'], 'open', 'opening is remembered');
b.toggle();
assert.ok(!((queue.KEY + 'beta') in store), 'closing forgets');
queue.init(doc([a, b]), ui);
assert.strictEqual(a.listeners.toggle.length, 1, 'bound once');
// a refresh brings new sections, closed: the remembered ones open again
const a2 = details('alpha'), b2 = details('beta');
queue.init(doc([a2, b2]), ui);
assert.strictEqual(a2.open, true);
assert.strictEqual(b2.open, false);
assert.strictEqual(queue.init(null, ui), 0);
console.log('ok');
`
