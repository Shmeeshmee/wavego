package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/nodetest"
)

const settingsConfig = "# my config\n[memory]\nmax_sessions = 4 # four\n\n[purge]\nplan = \"keep\"\n"

// settingsServer is a server over a temporary config file holding settingsConfig.
func settingsServer(t *testing.T) (*Server, string) {
	t.Helper()
	s := newStubServer(t)
	if err := os.WriteFile(s.cfg, []byte(settingsConfig), 0o644); err != nil {
		t.Fatal(err)
	}
	return s, s.cfg
}

func postSettings(s *Server, body, host, origin, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/api/settings", strings.NewReader(body))
	req.Host = host
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if token != "" {
		req.Header.Set(TokenHeader, token)
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	return rec
}

func TestSettingsPostChangesTheConfig(t *testing.T) {
	t.Parallel()
	s, path := settingsServer(t)
	rec := postSettings(s, `{"memory.max_sessions": 2, "notify.desktop": false, "run.timeout": "2h"}`, "127.0.0.1:7878", "http://127.0.0.1:7878", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	var list []config.Setting
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, st := range list {
		got[st.Key] = st.Value
	}
	if got["memory.max_sessions"] != "2" || got["notify.desktop"] != "false" || got["run.timeout"] != "2h" || got["purge.plan"] != "keep" {
		t.Fatalf("new list %v", got)
	}
	b, _ := os.ReadFile(path)
	want := "# my config\n[memory]\nmax_sessions = 2 # four\n\n[purge]\nplan = \"keep\"\n\n[notify]\ndesktop = false\n\n[run]\ntimeout = \"2h\"\n"
	if string(b) != want {
		t.Fatalf("file %q\nwant %q", b, want)
	}
	// GET /api/settings gives the same list.
	r2 := httptest.NewRecorder()
	s.ServeHTTP(r2, httptest.NewRequest("GET", "http://127.0.0.1:7878/api/settings", nil))
	if r2.Code != http.StatusOK || r2.Body.String() != rec.Body.String() {
		t.Fatalf("GET: %d %s", r2.Code, r2.Body.String())
	}
}

func TestSettingsPostRefusals(t *testing.T) {
	t.Parallel()
	s, path := settingsServer(t)
	for name, c := range map[string]struct {
		body, host, origin, token string
		code                      int
		key, says                 string
	}{
		"no token":       {`{"memory.max_sessions":"2"}`, "127.0.0.1:7878", "", "", 403, "", "token"},
		"wrong token":    {`{"memory.max_sessions":"2"}`, "127.0.0.1:7878", "", strings.Repeat("1", 64), 403, "", "token"},
		"foreign origin": {`{"memory.max_sessions":"2"}`, "127.0.0.1:7878", "http://example.com", testToken, 403, "", "not from this page"},
		"foreign host":   {`{"memory.max_sessions":"2"}`, "example.com", "", testToken, 403, "", "not a loopback"},
		"read only":      {`{"purge.plan":"keep"}`, "127.0.0.1:7878", "", testToken, 400, "purge.plan", "cannot be changed on this page"},
		"list":           {`{"mcp.allow_repos":"/home/user/example-app"}`, "127.0.0.1:7878", "", testToken, 400, "mcp.allow_repos", "wavego allow"},
		"unknown key":    {`{"memory.nonsense":"1"}`, "127.0.0.1:7878", "", testToken, 400, "memory.nonsense", "not a setting"},
		"too many":       {`{"memory.max_sessions":65}`, "127.0.0.1:7878", "", testToken, 400, "memory.max_sessions", "from 1 to 64"},
		"too small":      {`{"memory.reserve":"100M"}`, "127.0.0.1:7878", "", testToken, 400, "memory.reserve", "at least 256M"},
		"more than ram":  {`{"memory.reserve":"128G"}`, "127.0.0.1:7878", "", testToken, 400, "memory.reserve", "memory of this machine"},
		"bad duration":   {`{"run.timeout":"soon"}`, "127.0.0.1:7878", "", testToken, 400, "run.timeout", "duration"},
		"one bad of two": {`{"run.max":3,"land.merge":"octopus"}`, "127.0.0.1:7878", "", testToken, 400, "land.merge", "squash"},
		"not an object":  {`[1,2]`, "127.0.0.1:7878", "", testToken, 400, "", "JSON object"},
		"a list value":   {`{"run.max":[3]}`, "127.0.0.1:7878", "", testToken, 400, "run.max", "string, a number"},
	} {
		rec := postSettings(s, c.body, c.host, c.origin, c.token)
		var body map[string]string
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if rec.Code != c.code || !strings.Contains(body["error"], c.says) || body["key"] != c.key {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
		if b, _ := os.ReadFile(path); string(b) != settingsConfig {
			t.Fatalf("%s changed the file:\n%s", name, b)
		}
	}
}

func TestSettingsPageShowsEverySetting(t *testing.T) {
	t.Parallel()
	s, _ := settingsServer(t)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest("GET", "http://127.0.0.1:7878/settings", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	page := rec.Body.String()
	for _, g := range config.Groups {
		if !strings.Contains(page, "<h2>"+g+"</h2>") {
			t.Errorf("no group %q", g)
		}
	}
	inputs := map[string]bool{}
	for _, m := range regexp.MustCompile(`<(?:input|select|textarea) id="set-[^"]+" name="([^"]+)"`).FindAllStringSubmatch(page, -1) {
		inputs[m[1]] = true
	}
	for _, st := range config.Settings(config.Default()) {
		if !strings.Contains(page, "<code>"+st.Key+"</code>") {
			t.Errorf("%s is not shown", st.Key)
		}
		if inputs[st.Key] != st.Editable {
			t.Errorf("%s: input %v, editable %v", st.Key, inputs[st.Key], st.Editable)
		}
		if !st.Editable && !strings.Contains(page, htmlEscape(st.How)) {
			t.Errorf("%s: how to change it is not shown: %q", st.Key, st.How)
		}
	}
	if strings.Contains(page, `<option value="keep"`) {
		t.Error("purge.plan is read only but has an input")
	}
	for _, want := range []string{
		`value="4" data-value="4"`, // the current value of max_sessions
		"1 to 64 sessions", "256 MiB to 64 GiB, the memory of this machine", "1s to 24h", "$0 to $10000 (0: no cap)", "0 or 1.1 to 5",
		s.cfg,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("page: %q", want)
		}
	}
}

// TestSettingsPageLoadsItsScript shows the page's script is in its "scripts" block, and on the page once the
// layout places that block.
func TestSettingsPageLoadsItsScript(t *testing.T) {
	t.Parallel()
	tmpl, _ := templateFS.ReadFile("templates/settings.html")
	if !strings.Contains(string(tmpl), `{{define "scripts"}}<script src="/static/settings.js"></script>{{end}}`) {
		t.Fatal("settings.html does not load settings.js in its scripts block")
	}
	layout, _ := templateFS.ReadFile("templates/layout.html")
	if !strings.Contains(string(layout), `"scripts"`) {
		t.Skip("the layout does not place a scripts block yet")
	}
	s, _ := settingsServer(t)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest("GET", "http://127.0.0.1:7878/settings", nil))
	if n := strings.Count(rec.Body.String(), `src="/static/settings.js"`); n != 1 {
		t.Fatalf("the page loads settings.js %d times", n)
	}
}

// htmlEscape escapes s the way html/template writes text.
func htmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&#34;", "'", "&#39;")
	return r.Replace(s)
}

func TestSettingsPageOnABrokenConfig(t *testing.T) {
	t.Parallel()
	s, path := settingsServer(t)
	_ = os.WriteFile(path, []byte("[memory\n"), 0o644)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest("GET", "http://127.0.0.1:7878/settings", nil))
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "does not load") {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	rec = postSettings(s, `{"run.max":3}`, "127.0.0.1:7878", "", testToken)
	if rec.Code == http.StatusOK {
		t.Fatalf("a broken file was written: %s", rec.Body.String())
	}
	if b, _ := os.ReadFile(path); string(b) != "[memory\n" {
		t.Fatalf("file %q", b)
	}
}

// TestSettingsScript runs the script's pure part under node.
func TestSettingsScript(t *testing.T) {
	t.Parallel()
	src, err := staticFS.ReadFile("static/settings.js")
	if err != nil {
		t.Fatal(err)
	}
	code := string(src)
	for _, want := range []string{"'/api/settings'", "'X-Wavego-Token'", "wavego-token", "data-value", ".key"} {
		if !strings.Contains(code, want) {
			t.Errorf("settings.js lacks %s", want)
		}
	}
	f := t.TempDir() + "/settings.js"
	if err := os.WriteFile(f, src, 0o644); err != nil {
		t.Fatal(err)
	}
	prog := `const m = require(process.argv[1]);
const fields = [
  {name: 'run.max', value: '3', getAttribute: () => '3'},
  {name: 'land.merge', value: 'merge', getAttribute: () => 'squash'},
];
const out = m.changed(fields);
if (JSON.stringify(out) !== '{"land.merge":"merge"}') { throw new Error(JSON.stringify(out)); }
if (m.reason(400, {error: 'No.'}) !== 'No.' || !m.reason(500, null).includes('500')) { throw new Error('reason'); }`
	out, err := nodetest.Run(t, "", "-e", prog, f)
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}
