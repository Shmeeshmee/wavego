package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/store"
)

// TestRunPageHasTimelineAndCompare: the run page carries the timeline section and the compare link of
// INTERFACES §5 above the package table, and loads the timeline script.
func TestRunPageHasTimelineAndCompare(t *testing.T) {
	t.Parallel()
	f := setup(t)
	id := f.ids[0]
	body := f.page(t, "/runs/"+id)
	want := `<section id="timeline" data-run="` + id + `"></section>` + "\n" +
		`<p id="run-links" class="run-links"><a href="/compare?a=` + id + `">Compare with another run</a></p>`
	at := strings.Index(body, want)
	if at < 0 {
		t.Fatalf("no timeline section and compare link:\n%s", body)
	}
	if table := strings.Index(body, `<table class="table data-table packages">`); table < 0 || table < at {
		t.Fatalf("the timeline section is not above the package table (%d, %d)", at, table)
	}
	if strings.Count(body, `id="timeline"`) != 1 {
		t.Fatal("more than one element with id timeline")
	}
	if !strings.Contains(body, `<script src="/static/timeline.js"></script>`) {
		t.Fatal("the run page does not load timeline.js")
	}
}

// TestRefreshFollowsConfigFile: with a config file, a changed serve.refresh_live reaches the next page load
// of the same server.
func TestRefreshFollowsConfigFile(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	st, err := store.OpenWith(home, store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg := filepath.Join(home, "config.toml")
	writeCfg := func(text string) {
		if err := os.WriteFile(cfg, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeCfg("[serve]\nrefresh_live = \"2s\"\nrefresh_idle = \"40s\"\n")
	s, err := New(Options{Store: st, Token: testToken, ConfigPath: cfg, RefreshLive: 2 * time.Second, RefreshIdle: 40 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	load := func() string {
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, httptest.NewRequest("GET", "http://127.0.0.1:7878/", nil))
		return rec.Body.String()
	}
	if body := load(); !strings.Contains(body, `data-poll-live="2000"`) || !strings.Contains(body, `data-poll-idle="40000"`) {
		t.Fatalf("before the change:\n%s", body)
	}
	writeCfg("[serve]\nrefresh_live = \"5s\"\nrefresh_idle = \"1m\"\n")
	body := load()
	if !strings.Contains(body, `data-poll-live="5000"`) || !strings.Contains(body, `data-poll-idle="60000"`) {
		t.Fatalf("the change did not reach the next page load:\n%s", body)
	}
	if _, poll := pollOf(t, body); poll != "60000" {
		t.Fatalf("an idle page polls every %s ms, want 60000", poll)
	}
	writeCfg("[serve]\nrefresh_live = 3\n") // does not read: the periods given at the start stay
	if body := load(); !strings.Contains(body, `data-poll-live="2000"`) || !strings.Contains(body, `data-poll-idle="40000"`) {
		t.Fatalf("a broken config file:\n%s", body)
	}
}

// TestRunPageScriptsExist: every script the run page loads is served.
func TestRunPageScriptsExist(t *testing.T) {
	t.Parallel()
	f := setup(t)
	if code, _, _ := f.get(t, "/static/timeline.js"); code != http.StatusOK {
		t.Fatalf("/static/timeline.js: %d", code)
	}
}
