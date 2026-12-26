package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func (f *fixture) do(t *testing.T, method, path string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(method, f.srv.URL+path, strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var b strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(buf)
		b.Write(buf[:n])
		if err != nil {
			break
		}
	}
	return resp, b.String()
}

func jsonError(t *testing.T, body string) string {
	t.Helper()
	var m map[string]string
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, body)
	}
	return m["error"]
}

func TestUnknownAPIRouteIsJSON404(t *testing.T) {
	f := setup(t)
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete} {
		for _, path := range []string{"/api/x", "/api/runs/" + f.ids[0] + "/nothing/here/at/all"} {
			resp, body := f.do(t, method, path)
			if resp.StatusCode != http.StatusNotFound || resp.Header.Get("Content-Type") != "application/json" {
				t.Fatalf("%s %s: %d %s\n%s", method, path, resp.StatusCode, resp.Header.Get("Content-Type"), body)
			}
			want := "no API route " + method + " " + path + "; the API routes are listed in docs/PAGE.md"
			if got := jsonError(t, body); got != want {
				t.Errorf("%s %s: error %q, want %q", method, path, got, want)
			}
		}
	}
}

func TestWrongMethodOnAPIRouteIsJSON405(t *testing.T) {
	f := setup(t)
	for _, c := range []struct{ method, path, allow string }{
		{http.MethodPost, "/api/queue", "GET, HEAD"},
		{http.MethodDelete, "/api/settings", "GET, HEAD, POST"},
		{http.MethodGet, "/api/questions/q1/answer", "POST"},
		{http.MethodGet, "/api/views/remove", "POST"},
	} {
		resp, body := f.do(t, c.method, c.path)
		if resp.StatusCode != http.StatusMethodNotAllowed || resp.Header.Get("Content-Type") != "application/json" {
			t.Fatalf("%s %s: %d %s\n%s", c.method, c.path, resp.StatusCode, resp.Header.Get("Content-Type"), body)
		}
		if got := resp.Header.Get("Allow"); got != c.allow {
			t.Errorf("%s %s: Allow %q, want %q", c.method, c.path, got, c.allow)
		}
		if got := jsonError(t, body); !strings.Contains(got, c.method+" is not answered at "+c.path) {
			t.Errorf("%s %s: error %q", c.method, c.path, got)
		}
	}
}

func TestNotFoundPageListsEveryPage(t *testing.T) {
	f := setup(t)
	code, ct, body := f.get(t, "/no-such-page")
	if code != http.StatusNotFound || !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("GET /no-such-page: %d %s\n%s", code, ct, body)
	}
	for _, p := range []string{"/compare", "/tests", "/overview", "/flows", "/questions", "/tickets", "/settings", "/runs/&lt;id&gt;"} {
		if !strings.Contains(body, p) {
			t.Errorf("the not-found page does not name %s:\n%s", p, body)
		}
	}
	if !strings.Contains(body, "the pages are /, /overview, /compare, /flows, /questions, /tickets, /tests, /reports, /removed, /settings and /runs/&lt;id&gt;") {
		t.Errorf("the not-found page's list:\n%s", body)
	}
}

// pageSections are the top-level sections of the page among patterns: the first path segment of every GET
// route outside /api/ and /static/ whose answer is not a redirect (the old /graphs and /weekly). "" is the
// queue at "/".
func pageSections(t *testing.T, s *Server, patterns []string) []string {
	t.Helper()
	var out []string
	for _, p := range patterns {
		method, path, ok := strings.Cut(p, " ")
		if !ok || method != http.MethodGet || strings.HasPrefix(path, "/api/") || strings.HasPrefix(path, "/static/") {
			continue
		}
		first, _, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
		if first == "{$}" {
			first = ""
		}
		if strings.HasPrefix(first, "{") {
			t.Fatalf("route %s starts with a wildcard: no section to compare", p)
		}
		if first != "" && path == "/"+first {
			rec := httptest.NewRecorder()
			s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
			if rec.Code == http.StatusMovedPermanently || rec.Code == http.StatusFound {
				continue
			}
		}
		if !slices.Contains(out, first) {
			out = append(out, first)
		}
	}
	slices.Sort(out)
	return out
}

// listSections are the first path segments of pageList.
func listSections(list []string) []string {
	var out []string
	for _, p := range list {
		first, _, _ := strings.Cut(strings.TrimPrefix(p, "/"), "/")
		if !slices.Contains(out, first) {
			out = append(out, first)
		}
	}
	slices.Sort(out)
	return out
}

func TestPageListMatchesRoutes(t *testing.T) {
	f := setup(t)
	s, err := New(Options{Store: f.st})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := listSections(pageList), pageSections(t, s, s.routes); !slices.Equal(got, want) {
		t.Errorf("pageList sections %q, the registered page routes have %q: list the new page in pageList", got, want)
	}
	// Every entry of the list is a registered route ("<id>" stands for a wildcard).
	for _, p := range pageList {
		pattern := "GET " + strings.ReplaceAll(p, "<id>", "{id}")
		if p == "/" {
			pattern = "GET /{$}"
		}
		if !slices.Contains(s.routes, pattern) {
			t.Errorf("pageList names %s, but no route %q is registered", p, pattern)
		}
	}
	// The comparison fails when a page route is added without its entry.
	added := append(slices.Clone(s.routes), "GET /newpage", "GET /newpage/{id}")
	if got, want := listSections(pageList), pageSections(t, s, added); slices.Equal(got, want) {
		t.Errorf("an added GET /newpage went unnoticed: %q", want)
	}
	if !slices.Contains(pageSections(t, s, added), "newpage") {
		t.Errorf("an added GET /newpage is not seen as a page")
	}
}
