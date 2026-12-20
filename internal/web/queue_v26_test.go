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
	want := fmt.Sprintf(`<details class="est-group" id="est-%s" data-project="%s">`, storetest.ProjectA, storetest.ProjectA)
	if groups[0] != want {
		t.Errorf("first section %s, want %s", groups[0], want)
	}
	for _, w := range []string{
		"<strong>" + storetest.ProjectA + `</strong> <span class="meta">2 estimates, highest 6G</span></summary>`,
		"<strong>" + storetest.ProjectB + `</strong> <span class="meta">1 estimate, highest 2G</span></summary>`,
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
	if n := strings.Count(sec, `<details class="est-group"`); n != 2 || !strings.Contains(sec, `data-project="p-11"`) {
		t.Errorf("page 2 shows %d sections:\n%s", n, sec)
	}
}

// TestQueueEmptyTablesSentenceOnly: an empty table is its sentence alone, without column headings.
func TestQueueEmptyTablesSentenceOnly(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.q.leases = nil
	body := f.page(t, "/?q=no-run-has-this-word")
	for id, sentence := range map[string]string{
		"running":   "At the moment nothing runs.",
		"waiting":   "At the moment nothing waits.",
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
	if !strings.Contains(tpl, `{{else}}<p class="empty">No run waits for another.</p>`) {
		t.Error("the waiting runs' empty sentence should stand alone")
	}
}

// TestQueueRunningTotal: the running sessions end with a total row: how many, and their estimates summed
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
	foot := tfootAfter(t, getOK(t, s, "/"), `<section id="running">`)
	for _, w := range []string{`<td colspan="5"><strong>Total of 2 sessions</strong></td>`, `<td class="num" title="`,
		`<strong>6.0G of 24.5G</strong>`, "against the 24.5G the queue may use (this machine&#39;s 30.5G less the 6.0G reserve)"} {
		if !strings.Contains(foot, w) {
			t.Errorf("the running total lacks %s:\n%s", w, foot)
		}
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
	if foot := tfootAfter(t, getOK(t, s, "/"), `<section id="running">`); !strings.Contains(foot, "<strong>6.0G of 20.0G</strong>") {
		t.Errorf("with a 10.5G reserve:\n%s", foot)
	}
	// the machine's memory unknown: the sum alone
	foot = tfootAfter(t, f.page(t, "/"), `<section id="running">`)
	if !strings.Contains(foot, "<strong>6.0G</strong>") || strings.Contains(foot, "G of ") {
		t.Errorf("without the machine's memory:\n%s", foot)
	}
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
	for _, w := range []string{"details.est-group", "ui.remember", "wavego.onRefresh", "'toggle'", "data-project"} {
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
  const d = { open: false, attrs: { class: 'est-group', 'data-project': project }, listeners: {} };
  d.getAttribute = k => (k in d.attrs ? d.attrs[k] : null);
  d.setAttribute = (k, v) => { d.attrs[k] = String(v); };
  d.addEventListener = (t, fn) => { (d.listeners[t] = d.listeners[t] || []).push(fn); };
  d.toggle = () => { d.open = !d.open; (d.listeners.toggle || []).forEach(fn => fn({})); };
  return d;
}
function doc(list) { return { querySelectorAll: sel => (assert.strictEqual(sel, 'details.est-group'), list) }; }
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
