package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/nodetest"
)

// modelsConfig allows one repository that sets nothing and sets models for two others.
const modelsConfig = `[mcp]
allow_repos = ["/src/example-app"]

[run]
model = "haiku"

[models]
by_repo = ["/src/one:all=opus/high", "/src/one:fix=sonnet", "/src/two:test=claude-opus-5-5"]
`

func modelsServer(t *testing.T, text string) *Server {
	t.Helper()
	s := newStubServer(t)
	if err := os.WriteFile(s.cfg, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return s
}

func postModels(s *Server, body string) *httptest.ResponseRecorder {
	return postSettings(s, body, "127.0.0.1:7878", "http://127.0.0.1:7878", testToken)
}

func modelEntries(t *testing.T, s *Server) []string {
	t.Helper()
	c, err := config.LoadFile(s.cfg)
	if err != nil {
		t.Fatal(err)
	}
	return c.Models.List()
}

func settingsHTML(t *testing.T, s *Server) string {
	t.Helper()
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest("GET", "http://127.0.0.1:7878/settings", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

// A change of one project leaves the others and the project's own other fields; unset removes the entry.
func TestModelsPostMergesOneProject(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		body string
		want []string
	}{
		"a new project": {`{"/src/example-app/": {"package": {"model": " opus "}}}`,
			[]string{"/src/example-app:package=opus", "/src/one:all=opus/high", "/src/one:fix=sonnet", "/src/two:test=claude-opus-5-5"}},
		"the effort alone": {`{"/src/one": {"fix": {"effort": "low"}}}`,
			[]string{"/src/one:all=opus/high", "/src/one:fix=sonnet/low", "/src/two:test=claude-opus-5-5"}},
		"unset removes the entry": {`{"/src/one": {"fix": {"model": ""}}}`,
			[]string{"/src/one:all=opus/high", "/src/two:test=claude-opus-5-5"}},
		"unset one of two": {`{"/src/one": {"all": {"model": ""}}}`,
			[]string{"/src/one:all=/high", "/src/one:fix=sonnet", "/src/two:test=claude-opus-5-5"}},
		"the last entry of a project": {`{"/src/two": {"test": {"model": "", "effort": ""}}}`,
			[]string{"/src/one:all=opus/high", "/src/one:fix=sonnet"}},
		"a pinned name is saved": {`{"/src/one": {"plan": {"model": "claude-sonnet-5-5"}}}`,
			[]string{"/src/one:all=opus/high", "/src/one:fix=sonnet", "/src/one:plan=claude-sonnet-5-5", "/src/two:test=claude-opus-5-5"}},
	} {
		s := modelsServer(t, modelsConfig)
		rec := postModels(s, `{"models.by_repo": `+c.body+`}`)
		if rec.Code != http.StatusOK {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
			continue
		}
		if got := modelEntries(t, s); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// Changes sent at once, as by pages open side by side, all land.
func TestModelsPostAtOnce(t *testing.T) {
	t.Parallel()
	s := modelsServer(t, "")
	var wg sync.WaitGroup
	for _, repo := range []string{"a", "b", "c", "d"} {
		for _, u := range config.Uses {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if rec := postModels(s, `{"models.by_repo": {"/src/`+repo+`": {"`+string(u)+`": {"model": "opus"}}}}`); rec.Code != http.StatusOK {
					t.Errorf("%d %s", rec.Code, rec.Body.String())
				}
			}()
		}
	}
	wg.Wait()
	if got := modelEntries(t, s); len(got) != 4*len(config.Uses) {
		t.Fatalf("%d entries: %q", len(got), got)
	}
}

func TestModelsPostRefusals(t *testing.T) {
	t.Parallel()
	s := modelsServer(t, modelsConfig)
	for name, c := range map[string]struct{ body, use, field, says string }{
		"wrong effort":      {`{"/src/one": {"fix": {"model": "opus", "effort": "huge"}}}`, "fix", "effort", "low, medium, high, xhigh, max"},
		"model with spaces": {`{"/src/one": {"fix": {"model": "opus five"}}}`, "fix", "model", "a space"},
		"slash, no effort":  {`{"/src/one": {"fix": {"model": "opus/high"}}}`, "fix", "model", "needs an effort"},
		"unknown use":       {`{"/src/one": {"deploy": {"model": "opus"}}}`, "deploy", "", "is not a use"},
		"relative path":     {`{"src/one": {"fix": {"model": "opus"}}}`, "fix", "", "absolute path"},
		"line break":        {`{"/src/one\n/src/x": {"fix": {"model": "opus"}}}`, "", "", "models.by_repo"},
		"unknown field":     {`{"/src/one": {"fix": {"modle": "opus"}}}`, "", "", "repository path"},
		"not nested":        {`{"/src/one": "opus"}`, "", "", "repository path"},
	} {
		rec := postModels(s, `{"run.max": 3, "models.by_repo": `+c.body+`}`)
		var no map[string]string
		_ = json.Unmarshal(rec.Body.Bytes(), &no)
		if rec.Code != http.StatusBadRequest || no["key"] != "models.by_repo" || no["use"] != c.use || no["field"] != c.field || !strings.Contains(no["error"], c.says) {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
		if b, _ := os.ReadFile(s.cfg); string(b) != modelsConfig {
			t.Fatalf("%s changed the file:\n%s", name, b)
		}
	}
	// Only models.by_repo takes an object; its lines are still taken whole.
	if rec := postModels(s, `{"run.max": {"a": 1}}`); rec.Code != http.StatusBadRequest {
		t.Errorf("run.max took an object: %d", rec.Code)
	}
	if rec := postModels(s, `{"models.by_repo": "/src/one:all=opus"}`); rec.Code != http.StatusOK || !slices.Equal(modelEntries(t, s), []string{"/src/one:all=opus"}) {
		t.Errorf("lines: %d %s", rec.Code, rec.Body.String())
	}
}

// What applies where a field is not set, at each level.
func TestModelRowsFallback(t *testing.T) {
	t.Parallel()
	c := config.Default()
	row := func(u config.Use) modelRow {
		for _, r := range modelProjectRows(c, "/src/one", "m") {
			if r.Use == string(u) {
				return r
			}
		}
		t.Fatalf("no row for %s", u)
		return modelRow{}
	}
	expect := func(u config.Use, model, effort string) {
		t.Helper()
		if r := row(u); r.ModelElse != model || r.EffortElse != effort {
			t.Errorf("%s: %q and %q, want %q and %q", u, r.ModelElse, r.EffortElse, model, effort)
		}
	}
	const claude = "the claude command decides"
	expect(config.UseFix, claude, claude)
	c.Run.Model, c.Run.Effort = "opus", "high"
	expect(config.UseFix, "opus, from the machine", "high, from the machine")
	expect(config.UsePlan, "opus, from the machine", "high, from the machine")
	c.Tickets.PlanModel = "fable"
	expect(config.UsePlan, "fable, from the machine's setting for tickets", "high, from the machine")
	c.Models, _ = config.ParseModels([]string{"/src/one:all=sonnet", "/src/one:fix=haiku/low", "/src/two:all=fable/max"})
	expect(config.UsePlan, "sonnet, from this project's all", "high, from the machine")
	// A field that is set shows what would apply without it.
	expect(config.UseFix, "sonnet, from this project's all", "high, from the machine")
	expect(config.UseAll, "opus, from the machine", "high, from the machine")
	if r := row(config.UseFix); r.Model != "haiku" || r.Effort != "low" || r.Warn != "" {
		t.Errorf("fix row %+v", r)
	}
	if len(c.Models.ByRepo["/src/one"]) != 2 {
		t.Error("the rows changed the config")
	}
}

func TestSettingsPageModelsCard(t *testing.T) {
	t.Parallel()
	page := settingsHTML(t, modelsServer(t, modelsConfig))
	for _, want := range []string{
		`<div id="models-projects" hidden>`, // shown by the script
		`<option value="/src/example-app">/src/example-app</option><option value="/src/one">/src/one</option><option value="/src/two">`,
		`<datalist id="model-aliases"><option value="opus">`,
		`value="sonnet" data-value="sonnet" data-repo="/src/one" data-use="fix" data-field="model"`,
		`when not set: haiku, from the machine<`,
		`This names one version; opus follows the newest.`,
		`<textarea id="set-models.by_repo" name="models.by_repo"`, // the lines, with the script off
	} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if n := strings.Count(page, "settings-warn"); n != 1 {
		t.Errorf("%d warnings, want the one of /src/two", n)
	}
	if page := settingsHTML(t, modelsServer(t, "[run]\nmodel = \"claude-opus-5-5\"\n")); !strings.Contains(page, "No project to choose") || strings.Count(page, "settings-warn") != 1 {
		t.Error("with no project the card does not say so, or the machine's pinned model has no warning")
	}
}

// The repositories come from the allow list as the flows read it, parents included, and from the setting.
func TestModelsBoxProjects(t *testing.T) {
	t.Parallel()
	s := modelsServer(t, modelsConfig)
	s.ctl = struct {
		Control
		Flows
	}{Flows: &fakeFlows{repos: []FlowRepo{{Repo: "/src/under"}, {Repo: "/src/one"}}}}
	c, err := config.LoadFile(s.cfg)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range s.modelsBox(c).Projects {
		got = append(got, p.Repo)
	}
	if want := []string{"/src/one", "/src/two", "/src/under"}; !slices.Equal(got, want) {
		t.Fatalf("%q, want %q", got, want)
	}
}

// TestSettingsModelsScript drives the script on the page the server renders, before and after a save.
func TestSettingsModelsScript(t *testing.T) {
	t.Parallel()
	s := modelsServer(t, modelsConfig)
	before := settingsHTML(t, s)
	if rec := postModels(s, `{"models.by_repo": {"/src/one": {"all": {"model": "claude-opus-5-5"}}}}`); rec.Code != http.StatusOK {
		t.Fatal(rec.Body.String())
	}
	after := settingsHTML(t, s)
	dom, _, ok := strings.Cut(filterbarNodeTest, "const doc = {")
	if !ok {
		t.Fatal("the DOM of the filter bar's test has moved")
	}
	js, err := staticFS.ReadFile("static/settings.js")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, text := range map[string]string{"settings.js": string(js), "before.html": before, "after.html": after, "test.js": dom + settingsModelsNodeTest} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out, err := nodetest.Run(t, "", filepath.Join(dir, "test.js"), dir)
	if err != nil || strings.TrimSpace(out) != "ok" {
		t.Fatalf("node: %v\n%s", err, out)
	}
}

const settingsModelsNodeTest = `
const read = name => fs.readFileSync(path.join(staticDir, name), 'utf8').replace(/<!doctype html>/, '');
const doc = { activeElement: null, listeners: {}, parentNode: null, nodeType: 9 };
doc.addEventListener = (t, fn) => { (doc.listeners[t] = doc.listeners[t] || []).push(fn); };
doc.createElement = t => new El(doc, t);
const body = parse(doc, read('before.html'));
body.parentNode = doc;
doc.getElementById = id => body.querySelector('#' + id);
doc.querySelector = s => body.querySelector(s);
doc.querySelectorAll = s => body.querySelectorAll(s);
let answer = { ok: true, status: 200, body: [] };
const posts = [], hooks = [];
global.document = doc;
global.window = { wavego: { token: 'tok', onRefresh: fn => hooks.push(fn) } };
global.DOMParser = class { parseFromString(html) { const b = parse(doc, html); return { getElementById: id => b.querySelector('#' + id) }; } };
global.fetch = (p, o) => {
  if (o.method !== 'POST') { return Promise.resolve({ ok: true, status: 200, text: () => Promise.resolve(read('after.html')) }); }
  posts.push(JSON.parse(o.body));
  const a = answer;
  return Promise.resolve({ ok: a.ok, status: a.status, json: () => Promise.resolve(a.body) });
};
require(path.join(staticDir, 'settings.js'));

const $ = id => doc.getElementById(id);
const field = (repo, use, name) => body.querySelectorAll('[data-field]').find(f =>
  f.getAttribute('data-repo') === repo && f.getAttribute('data-use') === use && f.getAttribute('data-field') === name);
const set = (f, v) => { f.value = v; fire(f, 'change'); };
const shown = () => body.querySelectorAll('.models-project').filter(t => !t.hidden).map(t => t.getAttribute('data-repo')).join();
const status = () => $('models-form').querySelector('.settings-status').textContent;
const save = async () => { fire($('models-form'), 'submit'); await new Promise(r => setTimeout(r, 20)); };

(async () => {
  // the script shows one project at a time and puts the lines away
  assert.ok(!$('models-projects').hidden);
  const row = body.querySelector('tr[data-key="models.by_repo"]');
  assert.ok(row.hidden && row.querySelector('textarea').disabled);
  assert.strictEqual(shown(), '/src/example-app');
  await save();
  assert.strictEqual(posts.length, 0);
  assert.strictEqual(status(), 'Nothing changed.');

  // a refusal is shown at its field, in its project
  set($('models-repo'), '/src/one');
  assert.strictEqual(shown(), '/src/one');
  set(field('/src/one', 'fix', 'effort'), 'huge');
  set($('models-repo'), '/src/two');
  answer = { ok: false, status: 400, body: { error: 'Not an effort.', key: 'models.by_repo', repo: '/src/one', use: 'fix', field: 'effort' } };
  await save();
  assert.strictEqual(shown(), '/src/one');
  const err = field('/src/one', 'fix', 'effort').closest('td').querySelector('.settings-error');
  assert.ok(!err.hidden);
  assert.strictEqual(err.textContent, 'Not an effort.');
  assert.deepStrictEqual(posts.pop(), { 'models.by_repo': { '/src/one': { fix: { effort: 'huge' } } } });

  // back to its first value, a field is not sent; only what changed goes out
  set(field('/src/one', 'fix', 'effort'), '');
  set(field('/src/one', 'all', 'model'), 'claude-opus-5-5');
  answer = { ok: true, status: 200, body: [] };
  await save();
  assert.deepStrictEqual(posts.pop(), { 'models.by_repo': { '/src/one': { all: { model: 'claude-opus-5-5' } } } });
  assert.ok(status().startsWith('Saved.'));
  // the project stays chosen, with the new fallbacks and the warning
  assert.strictEqual(shown(), '/src/one');
  const cell = f => f.closest('td').textContent;
  assert.ok(cell(field('/src/one', 'test', 'model')).includes("claude-opus-5-5, from this project's all"));
  assert.ok(cell(field('/src/one', 'all', 'model')).includes('opus follows the newest'));
  await save();
  assert.strictEqual(posts.length, 0, 'saved fields are not sent again');

  // a refresh that replaces the section keeps the project and what was typed
  set(field('/src/one', 'plan', 'model'), 'haiku');
  const old = $('models-projects');
  const next = parse(doc, read('after.html')).querySelector('#models-projects');
  old.parentNode.insertBefore(next, old);
  old.parentNode.removeChild(old);
  hooks.forEach(fn => fn());
  assert.strictEqual(shown(), '/src/one');
  assert.strictEqual(field('/src/one', 'plan', 'model').value, 'haiku');
  console.log('ok');
})().catch(e => { console.error(e); process.exit(1); });
`
