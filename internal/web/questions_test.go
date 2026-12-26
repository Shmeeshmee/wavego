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
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/nodetest"
)

// fakeInbox is a Control that also lists and answers questions: List gives list, Answer records each request
// and answers did, or refuses with refuse.
type fakeInbox struct {
	fakeControl
	mu     sync.Mutex
	list   []core.Question
	asked  []core.AnswerRequest
	did    string
	refuse error
}

func (f *fakeInbox) ListQuestions(_ context.Context, all bool) ([]core.Question, error) {
	return f.list, nil
}

func (f *fakeInbox) AnswerQuestion(_ context.Context, r core.AnswerRequest) (core.AnswerResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, r)
	if f.refuse != nil {
		return core.AnswerResult{}, f.refuse
	}
	return core.AnswerResult{ID: r.ID, Did: f.did}, nil
}

var askedAt = time.Date(2026, 12, 15, 9, 30, 0, 0, time.UTC)

// someQuestions is one question of each kind, blocking first as List sorts them; the package question's text
// carries HTML.
func someQuestions() []core.Question {
	return []core.Question{
		{ID: "p:r1:2.1", Kind: core.QuestionPackage, Blocking: true, Project: "acme", Run: "r1", Pkg: "2.1", Asked: askedAt,
			Text: "1. Keep <script>alert(1)</script> the **old** <b>name</b>?", Default: "keep the old name"},
		{ID: "t:acme:7", Kind: core.QuestionTicket, Blocking: true, Project: "acme", Issue: 7,
			URL: "https://github.com/acme/app/issues/7", Text: "Which colour?", Asked: askedAt.Add(time.Minute)},
		{ID: "s:r2", Kind: core.QuestionStopped, Blocking: true, Project: "acme", Run: "r2", Text: "The run stopped.",
			Cause: "a test timed out", NextStep: "raise the timeout", Asked: askedAt.Add(2 * time.Minute)},
		{ID: "d:r1:2.1:1", Kind: core.QuestionDefault, Project: "acme", Run: "r1", Pkg: "2.1", Text: "Named the flag --all.",
			Asked: askedAt.Add(3 * time.Minute)},
	}
}

func inboxServer(t *testing.T, in *fakeInbox) actServer {
	t.Helper()
	var ctl Control
	if in != nil {
		ctl = in
	}
	return newActServer(t, openTestStore(t), ctl)
}

// TestQuestionsViewGroups: the view lists the questions of a fake List in their two groups, waiting first, each
// with its links, its default, a stopped run's triage and the box of its kind; the API gives the same groups and
// the blocking count.
func TestQuestionsViewGroups(t *testing.T) {
	t.Parallel()
	a := inboxServer(t, &fakeInbox{list: someQuestions()})
	rec := a.do("GET", "/questions", "", "")
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("GET /questions: %d %s", rec.Code, rec.Body)
	}
	page := rec.Body.String()
	for _, w := range []string{
		"<title>Questions - wavego</title>", `<a href="/questions" class="here" aria-current="page">Questions`,
		`<section id="q-waiting"`, `<section id="q-review"`,
		`id="p:r1:2.1"`, `<a href="/runs/r1">r1</a>`, `<a href="/runs/r1/2.1">2.1</a>`, `asked <time class="ago"`, `title="` + askedAt.In(time.Local).Format("2006-01-02 15:04:05") + `"`,
		`<span class="meta">Default:</span> keep the old name`,
		`<a href="https://github.com/acme/app/issues/7">#7</a>`,
		`<dd class="triage-cause">a test timed out</dd>`, `<dd class="triage-next">raise the timeout</dd>`, "Resume with this note",
		`data-path="/api/questions/p:r1:2.1/answer"`, `data-verdict="confirm">Confirm</button>`,
		`data-verdict="overrule" data-needs-text="1">Overrule</button>`, ">Send</button>",
		`<script src="/static/questions.js"></script>`,
	} {
		if !strings.Contains(page, w) {
			t.Errorf("the view lacks %q", w)
		}
	}
	waiting, review := strings.Index(page, `id="q-waiting"`), strings.Index(page, `id="q-review"`)
	for _, id := range []string{`id="p:r1:2.1"`, `id="t:acme:7"`, `id="s:r2"`} {
		if i := strings.Index(page, id); i < waiting || i > review {
			t.Errorf("%s is not in the group Waiting on you", id)
		}
	}
	if i := strings.Index(page, `id="d:r1:2.1:1"`); i < review {
		t.Error("the default is not in the group To review")
	}

	var p QuestionsPage
	rec = a.do("GET", "/api/questions", "", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("GET /api/questions: %d %s %v", rec.Code, rec.Body, err)
	}
	if len(p.Waiting) != 3 || len(p.Review) != 1 || p.Blocking != 3 || !p.Available ||
		p.Waiting[0].ID != "p:r1:2.1" || p.Review[0].Kind != "default" {
		t.Fatalf("api: %+v", p)
	}

	// filters: one run, one kind; the fragment is only the groups
	rec = a.do("GET", "/api/questions?run=r1", "", "")
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	if len(p.Waiting) != 1 || len(p.Review) != 1 || p.Blocking != 1 {
		t.Fatalf("api ?run=r1: %+v", p)
	}
	rec = a.do("GET", "/questions?part=list&kind=ticket", "", "")
	frag := rec.Body.String()
	if rec.Code != http.StatusOK || strings.Contains(frag, "<html") || !strings.Contains(frag, `id="t:acme:7"`) ||
		strings.Contains(frag, `id="p:r1:2.1"`) || !strings.Contains(frag, QuestionsNoneReview) {
		t.Fatalf("fragment ?kind=ticket: %d %s", rec.Code, frag)
	}
}

// TestQuestionTextIsText: HTML in a question's text, its default or a triage line is shown as text.
func TestQuestionTextIsText(t *testing.T) {
	t.Parallel()
	qs := someQuestions()
	qs[2].Cause = `<img src=x onerror=alert(1)>`
	a := inboxServer(t, &fakeInbox{list: qs})
	for _, path := range []string{"/questions", "/questions?part=list&run=r1"} {
		body := a.do("GET", path, "", "").Body.String()
		if strings.Contains(body, "<script>alert") || strings.Contains(body, "<b>name</b>") || strings.Contains(body, "<img src=x") {
			t.Errorf("%s: HTML of a question reached the page", path)
		}
		if !strings.Contains(body, "Keep &lt;script&gt;alert(1)&lt;/script&gt; the **old** &lt;b&gt;name&lt;/b&gt;?") {
			t.Errorf("%s: the question's text is not shown as text", path)
		}
	}
}

// TestQuestionsBadge: every page's navigation has the Questions link and the badge the script fills, and the
// API's count is that of the blocking questions only.
func TestQuestionsBadge(t *testing.T) {
	t.Parallel()
	qs := append(someQuestions(), core.Question{ID: "d:r1:2.2:1", Kind: core.QuestionDefault, Project: "acme", Run: "r1", Text: "x"})
	a := inboxServer(t, &fakeInbox{list: qs})
	var p QuestionsPage
	_ = json.Unmarshal(a.do("GET", "/api/questions", "", "").Body.Bytes(), &p)
	if p.Blocking != 3 || len(p.Review) != 2 {
		t.Fatalf("blocking %d, review %d; want 3 and 2", p.Blocking, len(p.Review))
	}
	a = inboxServer(t, &fakeInbox{list: qs[3:]})
	_ = json.Unmarshal(a.do("GET", "/api/questions", "", "").Body.Bytes(), &p)
	if p.Blocking != 0 {
		t.Fatalf("defaults only: blocking %d", p.Blocking)
	}
	f := setup(t)
	for _, path := range []string{"/", "/tickets", "/runs/" + f.ids[0]} {
		f.page(t, path, `<a href="/questions">Questions <span class="badge badge-waiting" id="questions-badge"`,
			`<script src="/static/questions.js"></script>`)
	}
}

// TestQuestionsSections: the run page (above its timeline) and the Tickets page hold the questions part the
// script fills, of that run and of tickets.
func TestQuestionsSections(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.page(t, "/runs/"+f.ids[0], `<section id="run-questions" class="questions-part" data-questions="run" data-run="`+f.ids[0]+`" hidden></section>
<section id="timeline"`,
		`<link rel="stylesheet" href="/static/questions.css">`)
	f.page(t, "/tickets", `<div class="questions-part" id="ticket-questions" data-questions="kind" data-kind="ticket" hidden></div>`,
		`<link rel="stylesheet" href="/static/questions.css">`)
}

// TestQuestionsUnavailable: without an inbox the view says so and an answer is refused.
func TestQuestionsUnavailable(t *testing.T) {
	t.Parallel()
	a := inboxServer(t, nil)
	if rec := a.do("GET", "/questions", "", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), QuestionsUnavailable) {
		t.Fatalf("GET /questions: %d %s", rec.Code, rec.Body)
	}
	if rec := a.do("POST", "/api/questions/p:r1:2.1/answer", testToken, `{"text":"yes"}`); rec.Code != http.StatusServiceUnavailable ||
		!strings.Contains(rec.Body.String(), QuestionsUnavailable) {
		t.Fatalf("answer: %d %s", rec.Code, rec.Body)
	}
}

// TestQuestionAnswerGuard: an answer without the page's token, with a wrong one, from another origin or to a
// host that is not loopback is refused before Answer is called.
func TestQuestionAnswerGuard(t *testing.T) {
	t.Parallel()
	in := &fakeInbox{did: "recorded"}
	a := inboxServer(t, in)
	body := `{"text":"yes","verdict":"answer"}`
	for name, c := range map[string]struct{ host, origin, token string }{
		"no token":     {"127.0.0.1:7878", "", ""},
		"wrong token":  {"127.0.0.1:7878", "", "nope"},
		"other origin": {"127.0.0.1:7878", "http://evil.example", testToken},
		"not loopback": {"192.0.2.1:7878", "", testToken},
		"other port":   {"127.0.0.1:7878", "http://127.0.0.1:9999", testToken},
		"null origin":  {"127.0.0.1:7878", "null", testToken},
		"other scheme": {"127.0.0.1:7878", "https://127.0.0.1:7878", testToken},
		"named host":   {"wavego.example:7878", "", testToken},
		"blank origin": {"127.0.0.1:7878", " ", testToken},
	} {
		req := httptest.NewRequest("POST", "/api/questions/p:r1:2.1/answer", strings.NewReader(body))
		req.Host = c.host
		if c.origin != "" {
			req.Header.Set("Origin", c.origin)
		}
		if c.token != "" {
			req.Header.Set(TokenHeader, c.token)
		}
		rec := httptest.NewRecorder()
		a.s.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	if len(in.asked) != 0 {
		t.Fatalf("Answer was called for a refused write: %+v", in.asked)
	}
}

// TestQuestionAnswerPost: a page write calls Answer with the id, text and verdict, by the page, and shows what
// it did; a refusal of Answer is shown word for word; a verdict that is none of the three is refused before.
func TestQuestionAnswerPost(t *testing.T) {
	t.Parallel()
	in := &fakeInbox{did: "recorded; the run resumes with it"}
	a := inboxServer(t, in)
	rec := a.do("POST", "/api/questions/p:r1:2.1/answer", testToken, `{"text":"  keep it  ","verdict":"answer"}`)
	var got map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK ||
		got["status"] != "recorded; the run resumes with it" || got["id"] != "p:r1:2.1" {
		t.Fatalf("answer: %d %s", rec.Code, rec.Body)
	}
	want := core.AnswerRequest{ID: "p:r1:2.1", Text: "  keep it  ", Verdict: "answer", By: core.AnsweredByPage}
	if len(in.asked) != 1 || in.asked[0] != want {
		t.Fatalf("Answer got %+v, want %+v", in.asked, want)
	}

	// an id that needs escaping in a path; the verdict defaults to answer; confirm has no text
	a.do("POST", "/api/questions/t:my%2Fproj:7/answer", testToken, `{"text":"blue"}`)
	a.do("POST", "/api/questions/d:r1:2.1:1/answer", testToken, `{"verdict":"confirm"}`)
	if len(in.asked) != 3 || in.asked[1].ID != "t:my/proj:7" || in.asked[1].Verdict != "answer" ||
		in.asked[2].Verdict != "confirm" || in.asked[2].Text != "" {
		t.Fatalf("Answer got %+v", in.asked)
	}

	in.refuse = errors.New("p:r1:9.9 is not an open question")
	rec = a.do("POST", "/api/questions/p:r1:9.9/answer", testToken, `{"text":"x"}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"error":"p:r1:9.9 is not an open question"`) {
		t.Fatalf("refusal: %d %s", rec.Code, rec.Body)
	}
	n := len(in.asked)
	for _, b := range []string{`{"text":"x","verdict":"maybe"}`, `not json`} {
		if rec := a.do("POST", "/api/questions/p:r1:2.1/answer", testToken, b); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", b, rec.Code, rec.Body)
		}
	}
	if len(in.asked) != n {
		t.Fatal("Answer was called for a bad body")
	}
}

// TestQuestionsScript checks questions.js with node: its pure parts, then the answer box in a small fake
// document: Ctrl+Enter sends the box's main button with the page's token, the result line shows what answering
// did or the refusal, a box that needs text says so without sending, and Confirm sends no text.
func TestQuestionsScript(t *testing.T) {
	path, err := filepath.Abs(filepath.Join("static", "questions.js"))
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(src), "http://") || strings.Contains(string(src), "https://") {
		t.Error("questions.js names another host")
	}
	out, err := nodetest.Run(t, "", "-e", questionsNodeTest, path)
	if err != nil || !strings.Contains(out, "ok") {
		t.Fatalf("node: %v\n%s", err, out)
	}
}

const questionsNodeTest = `
const assert = require('assert');
const path = process.argv[1];
const q = require(path);
assert.strictEqual(q.sendKey({key: 'Enter', ctrlKey: true}), true);
assert.strictEqual(q.sendKey({key: 'Enter', metaKey: true}), true);
assert.strictEqual(q.sendKey({keyCode: 13, ctrlKey: true}), true);
assert.strictEqual(q.sendKey({key: 'Enter'}), false);
assert.strictEqual(q.sendKey({key: 'a', ctrlKey: true}), false);
assert.strictEqual(q.resultText(true, 200, {status: 'recorded'}), 'recorded');
assert.strictEqual(q.resultText(false, 400, {error: 'not an open question'}), 'not an open question');
assert.strictEqual(q.resultText(false, 500, null), 'The server refused (status 500).');
assert.strictEqual(q.resultText(true, 200, null), 'Answered.');
assert.deepStrictEqual(q.request('answer', true, '  yes '), {body: {text: 'yes', verdict: 'answer'}, why: ''});
assert.strictEqual(q.request('answer', true, '  ').body, null);
assert.strictEqual(q.request('overrule', true, '').why, 'Write what to do instead, then overrule.');
assert.deepStrictEqual(q.request('confirm', false, '').body, {text: '', verdict: 'confirm'});
// a flow's Retry: confirm with an empty note field, answer with the note; Skip ignores the field
assert.deepStrictEqual(q.request('confirm', false, '  ', {textVerdict: 'answer'}).body, {text: '', verdict: 'confirm'});
assert.deepStrictEqual(q.request('confirm', false, ' keep it ', {textVerdict: 'answer'}).body, {text: 'keep it', verdict: 'answer'});
assert.deepStrictEqual(q.request('overrule', false, 'keep it', {noText: true}).body, {text: '', verdict: 'overrule'});
assert.strictEqual(q.blocking({blocking: 3}), 3);
assert.strictEqual(q.blocking({}), 0);
assert.strictEqual(q.fragmentURL('run', 'r 1'), '/questions?part=list&run=r%201');
assert.strictEqual(q.fragmentURL('other', 'x'), '');

// A small fake document: elements with classes, attributes and parents, enough for the box.
function el(cls, attrs, parent) {
  const e = {classList: {has: new Set((cls || '').split(' ').filter(Boolean))}, attrs: attrs || {}, parent: parent || null,
    children: [], textContent: '', value: '', disabled: false, hidden: false};
  e.classList.contains = c => e.classList.has.has(c);
  e.classList.add = c => e.classList.has.add(c);
  e.getAttribute = k => (k in e.attrs ? e.attrs[k] : null);
  e.closest = sel => { let x = e; while (x) { if (x.classList.contains(sel.slice(1))) { return x; } x = x.parent; } return null; };
  e.all = () => e.children.reduce((a, c) => a.concat([c], c.all()), []);
  e.querySelectorAll = sel => { const r = e.all().filter(x => x.classList.contains(sel.slice(1))); r.forEach = Array.prototype.forEach; return r; };
  e.querySelector = sel => e.querySelectorAll(sel)[0] || null;
  e.focus = () => {};
  if (parent) { parent.children.push(e); }
  return e;
}
const item = el('question', {'data-id': 'p:r1:2.1'});
const box = el('q-box', {'data-path': '/api/questions/p:r1:2.1/answer'}, item);
const ta = el('q-input', {}, box);
const send = el('q-send q-enter', {'data-verdict': 'answer', 'data-needs-text': '1'}, box);
const line = el('q-result', {}, box);
const ditem = el('question', {'data-id': 'd:r1:2.1:1'});
const dbox = el('q-box', {'data-path': '/api/questions/d:r1:2.1:1/answer'}, ditem);
el('q-input', {}, dbox);
const confirm = el('q-send', {'data-verdict': 'confirm'}, dbox);
const dline = el('q-result', {}, dbox);
const fitem = el('question', {'data-id': 'f:flow-1:v1'});
const fbox = el('q-box', {'data-path': '/api/questions/f:flow-1:v1/answer'}, fitem);
const fta = el('q-input', {}, fbox);
const fretry = el('q-send q-enter', {'data-verdict': 'confirm', 'data-text-verdict': 'answer'}, fbox);
const fskip = el('q-send', {'data-verdict': 'overrule', 'data-no-text': '1'}, fbox);
el('q-result', {}, fbox);

const handlers = {};
const badge = el('', {});
global.document = {
  addEventListener: (k, fn) => { handlers[k] = fn; },
  querySelector: () => ({getAttribute: () => 'tok'}),
  querySelectorAll: () => [],
  getElementById: id => (id === 'questions-badge' ? badge : null),
  body: {getAttribute: () => null}
};
global.window = {};
global.setTimeout = () => {};
const posts = [];
let answer = {ok: true, status: 200, body: {blocking: 2}};
global.fetch = (url, opt) => {
  if (opt && opt.method === 'POST') { posts.push({url, opt}); }
  const a = (opt && opt.method === 'POST') ? answer : {ok: true, status: 200, body: {blocking: 2}};
  return Promise.resolve({ok: a.ok, status: a.status, json: () => Promise.resolve(a.body)});
};
delete require.cache[path];
require(path);
const tick = () => new Promise(r => setImmediate(r));

(async () => {
  await tick(); await tick();
  assert.strictEqual(badge.textContent, '2');
  assert.strictEqual(badge.hidden, false);

  // Enter alone does nothing; Ctrl+Enter with no text says so and sends nothing
  let prevented = false;
  handlers.keydown({target: ta, key: 'Enter', preventDefault: () => { prevented = true; }});
  assert.strictEqual(posts.length, 0);
  handlers.keydown({target: ta, key: 'Enter', ctrlKey: true, preventDefault: () => { prevented = true; }});
  assert.strictEqual(posts.length, 0);
  assert.strictEqual(line.textContent, 'Write the answer first.');

  // a refusal: the line says it, the box stays open with its text
  ta.value = 'keep the old name';
  handlers.input({target: ta});
  answer = {ok: false, status: 400, body: {error: 'p:r1:2.1 is not an open question'}};
  handlers.keydown({target: ta, key: 'Enter', ctrlKey: true, preventDefault: () => { prevented = true; }});
  assert.ok(prevented);
  assert.strictEqual(line.textContent, 'Asking wavego…');
  await tick(); await tick();
  assert.strictEqual(posts.length, 1);
  assert.strictEqual(posts[0].url, '/api/questions/p:r1:2.1/answer');
  assert.strictEqual(posts[0].opt.headers['X-Wavego-Token'], 'tok');
  assert.deepStrictEqual(JSON.parse(posts[0].opt.body), {text: 'keep the old name', verdict: 'answer'});
  assert.strictEqual(line.textContent, 'p:r1:2.1 is not an open question');
  assert.strictEqual(send.disabled, false);
  assert.strictEqual(ta.value, 'keep the old name');

  // accepted: the line says what it did, the box is spent
  answer = {ok: true, status: 200, body: {id: 'p:r1:2.1', status: 'recorded; the run resumes with it'}};
  handlers.keydown({target: ta, key: 'Enter', ctrlKey: true, preventDefault: () => {}});
  await tick(); await tick();
  assert.strictEqual(posts.length, 2);
  assert.strictEqual(line.textContent, 'recorded; the run resumes with it');
  assert.ok(item.classList.contains('q-answered'));
  assert.strictEqual(ta.value, '');
  assert.strictEqual(send.disabled, true);

  // Confirm sends no text
  answer = {ok: true, status: 200, body: {status: 'confirmed'}};
  handlers.click({target: confirm});
  await tick(); await tick();
  assert.strictEqual(posts.length, 3);
  assert.deepStrictEqual(JSON.parse(posts[2].opt.body), {text: '', verdict: 'confirm'});
  assert.strictEqual(dline.textContent, 'confirmed');

  // a flow box: Skip ignores the note; then Retry sends it as the note
  answer = {ok: false, status: 400, body: {error: 'refused'}};
  fta.value = 'keep the old name';
  handlers.click({target: fskip});
  await tick(); await tick();
  assert.deepStrictEqual(JSON.parse(posts[3].opt.body), {text: '', verdict: 'overrule'});
  handlers.click({target: fretry});
  await tick(); await tick();
  assert.deepStrictEqual(JSON.parse(posts[4].opt.body), {text: 'keep the old name', verdict: 'answer'});
  fta.value = '';
  handlers.click({target: fretry});
  await tick(); await tick();
  assert.deepStrictEqual(JSON.parse(posts[5].opt.body), {text: '', verdict: 'confirm'});
  console.log('ok');
})().catch(e => { console.error(e); process.exit(1); });
`
