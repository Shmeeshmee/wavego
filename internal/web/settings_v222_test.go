package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/nodetest"
)

// pr.auto_viewed is a text area, one glob per line; pr.max_lines a number (v2.22).
func TestSettingsPageTextArea(t *testing.T) {
	t.Parallel()
	s, _ := settingsServer(t)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest("GET", "http://127.0.0.1:7878/settings", nil))
	page := rec.Body.String()
	def := strings.Join(config.DefaultAutoViewed, "\n")
	for _, want := range []string{
		`<textarea id="set-pr.auto_viewed" name="pr.auto_viewed" rows="6" spellcheck="false" data-value="` + htmlEscape(def) + `">` + htmlEscape(def) + `</textarea>`,
		"one per line; empty: none",
		htmlEscape(strings.Join(config.DefaultAutoViewed, ", ")), // the default, shown on one line
		`<input id="set-pr.max_lines" name="pr.max_lines" type="number"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
}

func TestSettingsPostLines(t *testing.T) {
	t.Parallel()
	s, path := settingsServer(t)
	rec := postSettings(s, `{"pr.auto_viewed": "*_test.go\ndocs/**\n", "pr.max_lines": 500}`, "127.0.0.1:7878", "http://127.0.0.1:7878", testToken)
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
	if got["pr.auto_viewed"] != "*_test.go\ndocs/**" || got["pr.max_lines"] != "500" {
		t.Fatalf("new list %q %q", got["pr.auto_viewed"], got["pr.max_lines"])
	}
	if b, _ := os.ReadFile(path); !strings.Contains(string(b), "[pr]\n") || !strings.Contains(string(b), `auto_viewed = ["*_test.go", "docs/**"]`) {
		t.Fatalf("file %q", b)
	}
	rec = postSettings(s, `{"pr.auto_viewed": "ok/*.go\n/abs"}`, "127.0.0.1:7878", "http://127.0.0.1:7878", testToken)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "starts with /") {
		t.Fatalf("refusal: %d %s", rec.Code, rec.Body.String())
	}
	st := config.Setting{Kind: "lines"}
	if shown(st, "") != "none" || shown(st, "a\nb") != "a, b" {
		t.Fatalf("shown %q %q", shown(st, ""), shown(st, "a\nb"))
	}
}

// The script sends a changed text area like any other field.
func TestSettingsScriptTextArea(t *testing.T) {
	t.Parallel()
	src, err := staticFS.ReadFile("static/settings.js")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "textarea[name]") {
		t.Fatal("settings.js does not send text areas")
	}
	f := t.TempDir() + "/settings.js"
	if err := os.WriteFile(f, src, 0o644); err != nil {
		t.Fatal(err)
	}
	prog := `const m = require(process.argv[1]);
const out = m.changed([{name: 'pr.auto_viewed', value: 'a\nb', getAttribute: () => 'a'}]);
if (JSON.stringify(out) !== '{"pr.auto_viewed":"a\\nb"}') { throw new Error(JSON.stringify(out)); }`
	if out, err := nodetest.Run(t, "", "-e", prog, f); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}
