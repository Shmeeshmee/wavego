package web

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// errorOf is the "error" of a JSON answer.
func errorOf(t *testing.T, body string) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatalf("not JSON: %v: %s", err, body)
	}
	s, _ := m["error"].(string)
	return s
}

// TestFlowControlUnknownFlow: stop and resume of a flow that does not exist answer 404 with the sentence of
// add, and no file path or Go error text; any other refusal stays 409, a file error without its path.
func TestFlowControlUnknownFlow(t *testing.T) {
	t.Parallel()
	const path = "/tmp/wavego-test-home/flows/example-app/f9/state.json"
	f := newFakeFlows()
	a := flowsServer(t, f)
	f.err = fmt.Errorf("no flow f9: %w", &fs.PathError{Op: "open", Path: path, Err: fs.ErrNotExist})
	for _, action := range []string{"stop", "resume"} {
		rec := a.do("POST", "/api/flows", testToken, `{"action":"`+action+`","flow":"f9","confirm":true}`)
		if rec.Code != http.StatusNotFound || errorOf(t, rec.Body.String()) != "Nothing was done: there is no flow f9." {
			t.Errorf("%s of an unknown flow: %d %s", action, rec.Code, rec.Body)
		}
		if b := rec.Body.String(); strings.Contains(b, "/tmp") || strings.Contains(b, "open") || strings.Contains(b, "no such file") {
			t.Errorf("%s: the answer shows a path or a Go error: %s", action, b)
		}
	}
	f.err = fmt.Errorf("load: %w", &fs.PathError{Op: "open", Path: path, Err: fs.ErrPermission})
	rec := a.do("POST", "/api/flows", testToken, `{"action":"stop","flow":"f9","confirm":true}`)
	if e := errorOf(t, rec.Body.String()); rec.Code != http.StatusConflict || strings.Contains(e, "/tmp") ||
		e != "Nothing was done: flow f9 cannot be stopped now, because its files cannot be read (permission denied)." {
		t.Errorf("stop with an unreadable file: %d %s", rec.Code, rec.Body)
	}
	f.err = fmt.Errorf("flow f9 is finished already")
	if rec := a.do("POST", "/api/flows", testToken, `{"action":"stop","flow":"f9","confirm":true}`); rec.Code != http.StatusConflict ||
		errorOf(t, rec.Body.String()) != "Flow f9 is finished already." {
		t.Errorf("stop of an ended flow: %d %s", rec.Code, rec.Body)
	}
}

// TestViewsCheckedLikeTheOverview: a view the Overview would refuse with 400 is refused with the Overview's own
// message; one it shows (a plural bucket too) is saved.
func TestViewsCheckedLikeTheOverview(t *testing.T) {
	t.Parallel()
	a := newActServer(t, openTestStore(t), nil)
	for name, p := range map[string]url.Values{
		"from after to": {"from": {"2026-11-30"}, "to": {"2026-11-01"}},
		"bad bucket":    {"range": {"30d"}, "bucket": {"fortnight"}},
		"bad range":     {"range": {"forever"}},
		"bad date":      {"from": {"yesterday"}},
	} {
		ov := a.do("GET", "/api/overview?"+p.Encode(), "", "")
		if ov.Code != http.StatusBadRequest {
			t.Fatalf("%s: the Overview answers %d %s", name, ov.Code, ov.Body)
		}
		want := errorOf(t, ov.Body.String())
		b, _ := json.Marshal(map[string]string{"name": "v", "range": p.Get("range"), "from": p.Get("from"), "to": p.Get("to"), "bucket": p.Get("bucket")})
		rec := a.do("POST", "/api/views", testToken, string(b))
		if rec.Code != http.StatusBadRequest || errorOf(t, rec.Body.String()) != want {
			t.Errorf("%s: %d %s, want 400 %q", name, rec.Code, rec.Body, want)
		}
	}
	if err := checkOverviewParams("project:example-app", "", "2026-11-30", "2026-11-01", ""); err == nil || errCode(err) != http.StatusBadRequest {
		t.Errorf("checkOverviewParams of from after to: %v", err)
	}
	if err := checkOverviewParams("", "30d", "", "", "days"); err != nil {
		t.Errorf("checkOverviewParams of a plural bucket: %v", err)
	}
	rec := a.do("POST", "/api/views", testToken, `{"name":"november","from":"2026-11-01","to":"2026-11-30","bucket":"day"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "november") {
		t.Errorf("a valid view: %d %s", rec.Code, rec.Body)
	}
}

// TestBodiesOverTheLimit: every JSON body the page reads answers 413 with its limit when it is over it, never
// "must be a JSON object".
func TestBodiesOverTheLimit(t *testing.T) {
	t.Parallel()
	big := func(n int) string { return `{"name": "` + strings.Repeat("x", n) + `"}` }
	check := func(what string, code int, body, kb string) {
		t.Helper()
		if code != http.StatusRequestEntityTooLarge || errorOf(t, body) != "Nothing was done: the request body is over "+kb+" KB." {
			t.Errorf("%s: %d %s", what, code, body)
		}
	}

	s, _ := settingsServer(t)
	rec := postSettings(s, `{"memory.max_sessions": "`+strings.Repeat("9", 70<<10)+`"}`, "127.0.0.1:7878", "http://127.0.0.1:7878", testToken)
	check("settings of 70 KB", rec.Code, rec.Body.String(), "64")

	a := flowsServer(t, newFakeFlows())
	for path, kb := range map[string]string{
		"/api/views":        "16",
		"/api/views/remove": "4",
		"/api/flows":        "16",
		"/api/runs/al/stop": "4",
	} {
		rec := a.do("POST", path, testToken, big(70<<10))
		check(path, rec.Code, rec.Body.String(), kb)
	}

	in := &fakeInbox{did: "recorded"}
	q := inboxServer(t, in)
	rec = q.do("POST", "/api/questions/p:r1:2.1/answer", testToken, `{"text": "`+strings.Repeat("x", 70<<10)+`"}`)
	check("question answer", rec.Code, rec.Body.String(), "64")
	if len(in.asked) != 0 {
		t.Errorf("an answer over the limit was passed on: %+v", in.asked)
	}

	rs := newRemoteServers(t)
	resp := do(t, rs.remote, "POST", "/pair", "", "", `{"code": "`+strings.Repeat("x", 8<<10)+`"}`)
	check("pairing", resp.StatusCode, bodyOf(t, resp), "4")

	// Under the limit, a body that is not JSON keeps its own 400.
	if rec := a.do("POST", "/api/views", testToken, `not json`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "JSON object") {
		t.Errorf("not JSON: %d %s", rec.Code, rec.Body)
	}
}

// TestReadJSON: the shared helper reads a body, answers 413 over its limit and 400 for one that is not JSON.
func TestReadJSON(t *testing.T) {
	t.Parallel()
	var v struct{ A int }
	for body, code := range map[string]int{`{"A": 1}`: 0, `{"A": "` + strings.Repeat("x", 2<<10) + `"}`: 413, `nope`: 400} {
		req, _ := http.NewRequest("POST", "/", strings.NewReader(body))
		rec := httptest.NewRecorder()
		ok := readJSON(rec, req, 1<<10, &v)
		if ok != (code == 0) || (code != 0 && rec.Code != code) {
			t.Errorf("%.20s: ok %v, %d %s", body, ok, rec.Code, rec.Body)
		}
	}
}
