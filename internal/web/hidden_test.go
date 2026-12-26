package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/flow"
	"github.com/Shmeeshmee/wavego/internal/hidden"
	"github.com/Shmeeshmee/wavego/internal/nodetest"
	"github.com/Shmeeshmee/wavego/internal/planstore"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
	"github.com/Shmeeshmee/wavego/internal/tickets"
)

// hiddenCtl is a Control with flows and an inbox.
type hiddenCtl struct {
	*fakeFlows
	qs []core.Question
}

func (c hiddenCtl) ListQuestions(context.Context, bool) ([]core.Question, error) { return c.qs, nil }
func (hiddenCtl) AnswerQuestion(context.Context, core.AnswerRequest) (core.AnswerResult, error) {
	return core.AnswerResult{}, errors.New("not here")
}

type hiddenFix struct {
	actServer
	done, running, planRun string // run ids
	flows                  *fakeFlows
	store                  hidden.Store
}

const pA = storetest.ProjectA

// hiddenServer has one of everything that can and cannot be removed.
func hiddenServer(t *testing.T) *hiddenFix {
	t.Helper()
	st := openTestStore(t)
	f := &hiddenFix{flows: newFakeFlows(), store: hidden.Store{Home: st.Home()}}
	meta := func(id string) flow.Meta {
		return flow.Meta{ID: id, Name: "name of " + id, Project: pA, Repo: storetest.RepoA}
	}
	for _, status := range []string{"finished", "stopped", "running", "stopping"} {
		f.flows.list = append(f.flows.list, flow.State{Meta: meta("f-" + status), Status: status})
	}
	ctl := hiddenCtl{fakeFlows: f.flows}
	for _, k := range []core.QuestionKind{core.QuestionTicket, core.QuestionDefault, core.QuestionStopped, core.QuestionPackage, core.QuestionFlow} {
		ctl.qs = append(ctl.qs, core.Question{ID: "q-" + string(k), Kind: k, Project: pA, Text: "Should it\nask <b>this</b>?"})
	}
	f.actServer = newActServer(t, st, ctl)
	f.s.hidden = f.store
	end := ev(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunFinished})
	f.done = startedRun(t, st, "dn", core.RunKindPlan, end).ID()
	f.running = startedRun(t, st, "ru", core.RunKindPlan).ID()
	pr := startedRun(t, st, "pl", core.RunKindPlan)
	setRunSource(t, pr, core.PlanStore, "busy")
	f.planRun = pr.ID()
	f.s.plans = fakePlans{pA: {{Name: "v1", Title: pA + " v1: a plan about titles"}, {Name: "busy"}}}
	if err := tickets.Save(st.Home(), pA, core.Ticket{Repo: storetest.RepoA, Number: 19, Title: "A ticket", State: core.TicketPicked}); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *hiddenFix) post(t *testing.T, action string, items ...hidden.Item) HiddenAnswer {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"action": action, "items": items})
	rec := f.do("POST", "/api/hidden", testToken, string(b))
	var a HiddenAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%s: %d %s", action, rec.Code, rec.Body)
	}
	return a
}

// TestHiddenRules: every kind can be removed with its title from wavego's own data; everything active, a question
// something waits on, and what does not exist is refused with its reason; a mixed list does what it can.
func TestHiddenRules(t *testing.T) {
	t.Parallel()
	f := hiddenServer(t)
	good := []hidden.Item{{Kind: hidden.Run, ID: f.done}, {Kind: hidden.Flow, ID: "f-finished"}, {Kind: hidden.Flow, ID: "f-stopped"},
		{Kind: hidden.Plan, Project: pA, ID: "v1"}, {Kind: hidden.Ticket, Project: pA, ID: "github:19"},
		{Kind: hidden.Question, ID: "q-ticket"}, {Kind: hidden.Question, ID: "q-default"}, {Kind: hidden.Question, ID: "q-stopped"}}
	bad := []struct {
		it  hidden.Item
		why string
	}{
		{hidden.Item{Kind: hidden.Run, ID: f.running}, "is running"},
		{hidden.Item{Kind: hidden.Flow, ID: "f-running"}, "is running"},
		{hidden.Item{Kind: hidden.Flow, ID: "f-stopping"}, "is stopping"},
		{hidden.Item{Kind: hidden.Plan, Project: pA, ID: "busy"}, f.planRun},
		{hidden.Item{Kind: hidden.Question, ID: "q-package"}, "package waits"},
		{hidden.Item{Kind: hidden.Question, ID: "q-flow"}, "flow waits"},
		{hidden.Item{Kind: hidden.Run, ID: "nope"}, "no such run"},
		{hidden.Item{Kind: hidden.Flow, ID: "nope"}, "no such flow"},
		{hidden.Item{Kind: hidden.Plan, Project: pA, ID: "nope"}, "no such stored plan"},
		{hidden.Item{Kind: hidden.Plan, Project: "../..", ID: "v1"}, "no such project"},
		{hidden.Item{Kind: hidden.Ticket, Project: pA, ID: "github:20"}, "no such ticket"},
		{hidden.Item{Kind: hidden.Ticket, Project: "other", ID: "github:19"}, "no such ticket"},
		{hidden.Item{Kind: hidden.Question, ID: "nope"}, "no such open question"},
		{hidden.Item{Kind: "branch", ID: "main"}, "not a kind"},
	}
	items := append([]hidden.Item{good[0]}, good...) // one twice
	for _, b := range bad {
		items = append(items, b.it)
	}
	a := f.post(t, "hide", items...)
	if len(a.Done) != len(good) || a.Status != "Removed 1 run, 2 flows, 1 stored plan, 1 ticket and 3 questions from the board." {
		t.Errorf("done %+v, status %q", a.Done, a.Status)
	}
	if len(a.Refused) != len(bad) {
		t.Fatalf("refused %+v", a.Refused)
	}
	for i, b := range bad {
		if r := a.Refused[i]; r.Item != b.it || !strings.Contains(r.Error, b.why) {
			t.Errorf("%+v: refused with %+v, want %q", b.it, r, b.why)
		}
	}
	set, err := f.store.Load()
	if err != nil || len(set.List()) != len(good) {
		t.Fatalf("the store holds %+v, %v", set.List(), err)
	}
	titles := map[string]string{"f-finished": "name of f-finished", "v1": "A plan about titles", "github:19": "A ticket", "q-ticket": "Should it ask <b>this</b>?"}
	for _, e := range set.List() {
		if e.By != "page" || e.Title == "" || e.Project != pA || titles[e.ID] != "" && e.Title != titles[e.ID] {
			t.Errorf("kept %+v", e)
		}
	}
	if a := f.post(t, "restore", good...); a.Status != "Restored 1 run, 2 flows, 1 stored plan, 1 ticket and 3 questions to the board." {
		t.Errorf("restore: %q", a.Status)
	}
	if set, _ := f.store.Load(); len(set.List()) != 0 {
		t.Errorf("left after restore: %+v", set.List())
	}
	if a := f.post(t, "hide", bad[0].it); a.Status != "Nothing was removed." || a.Done == nil {
		t.Errorf("only a refused item: %+v", a)
	}
}

// TestHiddenPostRefusals: no token, another origin, a body that does not read and too many items do nothing.
func TestHiddenPostRefusals(t *testing.T) {
	t.Parallel()
	f := hiddenServer(t)
	body := `{"action":"hide","items":[{"kind":"run","id":"` + f.done + `"}]}`
	many := `{"action":"hide","items":[` + strings.TrimSuffix(strings.Repeat(`{"kind":"run","id":"`+f.done+`"},`, maxHiddenItems+1), ",") + `]}`
	for _, c := range []struct {
		what, token, body string
		code              int
	}{
		{"no token", "", body, 403}, {"a wrong token", "x", body, 403}, {"no JSON", testToken, "x", 400},
		{"another action", testToken, `{"action":"delete","items":[{"kind":"run","id":"x"}]}`, 400},
		{"no item", testToken, `{"action":"hide"}`, 400}, {"too many", testToken, many, 400},
	} {
		if rec := f.do("POST", "/api/hidden", c.token, c.body); rec.Code != c.code || !strings.Contains(rec.Body.String(), `"error"`) {
			t.Errorf("%s: %d %s", c.what, rec.Code, rec.Body)
		}
	}
	req := httptest.NewRequest("POST", "http://127.0.0.1:7878/api/hidden", strings.NewReader(body))
	req.Header.Set(TokenHeader, testToken)
	req.Header.Set("Origin", "http://evil.example")
	rec := httptest.NewRecorder()
	if f.s.ServeHTTP(rec, req); rec.Code != 403 {
		t.Errorf("another origin: %d", rec.Code)
	}
	if set, _ := f.store.Load(); len(set.List()) != 0 {
		t.Errorf("a refused write removed %+v", set.List())
	}
	f.s.hidden = nil
	if rec := f.do("POST", "/api/hidden", testToken, body); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("without a store: %d", rec.Code)
	}
}

// TestRemovedPage: the tabs with their counts, the entries with heading, time, origin and Restore; what is active
// again, or a plan put again, is not there.
func TestRemovedPage(t *testing.T) {
	t.Parallel()
	f := hiddenServer(t)
	page := func(path string) string {
		rec := f.do("GET", path, "", "")
		if rec.Code != 200 {
			t.Fatalf("%s: %d", path, rec.Code)
		}
		return rec.Body.String()
	}
	if b := page("/removed"); !strings.Contains(b, "Nothing is removed.") || strings.Contains(b, "data-restore") {
		t.Errorf("the empty page:\n%s", b)
	}
	f.post(t, "hide", hidden.Item{Kind: hidden.Flow, ID: "f-finished"}, hidden.Item{Kind: hidden.Flow, ID: "f-stopped"},
		hidden.Item{Kind: hidden.Plan, Project: pA, ID: "v1"}, hidden.Item{Kind: hidden.Question, ID: "q-ticket"})
	b := page("/removed") // the first kind that has any
	for _, want := range []string{"nothing was deleted, and every number still counts it", `<a href="/removed?kind=run">Runs <span class="tally">0</span></a>`,
		`<a href="/removed?kind=flow" class="here" aria-current="page">Flows <span class="tally">2</span></a>`,
		`<a class="heading-title" href="/flows?flow=f-stopped">name of f-stopped</a>`, `data-restore="flow"`, `data-restore-all="flow" data-confirm="Restore all 2 flows?"`,
		`<td>this page</td>`, `<time class="ago"`} {
		if !strings.Contains(b, want) {
			t.Errorf("no %q in\n%s", want, b)
		}
	}
	if b := page("/removed?kind=question"); !strings.Contains(b, "Should it ask &lt;b&gt;this&lt;/b&gt;?") || strings.Contains(b, "data-restore-all") {
		t.Errorf("the questions:\n%s", b)
	}
	if b := page("/removed?kind=run"); !strings.Contains(b, "No runs are removed.") {
		t.Errorf("a kind with nothing:\n%s", b)
	}
	f.flows.list[1].Status = "running"
	f.s.plans = fakePlans{pA: []planstore.Info{{Name: "v1", PutAt: time.Now().Add(time.Hour)}}}
	var p RemovedPage
	if err := json.Unmarshal([]byte(page("/api/removed")), &p); err != nil {
		t.Fatal(err)
	}
	if p.Total != 2 || p.Kind != hidden.Flow || len(p.Rows) != 1 || p.Rows[0].ID != "f-finished" || p.Rows[0].Kind != hidden.Flow {
		t.Errorf("after a resume and a new put: %+v", p)
	}
}

// TestRemoveScript drives remove.js on a small DOM: remove and undo, a refusal, a row a late refresh brings back,
// the bar of picked rows, and Restore all with its second click.
func TestRemoveScript(t *testing.T) {
	t.Parallel()
	from, to := strings.Index(filterbarNodeTest, "const VOID ="), strings.Index(filterbarNodeTest, "const doc = {")
	if from < 0 || to < from {
		t.Fatal("the small DOM of filterbar_test.go moved")
	}
	script := filepath.Join(t.TempDir(), "remove_test.js")
	if err := os.WriteFile(script, []byte("'use strict';\nconst assert = require('assert');\n"+filterbarNodeTest[from:to]+removeNodeTest), 0o644); err != nil {
		t.Fatal(err)
	}
	abs, err := filepath.Abs(filepath.Join("static", "remove.js"))
	if err != nil {
		t.Fatal(err)
	}
	if out, err := nodetest.Run(t, "", script, abs); err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("node: %v\n%s", err, out)
	}
}

const removeNodeTest = `
const doc = { activeElement: null, listeners: {}, parentNode: null, nodeType: 9 };
doc.addEventListener = (t, fn) => { (doc.listeners[t] = doc.listeners[t] || []).push(fn); };
doc.createElement = t => new El(doc, t);
const row = id => '<tr data-removable id="' + id + '"><td><input type="checkbox" data-pick="run" data-project="p" data-id="' + id + '"></td>' +
  '<td><button data-remove="run" data-project="p" data-id="' + id + '">Remove</button></td></tr>';
const body = parse(doc, '<table><tbody id="rows">' + row('a') + row('b') + row('c') + '</tbody></table>' +
  '<ul><li data-removable id="x"><button data-restore="flow" data-id="x">Restore</button></li><li data-removable id="y"><button data-restore="flow" data-id="y">Restore</button></li></ul>' +
  '<p><button id="all" data-restore-all="flow" data-confirm="Sure?">Restore all</button></p>');
body.parentNode = doc;
doc.body = body;
doc.querySelectorAll = s => body.querySelectorAll(s);
const $ = id => body.querySelector('#' + id);
const posts = [];
let refuse = {}, down = false;
const timers = [];
global.setTimeout = fn => { timers.push(fn); return timers.length; };
global.clearTimeout = n => { timers[n - 1] = null; };
let changed = null;
global.MutationObserver = class { constructor(fn) { changed = fn; } observe() {} };
global.window = { wavego: { postJSON(p, b) {
  posts.push([p, b.action, b.items.map(i => i.kind + ':' + i.project + ':' + i.id).join(' ')]);
  if (down) { return Promise.reject(new TypeError('Failed to fetch')); }
  return Promise.resolve({ done: b.items.filter(i => !refuse[i.id]), refused: b.items.filter(i => refuse[i.id]).map(i => ({ kind: i.kind, id: i.id, error: refuse[i.id] })), status: '' });
} } };
global.document = doc;
const { keyOf, chunks } = require(process.argv[2]);
const settle = async () => { for (let i = 0; i < 30; i++) { await null; } };
const btn = id => $(id).querySelector('[data-remove]') || $(id).querySelector('[data-restore]');
const lines = () => body.querySelectorAll('.removed-line').map(l => l.textContent);
(async () => {
  assert.strictEqual(keyOf({ kind: 'run', project: 'p', id: '1' }), keyOf({ kind: 'run', id: '1' }));
  assert.notStrictEqual(keyOf({ kind: 'plan', project: 'p', id: '1' }), keyOf({ kind: 'plan', project: 'q', id: '1' }));
  assert.deepStrictEqual(chunks([1, 2, 3], 2), [[1, 2], [3]]);

  // remove, the late refresh, undo
  btn('a').focus();
  const ev = fire(btn('a'), 'click');
  assert.ok(ev.defaultPrevented, 'a button in a summary does not open it');
  await settle();
  assert.deepStrictEqual(posts.pop(), ['/api/hidden', 'hide', 'run:p:a']);
  assert.ok($('a').hidden);
  assert.deepStrictEqual(lines(), ['Removed. Undo']);
  assert.strictEqual(doc.activeElement.textContent, 'Undo');
  const late = parse(doc, '<table>' + row('a') + '</table>').querySelector('tr');
  late.id = 'late';
  $('rows').appendChild(late);
  changed();
  assert.ok(late.hidden, 'a refresh from before the removal does not bring the row back');
  $('rows').removeChild(late);
  fire(body.querySelector('.removed-line').querySelector('button'), 'click');
  await settle();
  assert.deepStrictEqual(posts.pop(), ['/api/hidden', 'restore', 'run:p:a']);
  assert.ok(!$('a').hidden);
  assert.deepStrictEqual(lines(), []);
  changed();
  assert.ok(!$('a').hidden, 'a restored row stays');

  // the line goes after its time, with the row
  fire(btn('a'), 'click');
  await settle();
  timers[timers.length - 1]();
  assert.ok($('a') === null && lines().length === 0);

  // a refusal and a lost server are said in the row, which stays
  refuse = { b: 'The run is running.' };
  fire(btn('b'), 'click');
  await settle();
  assert.ok(!$('b').hidden && !btn('b').disabled);
  assert.strictEqual($('b').querySelector('.remove-refusal').textContent, 'The run is running.');
  down = true;
  fire(btn('b'), 'click');
  await settle();
  assert.strictEqual($('b').querySelectorAll('.remove-refusal').length, 1);
  assert.ok(/could not reach/.test($('b').querySelector('.remove-refusal').textContent));
  down = false;

  // picking rows
  const pick = id => { const c = $(id).querySelector('[data-pick]'); c.checked = true; fire(c, 'change'); return c; };
  pick('b'); pick('c');
  const bar = body.querySelector('.pick-bar');
  assert.strictEqual(bar.textContent, '2 selectedRemoveClear');
  const [go, clear] = bar.querySelectorAll('button');
  $('c').querySelector('[data-pick]').checked = false; // a refresh draws the box again, unchecked
  changed();
  assert.ok($('c').querySelector('[data-pick]').checked);
  down = true;
  fire(go, 'click');
  await settle();
  changed();
  assert.ok(/^2 selected. The page could not reach/.test(bar.textContent), bar.textContent);
  down = false;
  posts.length = 0;
  fire(go, 'click');
  await settle();
  assert.deepStrictEqual(posts, [['/api/hidden', 'hide', 'run:p:b run:p:c']]);
  assert.ok($('c').hidden && !$('b').hidden);
  assert.strictEqual(bar.textContent, '1 selectedRemoveClear');
  fire(clear, 'click');
  assert.ok(bar.hidden && !$('b').querySelector('[data-pick]').checked);

  // Restore all asks once more
  posts.length = 0;
  fire($('all'), 'click');
  await settle();
  assert.strictEqual($('all').textContent, 'Sure?');
  assert.strictEqual(posts.length, 0);
  fire($('all'), 'click');
  await settle();
  assert.deepStrictEqual(posts, [['/api/hidden', 'restore', 'flow::x flow::y']]);
  assert.ok($('x').hidden && $('y').hidden);
  console.log('ok');
})().catch(e => { console.error(e.message || 'failed'); process.exit(1); });
`
