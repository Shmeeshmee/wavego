package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// Views answers the fake Overview query's saved views: none.
func (q *fakeOvQuery) Views() ([]core.View, error) { return nil, nil }

// call is one call of the fake control.
type call struct {
	what, run string
	now       bool
}

// fakeControl records every call and answers status, or err when set.
type fakeControl struct {
	calls []call
	err   error
}

func (c *fakeControl) answer(what, run string, now bool) (string, error) {
	c.calls = append(c.calls, call{what, run, now})
	if c.err != nil {
		return "", c.err
	}
	return "run " + run + ": " + what + " done", nil
}
func (c *fakeControl) Stop(run string, now bool) (string, error) { return c.answer("stop", run, now) }
func (c *fakeControl) Resume(run string) (string, error)         { return c.answer("resume", run, false) }
func (c *fakeControl) Cancel(run string) (string, error)         { return c.answer("cancel", run, false) }

// actServer is a server on st with the page's token and ctl, answered in memory.
type actServer struct{ s *Server }

func newActServer(t *testing.T, st core.Store, ctl Control) actServer {
	t.Helper()
	opt := Options{Store: st, Token: testToken}
	if ctl != nil {
		opt.Control = ctl
	}
	s, err := New(opt)
	if err != nil {
		t.Fatal(err)
	}
	return actServer{s}
}

func (a actServer) do(method, path, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "127.0.0.1:7878"
	if token != "" {
		req.Header.Set(TokenHeader, token)
	}
	rec := httptest.NewRecorder()
	a.s.ServeHTTP(rec, req)
	return rec
}

func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.OpenWith(t.TempDir(), store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// startedRun creates a run and emits run.started and evs.
func startedRun(t *testing.T, st *store.Store, prefix, kind string, evs ...core.Event) core.Run {
	t.Helper()
	r, err := st.CreateRun(core.RunMeta{Repo: storetest.RepoA, PlanDir: "docs/" + prefix, Prefix: prefix, Feature: "feat/" + prefix})
	if err != nil {
		t.Fatal(err)
	}
	p := prefix
	if kind == core.RunKindLand {
		p = core.LandPrefix
	}
	all := append([]core.Event{ev(core.EvRunStarted, 0, "", core.RunStartedData{ID: r.ID(), Project: storetest.ProjectA, Repo: storetest.RepoA,
		Plan: "docs/" + prefix, Prefix: p, Feature: "feat/" + prefix, Batches: [][]core.PackageID{{"1.1"}}})}, evs...)
	for _, e := range all {
		if err := r.Emit(e); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

// ---- saved views

// TestViewRoutes: the views are listed, saved, replaced by name and removed through the routes; a bad name,
// a bad range and the 51st view are refused in words; every write is refused without the token.
func TestViewRoutes(t *testing.T) {
	st := openTestStore(t)
	a := newActServer(t, st, nil)
	list := func(rec *httptest.ResponseRecorder) []ViewRow {
		t.Helper()
		var vs []ViewRow
		if err := json.Unmarshal(rec.Body.Bytes(), &vs); err != nil {
			t.Fatalf("%d %s: %v", rec.Code, rec.Body, err)
		}
		return vs
	}
	if rec := a.do("GET", "/api/views", "", ""); rec.Code != 200 || rec.Body.String() != "[]" {
		t.Fatalf("no views: %d %s", rec.Code, rec.Body)
	}
	for _, path := range []string{"/api/views", "/api/views/remove"} {
		for _, token := range []string{"", "wrong"} {
			if rec := a.do("POST", path, token, `{"name":"mine"}`); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "token") {
				t.Errorf("POST %s with token %q: %d %s", path, token, rec.Code, rec.Body)
			}
		}
	}
	if vs, _ := st.Query().Views(); len(vs) != 0 {
		t.Fatalf("a refused write saved: %+v", vs)
	}
	rec := a.do("POST", "/api/views", testToken, `{"name":"mine","query":"project:example-app","range":"30d","bucket":"week"}`)
	vs := list(rec)
	if rec.Code != 200 || len(vs) != 1 || vs[0].Link != "/overview?bucket=week&q=project%3Aexample-app&range=30d" {
		t.Fatalf("saved: %d %+v", rec.Code, vs)
	}
	rec = a.do("POST", "/api/views", testToken, `{"name":"mine","query":"project:other-app","from":"2026-11-01","to":"2026-11-30"}`)
	if vs = list(rec); rec.Code != 200 || len(vs) != 1 || vs[0].Query != "project:other-app" || vs[0].Range != "" ||
		vs[0].Link != "/overview?from=2026-11-01&q=project%3Aother-app&to=2026-11-30" {
		t.Fatalf("replaced: %d %+v", rec.Code, vs)
	}
	for body, want := range map[string]string{
		`{"name":""}`: "needs a name",
		`{"name":"` + strings.Repeat("n", 41) + `"}`:    "at most 40 characters",
		`{"name":"x","range":"forever"}`:                "cannot be saved",
		`{"name":"x","range":"7d","from":"2026-11-01"}`: "not both",
		`{"name":"x","bucket":"month"}`:                 "cannot be saved",
		`not json`:                                      "JSON object",
	} {
		if rec := a.do("POST", "/api/views", testToken, body); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s: %d %s, want %q", body, rec.Code, rec.Body, want)
		}
	}
	for i := 2; i <= core.MaxViews; i++ {
		if err := st.Query().SaveView(core.View{Name: fmt.Sprintf("v%02d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	if rec := a.do("POST", "/api/views", testToken, `{"name":"one more"}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "remove one first") {
		t.Errorf("the 51st: %d %s", rec.Code, rec.Body)
	}
	if rec := a.do("POST", "/api/views/remove", testToken, `{"name":"mine"}`); rec.Code != 200 || len(list(rec)) != core.MaxViews-1 {
		t.Errorf("removed: %d %s", rec.Code, rec.Body)
	}
	if rec := a.do("POST", "/api/views/remove", testToken, `{"name":"mine"}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "No saved view") {
		t.Errorf("removing again: %d %s", rec.Code, rec.Body)
	}
}

// TestOverviewViewsRow: the Overview shows the saved views under the bar, the current one marked, each link an
// ordinary Overview address, a remove control beside each, and "Save current view…" with the page's filter, all
// in the Views panel of the filter bar.
func TestOverviewViewsRow(t *testing.T) {
	t.Parallel()
	f := setup(t)
	body := f.page(t, "/overview", "Save current view…", "none yet", `id="ov-views"`)
	if !strings.Contains(body, `<script src="/static/views.js"`) {
		t.Error("the page does not load views.js")
	}
	q := f.st.Query()
	cur := core.View{Name: "mine", Query: "project:" + storetest.ProjectA, Range: "30d"}
	other := core.View{Name: "all of it", Range: "all", Bucket: "week"}
	dflt := core.View{Name: "default"}
	for _, v := range []core.View{cur, other, dflt} {
		if err := q.SaveView(v); err != nil {
			t.Fatal(err)
		}
	}
	page := "/overview?q=" + url.QueryEscape(cur.Query) + "&range=30d"
	body = f.page(t, page, `<strong aria-current="page">mine</strong>`, `data-name="mine"`, `data-name="all of it"`,
		`aria-label="remove the saved view all of it"`, `<input type="hidden" name="query" value="project:`+storetest.ProjectA+`">`,
		`<input type="hidden" name="range" value="30d">`)
	for _, v := range []core.View{other, dflt} {
		link := viewLink(v)
		if !strings.Contains(body, `<a href="`+html.EscapeString(link)+`">`+v.Name+`</a>`) {
			t.Errorf("no link %s for %s", link, v.Name)
		}
		u, err := url.Parse(link)
		if err != nil || u.Path != "/overview" {
			t.Errorf("%s is not an Overview address", link)
		}
		f.page(t, link, `<strong aria-current="page">`+v.Name+`</strong>`)
	}
	if viewLink(dflt) != "/overview" {
		t.Errorf("an empty view: %s", viewLink(dflt))
	}
	pagers := regexp.MustCompile(`(?s)<nav class="pager".*?</nav>`)
	if n := strings.Count(pagers.ReplaceAllString(body, ""), `aria-current="page">`); n != 2 { // the nav's Overview and the view
		t.Errorf("%d marked", n)
	}
}

// ---- stop and resume

// TestRunActionsByState: the run page's buttons follow the run's status, each with its sentence, the question
// hidden until the first click; there is no button for rollback, land or starting a plan.
func TestRunActionsByState(t *testing.T) {
	t.Parallel()
	f := setup(t)
	finished := func(status string) core.Event {
		return ev(core.EvRunFinished, 0, "", core.RunFinishedData{Status: status, Reason: "batch 1 not integrated"})
	}
	cases := []struct {
		name string
		run  core.Run
		want []string
	}{
		{"running", startedRun(t, f.st, "act1", ""), []string{"drain", "stop"}},
		{"draining", startedRun(t, f.st, "act2", "", ev(core.EvRunDraining, 0, "", core.ByData{By: "stop"})), []string{"drain", "stop"}},
		{"stopped", startedRun(t, f.st, "act3", "", finished(core.RunStopped)), []string{"resume"}},
		{"interrupted", startedRun(t, f.st, "act4", "", finished(core.RunInterrupted)), []string{"resume"}},
		{"failed", startedRun(t, f.st, "act5", "", finished("failed")), []string{"resume"}},
		{"finished", startedRun(t, f.st, "act6", "", finished(core.RunFinished)), nil},
		{"land stopped", startedRun(t, f.st, "act7", core.RunKindLand, finished(core.RunStopped)), nil},
	}
	r, err := f.st.CreateRun(core.RunMeta{Repo: storetest.RepoA, PlanDir: "docs/act8", Prefix: "act8", Feature: "feat/act8"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Emit(ev(core.EvRunWaiting, 0, "", core.RunWaitingData{After: f.ids[0], Branch: "feat/act8"})); err != nil {
		t.Fatal(err)
	}
	cases = append(cases, struct {
		name string
		run  core.Run
		want []string
	}{"waiting", r, []string{"cancel"}})
	sentences := map[string]string{
		"drain":  "The running sessions finish their work and no new session starts",
		"stop":   "Every running session is stopped at once",
		"resume": "The run continues in the background from where it ended",
		"cancel": "The run stops waiting for run " + f.ids[0] + " and never starts",
	}
	actionRe := regexp.MustCompile(`data-action="([a-z]+)"`)
	for _, c := range cases {
		var p RunPage
		f.api(t, "/api/runs/"+c.run.ID(), &p)
		var keys []string
		for _, a := range p.Actions {
			keys = append(keys, a.Key)
			if !strings.HasPrefix(a.Sentence, sentences[a.Key]) {
				t.Errorf("%s %s: sentence %q", c.name, a.Key, a.Sentence)
			}
			if want := "/api/runs/" + c.run.ID() + "/" + map[string]string{"drain": "stop", "stop": "stop", "resume": "resume", "cancel": "cancel"}[a.Key]; a.Path != want {
				t.Errorf("%s %s: path %s", c.name, a.Key, a.Path)
			}
			if a.Now != (a.Key == "stop") {
				t.Errorf("%s %s: now %v", c.name, a.Key, a.Now)
			}
		}
		if strings.Join(keys, ",") != strings.Join(c.want, ",") {
			t.Errorf("%s: buttons %v, want %v", c.name, keys, c.want)
		}
		body := f.page(t, "/runs/"+c.run.ID())
		var shown []string
		for _, m := range actionRe.FindAllStringSubmatch(body, -1) {
			shown = append(shown, m[1])
		}
		if strings.Join(shown, ",") != strings.Join(c.want, ",") {
			t.Errorf("%s: the page shows %v, want %v", c.name, shown, c.want)
		}
		for _, k := range c.want {
			if !strings.Contains(body, `<p class="run-action-confirm" id="run-action-`+k+`" hidden>`+html.EscapeString(sentences[k])) {
				t.Errorf("%s: the question of %s is not hidden with its sentence", c.name, k)
			}
		}
		if c.want == nil && strings.Contains(body, `id="run-actions"`) {
			t.Errorf("%s: a run with no action shows the buttons", c.name)
		}
		low := strings.ToLower(body)
		for _, never := range []string{"rollback", "roll back", `data-action="land"`, "/api/land", "start a plan", "allow list"} {
			if strings.Contains(low, never) {
				t.Errorf("%s: the page offers %q", c.name, never)
			}
		}
	}
}

// TestRunActionRoutes: each route calls the control with the right arguments only with the confirmation of
// the second click, and answers the status or the reason in words; no route rolls back, lands or starts a plan.
func TestRunActionRoutes(t *testing.T) {
	st := openTestStore(t)
	run := startedRun(t, st, "ra", "")
	id := run.ID()
	ctl := &fakeControl{}
	a := newActServer(t, st, ctl)
	base := "/api/runs/" + id + "/"
	for _, path := range []string{"stop", "resume", "cancel"} {
		for _, token := range []string{"", "wrong"} {
			if rec := a.do("POST", base+path, token, `{"confirm":true}`); rec.Code != http.StatusForbidden {
				t.Errorf("%s with token %q: %d", path, token, rec.Code)
			}
		}
		for _, body := range []string{``, `{}`, `{"now":true}`, `{"confirm":false}`} {
			if rec := a.do("POST", base+path, testToken, body); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "second click") {
				t.Errorf("%s %q: %d %s", path, body, rec.Code, rec.Body)
			}
		}
	}
	if len(ctl.calls) != 0 {
		t.Fatalf("called without the confirmation: %+v", ctl.calls)
	}
	for _, c := range []struct {
		path, body string
		want       call
	}{
		{"stop", `{"confirm":true}`, call{"stop", id, false}},
		{"stop", `{"now":true,"confirm":true}`, call{"stop", id, true}},
		{"resume", `{"confirm":true}`, call{"resume", id, false}},
		{"cancel", `{"confirm":true}`, call{"cancel", id, false}},
	} {
		ctl.calls = nil
		rec := a.do("POST", base+c.path, testToken, c.body)
		var ans map[string]string
		_ = json.Unmarshal(rec.Body.Bytes(), &ans)
		if rec.Code != 200 || ans["status"] != "Run "+id+": "+c.want.what+" done." {
			t.Errorf("%s %s: %d %s", c.path, c.body, rec.Code, rec.Body)
		}
		if len(ctl.calls) != 1 || ctl.calls[0] != c.want {
			t.Errorf("%s %s: calls %+v", c.path, c.body, ctl.calls)
		}
	}
	ctl.err = errors.New("run " + id + " is at its budget of $5.00; raise it with wavego resume --budget")
	rec := a.do("POST", base+"resume", testToken, `{"confirm":true}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "is at its budget of $5.00") {
		t.Errorf("a refusal: %d %s", rec.Code, rec.Body)
	}
	ctl.calls = nil
	if rec := a.do("POST", "/api/runs/no-such-run/stop", testToken, `{"confirm":true}`); rec.Code != http.StatusNotFound || len(ctl.calls) != 0 {
		t.Errorf("an unknown run: %d %s %+v", rec.Code, rec.Body, ctl.calls)
	}
	for _, path := range []string{base + "rollback", base + "land", base + "start", "/api/land", "/api/plans/start", "/api/runs", "/api/allow"} {
		if rec := a.do("POST", path, testToken, `{"confirm":true}`); rec.Code < 400 {
			t.Errorf("POST %s: %d", path, rec.Code)
		}
	}
	if len(ctl.calls) != 0 {
		t.Errorf("another route reached the control: %+v", ctl.calls)
	}
	none := newActServer(t, st, nil)
	if rec := none.do("POST", base+"stop", testToken, `{"confirm":true}`); rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "cannot be stopped or resumed") {
		t.Errorf("no control: %d %s", rec.Code, rec.Body)
	}
}

// ---- triage

// TestRunPageTriage: the run page shows the triage's cause, kind, next step and confidence; the "did not
// finish" sentence when it wrote nothing; and nothing for a run without triage.
func TestRunPageTriage(t *testing.T) {
	t.Parallel()
	f := setup(t)
	stopped := ev(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunStopped, Reason: "batch 1 not integrated"})
	started := ev(core.EvTriageStarted, 0, "", core.TriageStartedData{Session: "s1"})
	done := startedRun(t, f.st, "tr1", "", stopped, started, ev(core.EvTriageFinished, 0, "", core.TriageFinishedData{
		Kind: "flaky test", Next: "resume as it is", Confidence: "high", Finished: true, CostUSD: 0.4}))
	write(t, filepath.Join(done.Dir(), core.TriageFile), "# Triage\n\n**Cause**: TestLoad timed out at store_test.go:42 <once>.\n"+
		"The log says \"deadline exceeded\".\n\n**Kind**: flaky test\n\n**Next step**: resume as it is\n\n**Confidence**: high\n")
	body := f.page(t, "/runs/"+done.ID(), `<section id="triage">`, "TestLoad timed out at store_test.go:42 &lt;once&gt;.",
		"deadline exceeded", `<dd class="triage-kind">flaky test</dd>`, `<dd class="triage-next">resume as it is</dd>`,
		`<dd class="triage-confidence">high</dd>`)
	if strings.Contains(body, "Triage did not finish") {
		t.Error("a finished triage says it did not finish")
	}
	var p RunPage
	f.api(t, "/api/runs/"+done.ID(), &p)
	if p.Triage == nil || p.Triage.Kind != "flaky test" || !strings.HasPrefix(p.Triage.Cause, "TestLoad timed out") || p.Triage.Note != "" {
		t.Errorf("JSON: %+v", p.Triage)
	}

	failed := startedRun(t, f.st, "tr2", "", stopped, started, ev(core.EvTriageFinished, 0, "", core.TriageFinishedData{}))
	body = f.page(t, "/runs/"+failed.ID(), `<section id="triage">`, "Triage did not finish")
	if strings.Contains(body, "triage-kind") {
		t.Error("a triage that did not finish shows a kind")
	}
	running := startedRun(t, f.st, "tr3", "", stopped, started)
	f.page(t, "/runs/"+running.ID(), "Triage is reading why the run ended")

	none := startedRun(t, f.st, "tr4", "", stopped)
	if body = f.page(t, "/runs/"+none.ID()); strings.Contains(body, `id="triage"`) || strings.Contains(body, "Triage") {
		t.Error("a run without triage shows a triage block")
	}
	var np RunPage
	f.api(t, "/api/runs/"+none.ID(), &np)
	if np.Triage != nil {
		t.Errorf("JSON of a run without triage: %+v", np.Triage)
	}
}

// TestParseTriage reads triage.md with headings as well as bold labels.
func TestParseTriage(t *testing.T) {
	got := parseTriage([]byte("## Cause\n\nThe plan names a file that does not exist.\n\n## Kind\nplan error\n## Next step\nchange the plan: drop 2.3\n## Confidence\nmedium\n"))
	want := triageParts{cause: "The plan names a file that does not exist.", kind: "plan error", next: "change the plan: drop 2.3", confidence: "medium"}
	if got != want {
		t.Fatalf("%+v", got)
	}
	if got := parseTriage(nil); got != (triageParts{}) {
		t.Fatalf("empty: %+v", got)
	}
	if got := parseTriage([]byte("Causes are many.\nKindly ignore.\n")); got != (triageParts{}) {
		t.Fatalf("words that only begin like a label: %+v", got)
	}
}
