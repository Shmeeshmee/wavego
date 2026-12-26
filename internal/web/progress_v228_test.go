package web

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/progress"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// TestReports: the list and the page of the kept progress reports (v2.28 SPEC S8).
func TestReports(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	now := time.Date(2026, 12, 23, 18, 0, 0, 0, time.UTC)
	st, err := store.OpenWith(home, store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s, err := New(Options{Store: st, Token: testToken, Clock: core.NewFakeClock(now), Location: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		return rec
	}
	if b := get("/reports").Body.String(); !strings.Contains(b, "There is no report yet.") {
		t.Error("an empty list does not say so")
	}
	const evil = `<script>alert(1)</script>`
	made := now.Add(-2 * time.Hour)
	d := progress.Data{Project: "example-app", From: made.AddDate(0, 0, -7), To: made, Made: made,
		Facts: []progress.Fact{{Key: "cost", Label: "Cost", Text: "$45.53", Value: 45.53}, {Key: "done", Label: "Packages done", Text: "31", Value: 31}},
		Plans: []progress.PlanLine{{Title: evil, Run: "r1", Status: "finished"}}}
	ps := progress.Store{Home: home}
	for id, story := range map[string]*progress.Story{
		"20261223-160000": nil, // its writer is gone: two hours is too long
		"20261223-160001": {Moved: []string{"The export moved."}}, "20261223-160002": {Missing: "the story is turned off"}} {
		if err := ps.Save(progress.Report{ID: id, Data: d, Story: story}); err != nil {
			t.Fatal(err)
		}
	}
	d.Made = now
	if err := ps.Save(progress.Report{ID: "20261223-180000", Data: d}); err != nil {
		t.Fatal(err)
	}
	b := get("/reports").Body.String()
	for _, want := range []string{`href="/reports/example-app/20261223-180000"`, "16 December to 23 December 2026", "2 h ago", "$45.53", "being written", "written", "none"} {
		if !strings.Contains(b, want) {
			t.Errorf("the list lacks %q", want)
		}
	}
	var api ReportsPage
	if err := json.Unmarshal(get("/api/reports").Body.Bytes(), &api); err != nil || len(api.Reports) != 4 || api.Reports[0].Story != "being written" ||
		api.Reports[1].Story != "none" || api.Reports[2].Story != "written" || !strings.Contains(api.Reports[3].Why, "ended") {
		t.Errorf("%v %+v", err, api)
	}
	rec := get("/reports/example-app/20261223-160001")
	page := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(page, "The export moved.") || strings.Contains(page, "<script") || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
		t.Errorf("the report: %d %s", rec.Code, page)
	}
	list := get("/reports").Header()
	for _, h := range []string{"Content-Security-Policy", "X-Content-Type-Options"} {
		if v := rec.Header().Get(h); v == "" || v != list.Get(h) {
			t.Errorf("%s of a report is %q, of a page %q", h, v, list.Get(h))
		}
	}
	for _, path := range []string{"/reports/example-app/20261223-160009", "/reports/example-app/x", "/reports/..%2F..%2Fx/20261223-160001"} {
		if rec := get(path); rec.Code != 404 {
			t.Errorf("%s: %d, want 404", path, rec.Code)
		}
	}
}
