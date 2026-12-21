package e2e

// The end-to-end checks of the v2.24 fixes, with the real binary: `wavego serve` answers an unknown API route
// with the JSON 404, a known one with the wrong method with the JSON 405, and an unknown page with the list of
// every page (X1); it refuses the stop or resume of a flow that does not exist with 404, a view the Overview
// would refuse with the Overview's message, and a body over its limit with 413 (X2); and a test run's report
// has the test run's own header and outcome (X3).

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// pageToken reads the write token from the page at base.
func pageToken(t *testing.T, base string) string {
	t.Helper()
	code, _, body := Get(t, base+"/")
	m := metaToken.FindStringSubmatch(body)
	if code != http.StatusOK || m == nil {
		t.Fatalf("GET /: %d, no token in the page", code)
	}
	return m[1]
}

// send makes a request to url with the token (when given) and a body, and returns the status, the
// Content-Type and the body of the answer.
func send(t *testing.T, method, u, tok, body string) (int, string, string) {
	t.Helper()
	req, err := http.NewRequest(method, u, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if tok != "" {
		req.Header.Set("X-Wavego-Token", tok)
	}
	resp, err := (&http.Client{Timeout: time.Minute}).Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, u, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header.Get("Content-Type"), string(b)
}

// jsonError is the "error" of a JSON object answer; the test fails when the answer is not one.
func jsonError(t *testing.T, what, body string) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatalf("%s: not a JSON object (%v): %s", what, err, body)
	}
	e, _ := m["error"].(string)
	return e
}

// TestE2EV224NotFound: the real page answers any unknown /api/ request, whatever its method, with the JSON 404
// that points to docs/PAGE.md, a known API path with the wrong method with a JSON 405, and an unknown page
// with a 404 page that lists every page (SPEC X1).
func TestE2EV224NotFound(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	base := h.Serve()
	for _, method := range []string{"GET", "POST", "PUT", "DELETE", "PATCH"} {
		for _, path := range []string{"/api/nothing", "/api/runs/r1/nothing/at/all"} {
			code, ctype, body := send(t, method, base+path, "", "")
			want := "no API route " + method + " " + path + "; the API routes are listed in docs/PAGE.md"
			if code != http.StatusNotFound || !strings.HasPrefix(ctype, "application/json") || jsonError(t, method+" "+path, body) != want {
				t.Errorf("%s %s: %d %s %s, want 404 JSON %q", method, path, code, ctype, body, want)
			}
		}
	}
	code, ctype, body := send(t, "DELETE", base+"/api/queue", "", "")
	if code != http.StatusMethodNotAllowed || !strings.HasPrefix(ctype, "application/json") || !strings.Contains(jsonError(t, "DELETE /api/queue", body), "GET") {
		t.Errorf("DELETE /api/queue: %d %s %s, want 405 JSON naming GET", code, ctype, body)
	}
	code, _, body = Get(t, base+"/nothing/here")
	if code != http.StatusNotFound {
		t.Fatalf("GET /nothing/here: %d", code)
	}
	for _, p := range []string{"/overview", "/compare", "/flows", "/questions", "/tickets", "/tests", "/settings", "/runs/"} {
		if !strings.Contains(body, p) {
			t.Errorf("the not-found page does not list %s:\n%s", p, body)
		}
	}
}

// TestE2EV224Refusals: the real page refuses the stop and the resume of a flow that does not exist with 404
// and the sentence of add, a view the Overview would refuse with 400 and the Overview's own message (and does
// not save it), and a body over its limit with 413 and the limit (SPEC X2).
func TestE2EV224Refusals(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	base := h.Serve()
	tok := pageToken(t, base)

	for _, action := range []string{"stop", "resume"} {
		code, ctype, body := send(t, "POST", base+"/api/flows", tok, `{"action":"`+action+`","flow":"f9","confirm":true}`)
		if code != http.StatusNotFound || !strings.HasPrefix(ctype, "application/json") ||
			jsonError(t, action, body) != "Nothing was done: there is no flow f9." {
			t.Errorf("%s of an unknown flow: %d %s %s", action, code, ctype, body)
		}
		if strings.Contains(body, h.Home) || strings.Contains(body, "no such file") {
			t.Errorf("%s: the answer shows a path or a Go error: %s", action, body)
		}
	}

	for name, p := range map[string]url.Values{
		"from after to": {"from": {"2026-11-30"}, "to": {"2026-11-01"}},
		"bad bucket":    {"range": {"30d"}, "bucket": {"fortnight"}},
		"bad range":     {"range": {"forever"}},
	} {
		code, _, ov := send(t, "GET", base+"/api/overview?"+p.Encode(), "", "")
		if code != http.StatusBadRequest {
			t.Fatalf("%s: the Overview answers %d %s", name, code, ov)
		}
		want := jsonError(t, "overview "+name, ov)
		b, _ := json.Marshal(map[string]string{"name": "bad view", "range": p.Get("range"), "from": p.Get("from"), "to": p.Get("to"), "bucket": p.Get("bucket")})
		code, _, body := send(t, "POST", base+"/api/views", tok, string(b))
		if code != http.StatusBadRequest || jsonError(t, "view "+name, body) != want {
			t.Errorf("view %s: %d %s, want 400 %q", name, code, body, want)
		}
	}
	if _, _, views := send(t, "GET", base+"/api/views", "", ""); strings.Contains(views, "bad view") {
		t.Errorf("a refused view was saved: %s", views)
	}
	if code, _, body := send(t, "POST", base+"/api/views", tok, `{"name":"november","from":"2026-11-01","to":"2026-11-30","bucket":"day"}`); code != http.StatusOK {
		t.Errorf("a valid view: %d %s", code, body)
	}

	for path, kb := range map[string]string{"/api/settings": "64", "/api/views": "16", "/api/views/remove": "4", "/api/flows": "16"} {
		code, _, body := send(t, "POST", base+path, tok, `{"name":"`+strings.Repeat("x", 70<<10)+`"}`)
		if want := "Nothing was done: the request body is over " + kb + " KB."; code != http.StatusRequestEntityTooLarge || jsonError(t, path, body) != want {
			t.Errorf("%s over the limit: %d %s, want 413 %q", path, code, body, want)
		}
	}
}

// TestE2EV224TestRunReport: the report of a test run (`wavego report`, and its --json status) has the test
// run's own header (where, the base URL, the commit, the areas) and outcome (findings and filed issues), and
// no plan, feature branch, integration or pull request (SPEC X3).
func TestE2EV224TestRunReport(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	h.Forge()
	appURL, command, _ := localApp(t, h)
	withTests(h, testsFile(appURL, command))
	sha := h.Git("rev-parse", "HEAD")
	for _, p := range []string{usersPkg, ordersPkg, checkoutPkg} {
		h.Script(p, findingsScript(p, nil, nil))
	}
	out := mustRun(t, h, 0, "test", "--local")
	dirs := testRuns(h)
	if len(dirs) != 1 {
		t.Fatalf("%d test runs, want 1\n%s", len(dirs), out)
	}
	runID := filepath.Base(dirs[0])

	rep := mustRun(t, h, 0, "report", runID)
	for _, want := range []string{
		"- Test on local at " + appURL + "\n",
		"- Commit: " + sha[:7],
		"- Areas: " + usersArea + ", " + ordersArea + ", " + checkoutArea + "\n",
		"## Outcome",
		"- Findings: 0\n",
		"- Filed issues: 0\n",
	} {
		if !strings.Contains(rep, want) {
			t.Errorf("the test run's report lacks %q:\n%s", want, rep)
		}
	}
	for _, not := range []string{"- Plan:", "feature branch", "Integration of batch", "- Pull request:", "- Pushed:"} {
		if strings.Contains(rep, not) {
			t.Errorf("the test run's report has %q:\n%s", not, rep)
		}
	}

	var doc struct {
		Kind string `json:"kind"`
		Test *struct {
			Where   string   `json:"where"`
			BaseURL string   `json:"base_url"`
			Commit  string   `json:"commit"`
			Areas   []string `json:"areas"`
		} `json:"test"`
	}
	js := mustRun(t, h, 0, "status", runID, "--json")
	if err := json.Unmarshal([]byte(js), &doc); err != nil {
		t.Fatalf("wavego status --json: %v\n%s", err, js)
	}
	if doc.Kind != "test" || doc.Test == nil || doc.Test.Where != "local" || doc.Test.BaseURL != appURL || doc.Test.Commit != sha ||
		len(doc.Test.Areas) != 3 {
		t.Errorf("the test run's status: %s", js)
	}
}
