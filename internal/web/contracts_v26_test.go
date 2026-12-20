package web

import (
	"crypto/sha256"
	"encoding/base64"
	"html/template"
	"net/http"
	"regexp"
	"strings"
	"testing"
)

// The contracts of v2.6: the js class on <html>, the .js .nojs rule, the nojs controls of the Overview's bar
// and the neutral pill.

// TestJSClassScriptBeforeStylesheet: layout.html marks <html> with js from one inline script inside <head>,
// before the stylesheet, and its text is the one the Content-Security-Policy allows by hash.
func TestJSClassScriptBeforeStylesheet(t *testing.T) {
	tpl, err := template.New("layout.html").Funcs(funcs).Funcs(paletteFuncs).ParseFS(templateFS, "templates/layout.html")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tpl.Parse(`{{define "content"}}<p>hi</p>{{end}}`); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	if err := tpl.ExecuteTemplate(&b, "layout.html", pageData{Title: "Demo", Nav: "queue"}); err != nil {
		t.Fatal(err)
	}
	page := b.String()
	head := page[:strings.Index(page, "</head>")]
	script := "<script>" + jsClassScript + "</script>"
	at, css := strings.Index(head, script), strings.Index(head, `<link rel="stylesheet" href="/static/style.css">`)
	if at < 0 || css < 0 || at > css {
		t.Fatalf("the js class script is not in <head> before the stylesheet:\n%s", head)
	}
	if n := len(regexp.MustCompile(`<script>`).FindAllString(page, -1)); n != 1 {
		t.Errorf("%d inline scripts, want only the js class one", n)
	}
	h := sha256.Sum256([]byte(jsClassScript))
	if want := "'sha256-" + base64.StdEncoding.EncodeToString(h[:]) + "'"; !strings.Contains(scriptPolicy, want) {
		t.Errorf("script-src %q lacks the script's hash %s", scriptPolicy, want)
	}
}

// TestCSPAllowsOnlyTheJSClassScript: every page's policy has the script-src with the hash and keeps the rest.
func TestCSPAllowsOnlyTheJSClassScript(t *testing.T) {
	f := setup(t)
	resp, err := http.Get(f.srv.URL + "/overview")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	csp := resp.Header.Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'self'", scriptPolicy, "style-src 'self' 'unsafe-inline'", "img-src 'self' data:"} {
		if !strings.Contains(csp, want) {
			t.Errorf("Content-Security-Policy %q lacks %q", csp, want)
		}
	}
	if strings.Contains(scriptPolicy, "unsafe") {
		t.Errorf("script-src allows any inline script: %q", scriptPolicy)
	}
}

// TestNoJSRuleAndNeutralPill: style.css hides .nojs under .js and has the grey new pill, documented at the top.
func TestNoJSRuleAndNeutralPill(t *testing.T) {
	src := readStatic(t, "style.css")
	if !regexp.MustCompile(`(?m)^\.js \.nojs \{ display: none; \}`).MatchString(src) {
		t.Error("style.css lacks .js .nojs { display: none; }")
	}
	m := regexp.MustCompile(`(?m)^\.card-pill\.new \{([^}]*)\}`).FindStringSubmatch(src)
	if m == nil {
		t.Fatal("style.css lacks .card-pill.new")
	}
	if !strings.Contains(m[1], "color: var(--muted)") || !strings.Contains(m[1], "background: var(--muted-bg)") {
		t.Errorf(".card-pill.new is not grey: %s", m[1])
	}
	if strings.Contains(m[1], "content") {
		t.Errorf(".card-pill.new draws something: %s", m[1])
	}
	top := src[:strings.Index(src, ":root {")]
	for _, doc := range []string{".new", ".nojs"} {
		if !strings.Contains(top, doc) {
			t.Errorf("%s is not documented at the top", doc)
		}
	}
}

// TestOverviewBarNoJSControls: the plain controls of the Overview's bar, for the script off, carry nojs.
func TestOverviewBarNoJSControls(t *testing.T) {
	f := setup(t)
	_, _, body := f.get(t, "/overview")
	if !strings.Contains(body, `<div class="ov-plain ov-nojs nojs">`) {
		t.Errorf("the plain controls of the bar lack nojs:\n%s", cutAt(body, `class="ov-plain`, 200))
	}
	if !strings.Contains(body, "<script>"+jsClassScript+"</script>") {
		t.Error("the Overview lacks the js class script")
	}
}
