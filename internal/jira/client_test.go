package jira

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testEmail   = "bot@example.com"
	testProject = "APP"
)

// seen is one request the fake Jira got.
type seen struct {
	Method, Path, Query string
	Body                string
	User, Pass          string
	OK                  bool // basic auth present
}

// fakeJira is an httptest Jira: routes by "METHOD /path" give the answer; every request is recorded.
type fakeJira struct {
	t      *testing.T
	srv    *httptest.Server
	mu     sync.Mutex
	got    []seen
	routes map[string]func(w http.ResponseWriter, r *http.Request, body string)
}

func newFake(t *testing.T) *fakeJira {
	t.Helper()
	f := &fakeJira{t: t, routes: map[string]func(http.ResponseWriter, *http.Request, string){}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		u, p, ok := r.BasicAuth()
		f.mu.Lock()
		f.got = append(f.got, seen{r.Method, r.URL.Path, r.URL.RawQuery, string(b), u, p, ok})
		h := f.routes[r.Method+" "+r.URL.Path]
		f.mu.Unlock()
		if h == nil {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"errorMessages":["Issue does not exist or you do not have permission to see it."],"errors":{}}`)
			return
		}
		h(w, r, string(b))
	}))
	t.Cleanup(f.srv.Close)
	return f
}

// on sets the answer of "METHOD /path": a status and a JSON body.
func (f *fakeJira) on(route string, status int, body string) {
	f.handle(route, func(w http.ResponseWriter, _ *http.Request, _ string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	})
}

func (f *fakeJira) handle(route string, h func(http.ResponseWriter, *http.Request, string)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.routes[route] = h
}

func (f *fakeJira) requests() []seen {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]seen{}, f.got...)
}

func (f *fakeJira) config() Config {
	return Config{Site: f.srv.URL, Email: testEmail, Token: secret, Project: testProject}
}

// forge returns the forge on the fake, with waits recorded instead of slept.
func (f *fakeJira) forge(t *testing.T, done string, waits *[]time.Duration) *forge {
	t.Helper()
	c := f.config()
	c.Done = done
	fi, err := New(c, nil)
	if err != nil {
		t.Fatal(err)
	}
	fg := fi.(*forge)
	fg.c.wait = func(_ context.Context, d time.Duration) error {
		if waits != nil {
			*waits = append(*waits, d)
		}
		return nil
	}
	return fg
}

// checkAuth: every request carried the e-mail and the token as basic auth.
func checkAuth(t *testing.T, got []seen) {
	t.Helper()
	for _, s := range got {
		if !s.OK || s.User != testEmail || s.Pass != secret {
			t.Errorf("%s %s: basic auth %q %v", s.Method, s.Path, s.User, s.OK)
		}
	}
}

// noToken fails when s holds the token.
func noToken(t *testing.T, what, s string) {
	t.Helper()
	if strings.Contains(s, secret) {
		t.Errorf("%s holds the token: %s", what, s)
	}
}

func jsonOf(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatalf("%v: %s", err, s)
	}
	return m
}

// TestSiteRefused: http only on loopback; anything but a bare site is refused, as are a missing e-mail or
// token; no error holds the token.
func TestSiteRefused(t *testing.T) {
	for _, tc := range []struct{ site, want string }{
		{"http://example.atlassian.net", "must use https"},
		{"ftp://example.atlassian.net", "must use https"},
		{"", "no site"},
		{"https://user:pw@example.atlassian.net", "not of the form"},
		{"https://example.atlassian.net/jira", "not of the form"},
		{"example.atlassian.net", "not of the form"},
		{"https://example.com", "not a Jira Cloud site"},
		{"https://example.atlassian.net.example.com", "not a Jira Cloud site"},
		{"https://evilatlassian.net", "not a Jira Cloud site"},
	} {
		_, err := New(Config{Site: tc.site, Email: testEmail, Token: secret, Project: testProject}, nil)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: %v, want %q", tc.site, err, tc.want)
			continue
		}
		noToken(t, "error", err.Error())
	}
	for _, site := range []string{"https://example.atlassian.net/", "https://Example.Atlassian.NET", "http://127.0.0.1:8080", "http://localhost:9", "https://127.0.0.1:8443"} {
		if _, err := New(Config{Site: site, Email: testEmail, Token: secret, Project: testProject}, nil); err != nil {
			t.Errorf("%q: %v", site, err)
		}
	}
	for _, c := range []Config{
		{Site: "https://example.atlassian.net", Token: secret, Project: testProject},
		{Site: "https://example.atlassian.net", Email: testEmail, Project: testProject},
		{Site: "https://example.atlassian.net", Email: testEmail, Token: secret},
	} {
		if _, err := New(c, nil); err == nil {
			t.Errorf("%+v: no error", c)
		}
	}
	if _, err := Check(context.Background(), Config{Site: "http://example.atlassian.net", Email: testEmail, Token: secret}); err == nil {
		t.Error("Check over http: no error")
	}
}

// TestRetryAfter429: a 429 with Retry-After is waited for, as long as it says, and tried once more.
func TestRetryAfter429(t *testing.T) {
	f := newFake(t)
	n := 0
	f.handle("GET /rest/api/3/myself", func(w http.ResponseWriter, _ *http.Request, _ string) {
		n++
		if n == 1 {
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = io.WriteString(w, `{"accountId":"acc-1","displayName":"Bot"}`)
	})
	var waits []time.Duration
	fg := f.forge(t, "", &waits)
	me, err := fg.Me()
	if err != nil || me != "acc-1" {
		t.Fatalf("%q %v", me, err)
	}
	if len(waits) != 1 || waits[0] != 7*time.Second || n != 2 {
		t.Errorf("waits %v, calls %d", waits, n)
	}
	// Read once: a second Me makes no call.
	if me, _ := fg.Me(); me != "acc-1" || n != 2 {
		t.Errorf("second Me: %q, calls %d", me, n)
	}
}

// TestRetryOnce: a 503 twice is an error after one retry; a Retry-After past 60s waits 60s.
func TestRetryOnce(t *testing.T) {
	f := newFake(t)
	n := 0
	f.handle("GET /rest/api/3/myself", func(w http.ResponseWriter, _ *http.Request, _ string) {
		n++
		w.Header().Set("Retry-After", "600")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, `{"message":"down for upkeep"}`)
	})
	var waits []time.Duration
	_, err := f.forge(t, "", &waits).Me()
	want := "jira: GET /rest/api/3/myself: 503 Service Unavailable: down for upkeep"
	if err == nil || err.Error() != want {
		t.Errorf("%v, want %q", err, want)
	}
	if n != 2 || len(waits) != 1 || waits[0] != 60*time.Second {
		t.Errorf("calls %d, waits %v", n, waits)
	}
}

// TestNoRetryOfWrites: a 503 of a create, comment, remote link or transition is not repeated, as Jira may have
// run it; a 429 is, and so is a 503 of a read, a label edit or the search.
func TestNoRetryOfWrites(t *testing.T) {
	f := newFake(t)
	n := 0
	f.handle("POST /rest/api/3/issue/10003/comment", func(w http.ResponseWriter, _ *http.Request, _ string) {
		n++
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	c, err := newClient(f.config())
	if err != nil {
		t.Fatal(err)
	}
	var waits []time.Duration
	c.wait = func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }
	if err := c.comment(context.Background(), 10003, json.RawMessage(`{}`)); err == nil || !strings.Contains(err.Error(), "503") {
		t.Errorf("comment: %v", err)
	}
	if n != 1 || len(waits) != 0 {
		t.Errorf("calls %d, waits %v", n, waits)
	}
	for _, tc := range []struct {
		method, path string
		status       int
		want         bool
	}{
		{http.MethodPost, "/rest/api/3/issue", 503, false},
		{http.MethodPost, "/rest/api/3/issue/1/comment", 503, false},
		{http.MethodPost, "/rest/api/3/issue/1/remotelink", 503, false},
		{http.MethodPost, "/rest/api/3/issue/1/transitions", 503, false},
		{http.MethodPost, "/rest/api/3/issue/1/transitions", 429, true},
		{http.MethodPost, "/rest/api/3/search/jql", 503, true},
		{http.MethodGet, "/rest/api/3/myself", 503, true},
		{http.MethodPut, "/rest/api/3/issue/1", 503, true},
		{http.MethodGet, "/rest/api/3/myself", 500, false},
	} {
		if got := retryable(tc.method, tc.path, tc.status); got != tc.want {
			t.Errorf("%s %s %d: %v, want %v", tc.method, tc.path, tc.status, got, tc.want)
		}
	}
}

// TestRetryAfterValues: seconds, an HTTP date, nothing and garbage.
func TestRetryAfterValues(t *testing.T) {
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	for v, want := range map[string]time.Duration{
		"3": 3 * time.Second, "0": 0, "61": 60 * time.Second, "": time.Second, "soon": time.Second,
		now.Add(5 * time.Second).Format(http.TimeFormat): 5 * time.Second,
		now.Add(-time.Hour).Format(http.TimeFormat):      0,
	} {
		if got := retryAfter(v, now); got != want {
			t.Errorf("%q: %v, want %v", v, got, want)
		}
	}
}

// TestErrorWording: an error names the call, the status and Jira's own message, never the token, even when
// Jira's answer echoes it.
func TestErrorWording(t *testing.T) {
	f := newFake(t)
	f.on("GET /rest/api/3/issue/10001", 401, `{"errorMessages":["Bad token `+secret+`"]}`)
	f.on("PUT /rest/api/3/issue/10002", 400, `{"errorMessages":[],"errors":{"labels":"The label 'a b' contains spaces."}}`)
	f.on("POST /rest/api/3/issue/10003/comment", 500, "<html>oops\nmore</html>")
	fg := f.forge(t, "", nil)
	_, err1 := fg.Issue(10001)
	err2 := fg.AddLabels(10002, "a b")
	err3 := fg.CommentIssue(10003, "hi")
	_, err4 := fg.Issue(10404)
	for _, tc := range []struct {
		err  error
		want string
	}{
		{err1, "jira: GET /rest/api/3/issue/10001: 401 Unauthorized: Bad token [token]"},
		{err2, "jira: PUT /rest/api/3/issue/10002: 400 Bad Request: labels: The label 'a b' contains spaces."},
		{err3, "jira: POST /rest/api/3/issue/10003/comment: 500 Internal Server Error: <html>oops"},
		{err4, "jira: GET /rest/api/3/issue/10404: 404 Not Found: Issue does not exist or you do not have permission to see it."},
	} {
		if tc.err == nil || tc.err.Error() != tc.want {
			t.Errorf("%v\nwant %s", tc.err, tc.want)
		}
		if tc.err != nil {
			noToken(t, "error", tc.err.Error())
		}
	}
	// A site that does not answer: the call is named, the token is not.
	f.srv.Close()
	_, err := fg.LabeledIssues("wavego")
	if err == nil || !strings.HasPrefix(err.Error(), "jira: POST /rest/api/3/search/jql: ") {
		t.Errorf("closed: %v", err)
	} else {
		noToken(t, "error", err.Error())
	}
}

// TestCheck: the account and the project's name; a missing project names the call.
func TestCheck(t *testing.T) {
	f := newFake(t)
	f.on("GET /rest/api/3/myself", 200, `{"accountId":"acc-1","displayName":"Wave Bot"}`)
	f.on("GET /rest/api/3/project/APP", 200, `{"id":"10000","key":"APP","name":"The App"}`)
	res, err := Check(context.Background(), f.config())
	if err != nil || res != (CheckResult{AccountID: "acc-1", Name: "Wave Bot", ProjectName: "The App"}) {
		t.Errorf("%+v %v", res, err)
	}
	c := f.config()
	c.Project = ""
	if res, err := Check(context.Background(), c); err != nil || res.ProjectName != "" || res.AccountID != "acc-1" {
		t.Errorf("no project: %+v %v", res, err)
	}
	c.Project = "NOPE"
	if _, err := Check(context.Background(), c); err == nil || !strings.Contains(err.Error(), "GET /rest/api/3/project/NOPE: 404") {
		t.Errorf("missing project: %v", err)
	}
	checkAuth(t, f.requests())
}
