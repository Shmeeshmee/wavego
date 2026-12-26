package web

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/nodetest"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

func TestLandRunPage(t *testing.T) {
	t.Parallel()
	f := setup(t)
	id := storetest.SeedLand(t, f.st.Home(), f.clk.Now())

	var p RunPage
	f.api(t, "/api/runs/"+id, &p)
	if p.Run.Kind != core.RunKindLand || len(p.PullRequests) != 3 {
		t.Fatalf("run %+v, pull requests %+v", p.Run, p.PullRequests)
	}
	want := []LandPRRow{
		{Pkg: "pr-1", Number: 1, Answer: "approved", Action: "fix, merge", Result: core.PkgMerged, Reason: "merged by squash",
			CI: core.CIPass, Sessions: 1, CostUSD: storetest.LandCost1, Address: storetest.LandPRBase + "1", Linkable: true},
		{Pkg: "pr-2", Number: 2, Answer: "changes requested", Action: "fix, wait", Result: core.PkgWaiting,
			Reason: "waits for octo-user to review again", CI: core.CIPass, Sessions: 2, CostUSD: 2 * storetest.LandCost2,
			Address: storetest.LandPRBase + "2", Linkable: true},
		{Pkg: "pr-3", Number: 3, Answer: "none", Action: "skip", Result: core.PkgSkipped, Reason: "not reviewed",
			Address: storetest.LandPRBase + "3", Linkable: true},
	}
	for i, w := range want {
		g := p.PullRequests[i]
		g.Tokens = 0
		if g != w {
			t.Fatalf("pull request %d:\n got %+v\nwant %+v", i, g, w)
		}
	}
	body := f.page(t, "/runs/"+id, `<span class="mark land">land</span>`, `<section id="pull-requests">`,
		`<a href="/runs/`+id+`/pr-1">pr-1</a>`, `<a href="`+storetest.LandPRBase+`1">`+storetest.LandPRBase+`1</a>`,
		`<a href="`+storetest.LandPRBase+`2">`, "fix, wait", "changes requested", "merged by squash", "not reviewed", "$1.50")
	if strings.Contains(body, `<section id="batches">`) {
		t.Fatal("a land run's page shows the batch table")
	}
	// A pull request's own page is there.
	f.page(t, "/runs/"+id+"/pr-2", "pr-2")

	// The queue page marks it as a land, and only it.
	q := f.page(t, "/", `<a href="/runs/`+id+`">`+id+`</a> <span class="mark land"`)
	if n := strings.Count(q, `class="mark land"`); n != 1 {
		t.Fatalf("%d runs marked as a land on the queue page", n)
	}
	var qp QueuePage
	f.api(t, "/api/queue", &qp)
	for _, r := range qp.Recent {
		if (r.ID == id) != (r.Kind == core.RunKindLand) {
			t.Fatalf("run %s kind %q", r.ID, r.Kind)
		}
		if r.ID == id && (r.Done != 1 || r.Packages != 3) {
			t.Fatalf("land row %+v", r)
		}
	}
}

func TestRunPageEventsArePaged(t *testing.T) {
	t.Parallel()
	f := setup(t)
	evs := []core.Event{ev(core.EvRunStarted, 0, "", core.RunStartedData{Prefix: "ev", Repo: storetest.RepoA,
		Batches: [][]core.PackageID{{"1.1"}}})}
	for i := 2; i <= 364; i++ {
		evs = append(evs, ev(core.EvWarning, 0, "", core.WarningData{Text: fmt.Sprintf("warning %d", i)}))
	}
	r := f.newRun(t, "ev", evs...)

	var p RunPage
	f.api(t, "/api/runs/"+r.ID(), &p)
	if p.EventsCount != 364 || len(p.Events) != EventsPage || p.EventsFrom != 363 || p.EventsNewer != -1 || p.EventsOlder != 313 {
		t.Fatalf("first page: count %d, %d shown, from %d, newer %d, older %d", p.EventsCount, len(p.Events), p.EventsFrom,
			p.EventsNewer, p.EventsOlder)
	}
	if p.Events[0].Seq != 364 || p.Events[49].Seq != 315 {
		t.Fatalf("first page runs from seq %d to %d", p.Events[0].Seq, p.Events[49].Seq)
	}
	body := f.page(t, "/runs/"+r.ID(), "Events (364)", `href="?events_from=313"`, `<details id="events-list">`)
	if n := strings.Count(body, "<tr><td class=\"num\">"); n != EventsPage {
		t.Fatalf("the page renders %d event rows", n)
	}

	var p2 RunPage
	f.api(t, "/api/runs/"+r.ID()+"?events_from=313", &p2)
	if len(p2.Events) != EventsPage || p2.Events[0].Seq != p.Events[49].Seq-1 || p2.EventsNewer != 363 || p2.EventsOlder != 263 {
		t.Fatalf("second page: from seq %d (first ended at %d), newer %d, older %d", p2.Events[0].Seq, p.Events[49].Seq,
			p2.EventsNewer, p2.EventsOlder)
	}
	f.page(t, "/runs/"+r.ID()+"?events_from=313", `href="?events_from=363"`, `href="?events_from=263"`)

	// The last page holds what is left.
	var last RunPage
	f.api(t, "/api/runs/"+r.ID()+"?events_from=13", &last)
	if len(last.Events) != 14 || last.Events[13].Seq != 1 || last.EventsOlder != -1 {
		t.Fatalf("last page: %d events, older %d", len(last.Events), last.EventsOlder)
	}
	if code, _, _ := f.get(t, "/runs/"+r.ID()+"?events_from=x"); code != 400 {
		t.Fatalf("a bad events_from: %d", code)
	}
}

// TestRunPageSectionsHaveStableIDs: the refresh swaps the run page by section, so every top-level part of it
// has an id, the same on every render, and the events list keeps its id.
func TestRunPageSectionsHaveStableIDs(t *testing.T) {
	t.Parallel()
	f := setup(t)
	body := f.page(t, "/runs/"+f.ids[0])
	main := body[strings.Index(body, `<main id="main">`)+len(`<main id="main">`) : strings.Index(body, "</main>")]
	var ids []string
	for _, m := range regexp.MustCompile(`(?m)^<(\w+)( id="([^"]*)")?`).FindAllStringSubmatch(main, -1) {
		if m[1] != "section" {
			continue
		}
		if m[3] == "" {
			t.Fatalf("a section without an id:\n%s", main)
		}
		ids = append(ids, m[3])
	}
	if got := strings.Join(ids, ","); got != "run-head,outcome,run-questions,timeline,batches,plan,events,run-containers,containers,report,purge" {
		t.Fatalf("sections %s", got)
	}
	if again := f.page(t, "/runs/"+f.ids[0]); !strings.Contains(again, `<details id="events-list">`) {
		t.Fatal("the events list has no stable id")
	}
}

func TestRefreshScriptKeepsState(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile(filepath.Join("static", "app.js"))
	if err != nil {
		t.Fatal(err)
	}
	js := string(b)
	// Asserted on the code where no script runtime is there: the swap goes by section, compares against
	// what the server last sent, restores every details element's open state and the scroll position.
	for _, want := range []string{"function swapParts(cur, fresh, served)", "if (served[id] === steady(html)) { return; }",
		"querySelectorAll('details')", "d.open = open[k]", "var y = window.scrollY;", "window.scrollTo(0, y);",
		"swapParts(document.getElementById('main'), fresh, served)"} {
		if !strings.Contains(js, want) {
			t.Fatalf("app.js lacks %q", want)
		}
	}
	if strings.Contains(js, "document.getElementById('main').innerHTML = fresh.innerHTML") {
		t.Fatal("app.js still replaces the whole page on every refresh")
	}
	abs, err := filepath.Abs(filepath.Join("static", "app.js"))
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(t.TempDir(), "swap_test.js")
	if err := os.WriteFile(script, []byte(swapTestJS), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := nodetest.Run(t, "", script, abs)
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("node: %v\n%s", err, out)
	}
}

// swapTestJS runs app.js's swapParts on two versions of a run page, on a small stand-in for the DOM: an
// element's html is a string, its children the <section id> blocks in it, its details the <details> tags.
const swapTestJS = `
'use strict';
const assert = require('assert');
const { swapParts, remember } = require(process.argv[2]);

class Details {
  constructor(id, open) { this.id = id; this.open = open; }
}
class El {
  constructor(id, html) { this.id = id; this.sets = 0; this.innerHTML = html; this.sets = 0; }
  set innerHTML(h) {
    this.sets++;
    this._h = h;
    this.children = [];
    const re = /<section id="([^"]*)">([\s\S]*?)<\/section>/g;
    let m;
    while ((m = re.exec(h)) !== null) { this.children.push(new El(m[1], m[2])); }
    this._details = [];
    if (this.children.length === 0) {
      const dre = /<details( id="([^"]*)")?( open)?>/g;
      while ((m = dre.exec(h)) !== null) { this._details.push(new Details(m[2] || '', !!m[3])); }
    }
  }
  get innerHTML() { return this._h; }
  querySelectorAll(sel) {
    assert.strictEqual(sel, 'details');
    if (this.children.length === 0) { return this._details; }
    return [].concat(...this.children.map((c) => c.querySelectorAll(sel)));
  }
}

const page = (head, batches, events, extra) =>
  '<section id="run-head">' + head + '</section>' +
  '<section id="batches"><details id="b1"></details>' + batches + '</section>' +
  '<section id="events"><details id="events-list"></details><details></details>' + events + '</section>' + (extra || '');

const cur = new El('main', page('running 1m', 'pkg 1.1 running', '10 events'));
const served = {};
remember(cur, served);
const [head, batches, events] = cur.children;

// The reader opens the events list, the unnamed details beside it and the batch's details.
cur.querySelectorAll('details').forEach((d) => { d.open = true; });

// A refresh where the head and the events changed and the batches did not.
let changed = swapParts(cur, new El('main', page('running 2m', 'pkg 1.1 running', '12 events')), served);
assert.deepStrictEqual(changed, ['run-head', 'events']);
assert.strictEqual(cur.children[1], batches, 'the unchanged section is the same element');
assert.strictEqual(batches.sets, 0, 'the unchanged section was not touched');
assert.strictEqual(head.sets, 1);
assert.strictEqual(events.sets, 1);
assert.ok(events.innerHTML.includes('12 events'));
assert.deepStrictEqual(events.querySelectorAll('details').map((d) => d.open), [true, true], 'the events stay open');
assert.strictEqual(batches.querySelectorAll('details')[0].open, true);

// The same page again changes nothing, though the reader's open details differ from what was served.
changed = swapParts(cur, new El('main', page('running 2m', 'pkg 1.1 running', '12 events')), served);
assert.deepStrictEqual(changed, []);

// A page with another set of sections is replaced whole, and what was open stays open.
changed = swapParts(cur, new El('main', page('finished', 'pkg 1.1 done', '13 events', '<section id="purge">p</section>')), served);
assert.deepStrictEqual(changed, ['*']);
assert.ok(cur.querySelectorAll('details').every((d) => d.open), 'every details stays open after a whole swap');
assert.deepStrictEqual(Object.keys(served).sort(), ['batches', 'events', 'purge', 'run-head']);

// A section the server sends empty and a script filled (the containers panel) keeps what the script put in
// through a whole swap, and its served html stays empty, so the next refresh leaves it alone.
const withPanel = (head, extra) => page(head, 'pkg 1.1 done', '13 events', '<section id="containers"></section>' + (extra || ''));
swapParts(cur, new El('main', withPanel('finished')), served);
const panel = () => cur.children.find((c) => c.id === 'containers');
panel().innerHTML = 'panel filled by its script';
changed = swapParts(cur, new El('main', withPanel('finished', '<section id="purge">p</section>')), served);
assert.deepStrictEqual(changed, ['*']);
assert.strictEqual(panel().innerHTML, 'panel filled by its script', 'the filled section was blanked');
assert.strictEqual(served.containers, '');
changed = swapParts(cur, new El('main', withPanel('finished', '<section id="purge">p</section>')), served);
assert.deepStrictEqual(changed, []);
assert.strictEqual(panel().innerHTML, 'panel filled by its script');
console.log('ok');
`
