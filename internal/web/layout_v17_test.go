package web

import (
	"html/template"
	"strings"
	"testing"
)

// TestLayoutHeadBlock: a page that defines "head" gets it inside <head>, after the main stylesheet; a page
// that does not renders exactly as before, with nothing between the stylesheet and </head>.
func TestLayoutHeadBlock(t *testing.T) {
	render := func(page string) string {
		t.Helper()
		tpl, err := template.New("layout.html").Funcs(funcs).Funcs(paletteFuncs).ParseFS(templateFS, "templates/layout.html")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tpl.Parse(page); err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		if err := tpl.ExecuteTemplate(&b, "layout.html", pageData{Title: "Demo", Nav: "queue"}); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	const main = `<link rel="stylesheet" href="/static/style.css">`
	with := render(`{{define "head"}}<link rel="stylesheet" href="/static/demo.css">{{end}}{{define "content"}}<p>hi</p>{{end}}`)
	head := with[:strings.Index(with, "</head>")]
	if !strings.Contains(head, main+"\n"+`<link rel="stylesheet" href="/static/demo.css">`) {
		t.Fatalf("the page's head is not after the main stylesheet inside <head>:\n%s", head)
	}
	without := render(`{{define "content"}}<p>hi</p>{{end}}`)
	if !strings.Contains(without, main+"\n\n</head>") || strings.Contains(without, "demo.css") {
		t.Fatalf("a page without head changed:\n%s", without)
	}
	if strings.Replace(with, `<link rel="stylesheet" href="/static/demo.css">`, "", 1) != without {
		t.Fatal("the head block changed more than its own line")
	}
}
