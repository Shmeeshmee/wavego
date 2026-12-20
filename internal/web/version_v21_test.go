package web

import (
	"html"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/buildinfo"
)

var testBuild = buildinfo.Info{Version: "v2.1.0", Revision: "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678",
	Time: time.Date(2026, 12, 9, 9, 50, 0, 0, time.UTC), Dirty: true}

// versionServer serves the fixture's store with testBuild and the binary at bin.
func versionServer(t *testing.T, f *fixture, bin string) *fixture {
	t.Helper()
	s, err := New(Options{Store: f.st, Queue: f.q, Clock: f.clk, Build: testBuild, BinaryPath: bin,
		ConfigPath: filepath.Join(t.TempDir(), "config.toml")})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	g := *f
	g.srv = srv
	return &g
}

const newerNotice = "A newer wavego is installed; restart <code>wavego serve</code>."

// TestHeaderShowsBuildOnEveryPage: the header has the short form after the name with the full line as its
// title, on every page, the error page too.
func TestHeaderShowsBuildOnEveryPage(t *testing.T) {
	f := versionServer(t, setup(t), "")
	head := `<span class="version" id="version" title="` + esc(testBuild.Line()) + `">` +
		esc(testBuild.Short()) + `</span>`
	if testBuild.Short() != "v2.1.0 (a1b2c3d4e5f6+dirty)" {
		t.Fatalf("short form %q", testBuild.Short())
	}
	id := f.ids[0]
	for _, p := range []string{"/", "/overview", "/settings", "/compare", "/runs/" + id, "/runs/" + id + "/1.1", "/no-such-page"} {
		_, _, body := f.get(t, p)
		if !strings.Contains(body, head) {
			t.Errorf("%s: no version in the header:\n%s", p, cutAt(body, "<nav", 600))
		}
		if strings.Contains(body, "newer wavego") {
			t.Errorf("%s: newer-binary notice without a binary path", p)
		}
	}
}

// TestSettingsShowsBuildLine: the Settings page says which build serves it, in full.
func TestSettingsShowsBuildLine(t *testing.T) {
	f := versionServer(t, setup(t), "")
	f.page(t, "/settings", `<p id="settings-version">This page is served by <code>`+esc(testBuild.Line())+`</code>.</p>`)
}

// TestNewerBinaryNotice: the notice shows only while the binary file is newer than the server's start.
func TestNewerBinaryNotice(t *testing.T) {
	f := setup(t)
	bin := filepath.Join(t.TempDir(), "wavego")
	write(t, bin, "binary")
	start := f.clk.Now()
	if err := os.Chtimes(bin, start.Add(-time.Hour), start.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	g := versionServer(t, f, bin)
	for _, p := range []string{"/", "/overview", "/settings"} {
		if _, _, body := g.get(t, p); strings.Contains(body, "newer-binary") {
			t.Fatalf("%s: notice for an older binary", p)
		}
	}
	if err := os.Chtimes(bin, start.Add(time.Minute), start.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/", "/overview", "/settings", "/compare", "/runs/" + f.ids[0]} {
		g.page(t, p, `<p class="notice" id="newer-binary" role="status">`+newerNotice+`</p>`)
	}
	if err := os.Remove(bin); err != nil {
		t.Fatal(err)
	}
	if _, _, body := g.get(t, "/"); strings.Contains(body, "newer-binary") {
		t.Fatal("notice for a binary that is gone")
	}
}

// TestBuildDefaultsToRunningBinary: a server given no build shows the running binary's.
func TestBuildDefaultsToRunningBinary(t *testing.T) {
	f := setup(t)
	f.page(t, "/", `title="`+esc(buildinfo.Get().Line())+`"`)
}

// esc is what html/template writes for s in text and attributes.
func esc(s string) string { return strings.ReplaceAll(html.EscapeString(s), "+", "&#43;") }

func cutAt(s, from string, n int) string {
	if i := strings.Index(s, from); i >= 0 {
		s = s[i:]
	}
	if len(s) > n {
		s = s[:n]
	}
	return s
}
