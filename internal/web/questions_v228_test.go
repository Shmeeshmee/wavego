package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/flow"
	"github.com/Shmeeshmee/wavego/internal/hidden"
	"github.com/Shmeeshmee/wavego/internal/nodetest"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
	"github.com/Shmeeshmee/wavego/internal/tickets"
)

// boardInbox is an inbox whose Answer refuses the ids of refuseIDs, with flows beside it.
type boardInbox struct {
	fakeInbox
	refuseIDs map[string]string
	flows     []flow.State
}

func (f *boardInbox) AnswerQuestion(ctx context.Context, r core.AnswerRequest) (core.AnswerResult, error) {
	if why := f.refuseIDs[r.ID]; why != "" {
		return core.AnswerResult{}, errors.New(why)
	}
	return f.fakeInbox.AnswerQuestion(ctx, r)
}

func (f *boardInbox) FlowRepos() ([]FlowRepo, error)         { return nil, nil }
func (f *boardInbox) ListFlows(string) ([]flow.State, error) { return f.flows, nil }
func (f *boardInbox) CreateFlow(context.Context, flow.CreateIn) (flow.CreateOut, error) {
	return flow.CreateOut{}, errors.New("not here")
}
func (f *boardInbox) StopFlow(string) (string, error) { return "", errors.New("not here") }
func (f *boardInbox) ResumeFlow(context.Context, string) (string, error) {
	return "", errors.New("not here")
}

// setupBoard is a page over the runs of storetest.Seed (0 and 1 of alpha, 2 and 3 of beta, 3 running), five days
// after the last, with something that can be removed and these questions.
func setupBoard(t *testing.T, list func(ids []string, now time.Time) []core.Question) (actServer, *boardInbox, hidden.Store, []string) {
	t.Helper()
	home := t.TempDir()
	ids := storetest.Seed(t, home)
	st, err := store.OpenWith(home, store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := tickets.Save(home, "alpha", core.Ticket{Repo: storetest.RepoA, Number: 10042, Key: "APP-12", Source: core.TicketSourceJira,
		Title: "Sort the list by name", State: core.TicketQuestion}); err != nil {
		t.Fatal(err)
	}
	now := storetest.Start.Add(14 * 24 * time.Hour)
	in := &boardInbox{fakeInbox: fakeInbox{did: "recorded", list: list(ids, now)}, refuseIDs: map[string]string{}}
	hs := hidden.Store{Home: home}
	s, err := New(Options{Store: st, Token: testToken, Control: in, Hidden: hs, Clock: core.NewFakeClock(now)})
	if err != nil {
		t.Fatal(err)
	}
	return actServer{s}, in, hs, ids
}

func boardQuestions(ids []string, now time.Time) []core.Question {
	old, recent := now.Add(-73*time.Hour), now.Add(-71*time.Hour)
	d := func(run string, n string, asked time.Time) core.Question {
		return core.Question{ID: "d:" + run + ":1.1:" + n, Kind: core.QuestionDefault, Project: "alpha", Run: run, Pkg: "1.1", Text: "Default " + n, Asked: asked}
	}
	return []core.Question{
		{ID: "p:" + ids[3] + ":3.1", Kind: core.QuestionPackage, Blocking: true, Project: "beta", Run: ids[3], Pkg: "3.1", Asked: old,
			Text: "1. Keep the old flag?\nIt is in the docs.\n2. Which name?"},
		{ID: "f:flow-1:v1", Kind: core.QuestionFlow, Blocking: true, Project: "alpha", Text: "the land waits", Asked: old},
		{ID: "t:alpha:10042", Kind: core.QuestionTicket, Blocking: true, Project: "alpha", Issue: 10042, Text: "Which order?", Asked: old},
		{ID: "s:" + ids[2], Kind: core.QuestionStopped, Blocking: true, Project: "beta", Run: ids[2], Text: "The run stopped.",
			Cause: "The plan names a field that is gone.", NextStep: "Fix this first.\n\n1. Rename it\n   in api.go", Asked: recent},
		d(ids[0], "1", old), d(ids[1], "1", recent), d(ids[0], "3", old),
	}
}

func (a actServer) questions(t *testing.T, query string) QuestionsPage {
	t.Helper()
	var p QuestionsPage
	rec := a.do("GET", "/api/questions"+query, "", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || rec.Code != http.StatusOK || p.Error != "" {
		t.Fatalf("api: %d %s", rec.Code, rec.Body)
	}
	return p
}

func rowIDs(rows []QuestionRow) (out []string) {
	for _, r := range rows {
		out = append(out, r.ID)
	}
	return out
}

func TestQuestionsByRun(t *testing.T) {
	t.Parallel()
	a, in, _, ids := setupBoard(t, boardQuestions)
	in.flows = []flow.State{
		{Meta: flow.Meta{ID: "flow-1", Name: "Tidy board", Project: "alpha", Plans: []string{"v1"}}, Status: flow.FlowRunning,
			Plans: []flow.PlanState{{Name: "v1", State: flow.PlanStuck, Run: ids[2]}}},
		{Meta: flow.Meta{ID: "flow-0", Name: "Done", Project: "alpha"}, Status: flow.FlowFinished, Plans: []flow.PlanState{{Run: ids[2], State: flow.PlanStuck}}},
	}
	p := a.questions(t, "")
	if len(p.Groups) != 2 || p.Groups[0].Run != ids[1] || p.Groups[0].Count != 1 || p.Groups[1].Run != ids[0] || p.Groups[1].Count != 2 ||
		p.Groups[1].Heading.Title == "" || p.Groups[1].Heading.Project != "alpha" {
		t.Errorf("groups %+v", p.Groups)
	}
	if it := p.Waiting[0].Items; !slices.Equal(it, []string{"Keep the old flag?\nIt is in the docs.", "Which name?"}) {
		t.Errorf("items %q", it)
	}
	if h := p.Waiting[2].Heading; h.Title != "Sort the list by name" {
		t.Errorf("ticket heading %+v", h)
	}
	page := a.do("GET", "/questions", "", "").Body.String()
	for _, want := range []string{
		`<details id="q-run-` + ids[0] + `"><summary>`,
		`data-bulk="confirm" data-ids="[&#34;d:` + ids[0] + `:1.1:1&#34;,&#34;d:` + ids[0] + `:1.1:3&#34;]" hidden>Yes, confirm 2 defaults</button>`,
		`Yes, remove 3 questions</button>`,
		`<dd class="triage-cause">The plan names a field that is gone.</dd>`,
		"<dd class=\"triage-next\">Fix this first.\n\n1. Rename it\n   in api.go</dd>",
		`The flow <strong>Tidy board</strong> waits for this run.`,
		`Resume continues the work that is left; what you write goes to its sessions.`,
		"<li>Keep the old flag?\nIt is in the docs.</li>",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	// The run page's part has its one group open.
	if frag := a.do("GET", "/questions?part=list&run="+ids[0], "", "").Body.String(); !strings.Contains(frag, `<details id="q-run-`+ids[0]+`" open>`) {
		t.Error("the group of one run is closed on its page")
	}
}

// TestQuestionsRemoveButtons: Remove is on ticket, stopped and default questions only, "Remove all" takes the
// defaults, "Remove old ones" the tickets and stopped runs asked more than three days ago.
func TestQuestionsRemoveButtons(t *testing.T) {
	t.Parallel()
	a, _, _, ids := setupBoard(t, boardQuestions)
	req, _ := http.NewRequest("GET", "/questions", nil)
	p := a.s.questionsView(req)
	for _, r := range append(p.Waiting, p.Review...) {
		if want := r.Kind != "package" && r.Kind != "flow"; (r.Remove != nil) != want {
			t.Errorf("%s: remove %+v", r.ID, r.Remove)
		}
	}
	if p.RemoveOld == nil || !slices.Equal(p.RemoveOld.IDs, []string{"t:alpha:10042"}) {
		t.Errorf("old ones %+v", p.RemoveOld)
	}
	if p.RemoveAll == nil || !slices.Equal(p.RemoveAll.IDs, rowIDs(p.Review)) || p.Groups[0].Remove == nil ||
		!slices.Equal(p.Groups[0].Remove.IDs, []string{"d:" + ids[1] + ":1.1:1"}) {
		t.Errorf("all %+v", p.RemoveAll)
	}
	b := inboxServer(t, &fakeInbox{list: someQuestions()}) // a page that cannot remove things
	if page := b.do("GET", "/questions", "", "").Body.String(); strings.Contains(page, "data-remove=") || strings.Contains(page, `data-bulk="hide"`) {
		t.Error("Remove is drawn on a page that cannot remove")
	}
}

// TestQuestionsHidden: removed questions, and those of a removed run or ticket, are left out of the lists and of
// the badge's count; what a package or a flow waits on, and a run that is active, stays.
func TestQuestionsHidden(t *testing.T) {
	t.Parallel()
	a, in, hs, ids := setupBoard(t, boardQuestions)
	in.list = append(in.list, core.Question{ID: "d:" + ids[3] + ":3.1:1", Kind: core.QuestionDefault, Project: "beta", Run: ids[3], Text: "x"})
	hide := func(items ...hidden.Item) {
		t.Helper()
		for _, it := range items {
			if err := hs.Hide(time.Now(), "page", hidden.Entry{Item: it}); err != nil {
				t.Fatal(err)
			}
		}
	}
	hide(hidden.Item{Kind: hidden.Question, ID: "d:" + ids[0] + ":1.1:1"}, hidden.Item{Kind: hidden.Question, ID: "p:" + ids[3] + ":3.1"},
		hidden.Item{Kind: hidden.Question, ID: "f:flow-1:v1"}, hidden.Item{Kind: hidden.Run, ID: ids[2]}, hidden.Item{Kind: hidden.Run, ID: ids[1]},
		hidden.Item{Kind: hidden.Run, ID: ids[3]}, hidden.Item{Kind: hidden.Ticket, Project: "alpha", ID: "jira:APP-12"})
	p := a.questions(t, "")
	if got, want := rowIDs(p.Waiting), []string{"p:" + ids[3] + ":3.1", "f:flow-1:v1"}; !slices.Equal(got, want) || p.Blocking != 2 {
		t.Errorf("waiting %q, blocking %d; want %q", got, p.Blocking, want)
	}
	if got, want := rowIDs(p.Review), []string{"d:" + ids[0] + ":1.1:3", "d:" + ids[3] + ":3.1:1"}; !slices.Equal(got, want) {
		t.Errorf("review %q, want %q", got, want)
	}
	if p.Removed.Count != 1 {
		t.Errorf("removed %+v", p.Removed)
	}
	if page := a.do("GET", "/questions", "", "").Body.String(); !strings.Contains(page, `<a href="/removed?kind=question">1 removed</a>`) {
		t.Error("the page does not say what is removed")
	}
}

func TestQuestionsConfirm(t *testing.T) {
	t.Parallel()
	a, in, _, ids := setupBoard(t, boardQuestions)
	one, two, three := "d:"+ids[0]+":1.1:1", "d:"+ids[1]+":1.1:1", "d:"+ids[0]+":1.1:3"
	in.refuseIDs[two] = "refused: " + two + " is closed: it was confirmed"
	post := func(body string) (int, string) {
		rec := a.do("POST", "/api/questions/confirm", testToken, body)
		return rec.Code, rec.Body.String()
	}
	b, _ := json.Marshal(map[string][]string{"ids": {one, two, "f:flow-1:v1", three, one}})
	code, out := post(string(b))
	var got struct {
		Done    []string
		Refused []confirmRefused
		Status  string
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || code != http.StatusOK {
		t.Fatalf("%d %s", code, out)
	}
	if !slices.Equal(got.Done, []string{one, three}) || len(got.Refused) != 2 || got.Refused[0].ID != two || got.Refused[1].ID != "f:flow-1:v1" ||
		!strings.HasPrefix(got.Status, "Confirmed 2 defaults. 2 refused: ") {
		t.Errorf("answer %s", out)
	}
	if len(in.asked) != 2 || in.asked[0] != (core.AnswerRequest{ID: one, Verdict: core.ConfirmVerdict, By: core.AnsweredByPage}) {
		t.Errorf("asked %+v", in.asked)
	}
	for _, bad := range []string{`{}`, `[]`, `nope`} {
		if code, out := post(bad); code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", bad, code, out)
		}
	}
	if rec := a.do("POST", "/api/questions/confirm", "", string(b)); rec.Code != http.StatusForbidden || len(in.asked) != 2 {
		t.Errorf("without the token: %d", rec.Code)
	}
}

func TestSeveralQuestions(t *testing.T) {
	for in, want := range map[string][]string{
		"Which name?":              nil,
		"1. Which name?":           nil,
		"One question\nof 2 lines": {"One question", "of 2 lines"},
		"1. A?\n\n2) B?\n   more":  {"A?", "B?\n   more"},
	} {
		if got := severalQuestions(in); !slices.Equal(got, want) {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// TestQuestionsBulkScript drives a button for several questions in a small fake document: the first click shows
// the second button, which sends every id and says what was refused; confirmed rows go, and a removal goes through remove.js.
func TestQuestionsBulkScript(t *testing.T) {
	path, err := filepath.Abs(filepath.Join("static", "questions.js"))
	if err != nil {
		t.Fatal(err)
	}
	out, err := nodetest.Run(t, "", "-e", bulkNodeTest, path)
	if err != nil || !strings.Contains(out, "bulk ok") {
		t.Fatalf("node: %v\n%s", err, out)
	}
}

const bulkNodeTest = `
const assert = require('assert');
const path = process.argv[1];
const q = require(path);
assert.deepStrictEqual(q.idsOf('["a","",3,"b"]'), ['a', 'b']);
assert.deepStrictEqual(q.idsOf('nope'), []);
assert.deepStrictEqual(q.chunks([1, 2, 3], 2), [[1, 2], [3]]);
assert.strictEqual(q.bulkText('confirm', 1, []), 'Confirmed 1 question.');
assert.strictEqual(q.bulkText('hide', 2, [{error: 'it runs'}]), 'Removed 2 questions. 1 refused: it runs');

function el(cls, attrs, parent) {
  const has = new Set((cls || '').split(' '));
  const e = {attrs: attrs || {}, parent, children: [], textContent: '', hidden: false, disabled: false, handlers: {},
    classList: {contains: c => has.has(c), add: c => has.add(c)}};
  e.getAttribute = k => (k in e.attrs ? e.attrs[k] : null);
  e.setAttribute = (k, v) => { e.attrs[k] = v; };
  e.closest = sel => { let x = e; while (x && !x.classList.contains(sel.slice(1))) { x = x.parent; } return x || null; };
  e.querySelector = sel => e.children.find(c => c.classList.contains(sel.slice(1))) || null;
  e.appendChild = c => { e.children.push(c); };
  e.addEventListener = (k, fn) => { e.handlers[k] = fn; };
  if (parent) { parent.children.push(e); }
  return e;
}
const ids = []; for (let i = 0; i < 501; i++) { ids.push('d:r1:1.1:' + (i + 1)); }
const box = el('q-bulk');
const ask = el('q-ask', {}, box), yes = el('q-bulk-do', {'data-bulk': 'confirm', 'data-ids': JSON.stringify(ids)}, box), line = el('q-bulk-result', {}, box);
yes.hidden = true; ask.nextElementSibling = yes;
const row = el('question'), kept = el('question');
const on = {};
global.document = {addEventListener: (k, fn) => { on[k] = fn; }, querySelector: () => ({getAttribute: () => 'tok'}), querySelectorAll: () => [],
  getElementById: id => (id === ids[0] ? row : id === ids[1] ? kept : null), createElement: () => el(''), body: {getAttribute: () => null}};
const removed = [];
let removal = items => Promise.resolve({done: items, refused: []});
global.window = {wavego: {removeItems: items => { removed.push(items); return removal(items); }}};
global.setTimeout = () => {};
const posts = [];
global.fetch = (url, opt) => {
  let body = {blocking: 0};
  if (opt.method === 'POST') {
    const b = JSON.parse(opt.body);
    posts.push({url, b, token: opt.headers['X-Wavego-Token']});
    body = {done: b.ids.filter(i => i !== ids[1]), refused: b.ids.filter(i => i === ids[1]).map(i => ({id: i, error: 'it is gone'}))};
  }
  return Promise.resolve({ok: true, status: 200, json: () => Promise.resolve(body)});
};
delete require.cache[path];
require(path);
const wait = async () => { for (let i = 0; i < 10; i++) { await new Promise(r => setImmediate(r)); } };
(async () => {
  on.click({target: ask});
  assert.strictEqual(yes.hidden, false);
  assert.strictEqual(posts.length, 0);
  on.click({target: yes});
  await wait();
  assert.deepStrictEqual(posts.map(p => p.b.ids.length), [200, 200, 101]);
  assert.strictEqual(posts[0].url, '/api/questions/confirm');
  assert.strictEqual(posts[0].token, 'tok');
  assert.strictEqual(line.textContent, 'Confirmed 500 questions. 1 refused: it is gone');
  assert.strictEqual(row.hidden, true);
  assert.strictEqual(kept.hidden, false);
  assert.strictEqual(yes.hidden, true);

  yes.attrs = {'data-bulk': 'hide', 'data-ids': JSON.stringify(ids.slice(0, 2))};
  on.click({target: yes});
  await wait();
  assert.deepStrictEqual(removed, [[{kind: 'question', project: '', id: ids[0]}, {kind: 'question', project: '', id: ids[1]}]]);
  assert.strictEqual(posts.length, 3);
  assert.strictEqual(line.textContent, 'Removed 2 questions.');
  removal = () => Promise.reject(new Error('it is read only'));
  on.click({target: yes});
  await wait();
  assert.strictEqual(line.textContent, 'it is read only');
  assert.strictEqual(yes.hidden, false);
  console.log('bulk ok');
})().catch(e => { console.error(e); process.exit(1); });
`
