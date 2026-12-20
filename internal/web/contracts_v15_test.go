package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/store"
)

const testToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func newStubServer(t *testing.T) *Server {
	t.Helper()
	home := t.TempDir()
	st, err := store.OpenWith(home, store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s, err := New(Options{Store: st, Token: testToken, ConfigPath: t.TempDir() + "/config.toml", TotalMem: 64 << 30})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// TestSettingsWriteNeedsToken shows POST /api/settings is refused with 403 before it reaches its handler when
// the token is missing or wrong, the origin is foreign or the host is not loopback.
func TestSettingsWriteNeedsToken(t *testing.T) {
	t.Parallel()
	s := newStubServer(t)
	for name, c := range map[string]struct {
		host, origin, token, why string
	}{
		"no token":       {"127.0.0.1:7878", "", "", "token"},
		"wrong token":    {"127.0.0.1:7878", "", strings.Repeat("0", 64), "token"},
		"foreign origin": {"127.0.0.1:7878", "http://example.com", testToken, "not from this page"},
		"foreign host":   {"example.com", "", testToken, "not a loopback"},
	} {
		req := httptest.NewRequest("POST", "/api/settings", strings.NewReader(`{"memory.max_sessions":"2"}`))
		req.Host = c.host
		if c.origin != "" {
			req.Header.Set("Origin", c.origin)
		}
		if c.token != "" {
			req.Header.Set(TokenHeader, c.token)
		}
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		var body map[string]string
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if rec.Code != http.StatusForbidden || !strings.Contains(body["error"], c.why) || strings.Contains(body["error"], "not built") {
			t.Errorf("%s: %d %q", name, rec.Code, rec.Body.String())
		}
	}
	// The page's own origin, on localhost or ::1, with the token, passes the guard.
	for _, host := range []string{"localhost:7878", "[::1]:7878"} {
		req := httptest.NewRequest("POST", "/api/settings", strings.NewReader(`{}`))
		req.Host = host
		req.Header.Set("Origin", "http://"+host)
		req.Header.Set(TokenHeader, testToken)
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("%s: %d %s", host, rec.Code, rec.Body.String())
		}
	}
}

// TestServerWithoutTokenRefusesWrites shows a server given no token refuses every write.
func TestServerWithoutTokenRefusesWrites(t *testing.T) {
	t.Parallel()
	s := newStubServer(t)
	s.token = ""
	req := httptest.NewRequest("POST", "http://127.0.0.1:7878/api/settings", strings.NewReader(`{}`))
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
}

// TestPaletteStub shows the palette functions exist and are stable for a name.
func TestPaletteStub(t *testing.T) {
	t.Parallel()
	if ProjectColor("example-app") != ProjectColor("example-app") || len(Palette()) == 0 {
		t.Fatal("palette")
	}
}

// TestPagePollsOnConfigPeriods shows the poll periods given in Options reach the page and the token reaches
// the page data, and that zero periods keep the old constants.
func TestPagePollsOnConfigPeriods(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	st, err := store.OpenWith(home, store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s, err := New(Options{Store: st, Token: testToken, RefreshLive: 2 * time.Second, RefreshIdle: 40 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if s.live != 2000 || s.idle != 40000 {
		t.Fatalf("live %d idle %d, want 2000 40000", s.live, s.idle)
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest("GET", "http://127.0.0.1:7878/", nil))
	if _, poll := pollOf(t, rec.Body.String()); poll != "40000" {
		t.Fatalf("an idle page polls every %s ms, want 40000", poll)
	}
	pd := pageData{Token: s.token, PollLive: s.live, PollIdle: s.idle, Live: true}
	if pd.Poll() != 2000 || pd.Token != testToken {
		t.Fatalf("live poll %d token %q", pd.Poll(), pd.Token)
	}
	if (pageData{}).Poll() != SlowPollMS || (pageData{Live: true}).Poll() != FastPollMS {
		t.Fatal("zero periods must keep FastPollMS and SlowPollMS")
	}
}
