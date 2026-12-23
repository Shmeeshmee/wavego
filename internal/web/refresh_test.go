package web

import (
	"encoding/xml"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/nodetest"
)

// mainParts are the direct children of a page's main element: "tag#id", or "tag" for one without an id.
func mainParts(t *testing.T, page string) []string {
	t.Helper()
	i, j := strings.Index(page, "<main"), strings.LastIndex(page, "</main>")
	if i < 0 || j < i {
		t.Fatal("the page has no main element")
	}
	d := xml.NewDecoder(strings.NewReader(page[i : j+len("</main>")]))
	d.Strict, d.AutoClose, d.Entity = false, xml.HTMLAutoClose, xml.HTMLEntity
	var out []string
	for depth := 0; ; {
		tok, err := d.Token()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatalf("read the page: %v", err)
		}
		switch e := tok.(type) {
		case xml.StartElement:
			if depth == 1 {
				part := e.Name.Local
				for _, a := range e.Attr {
					if a.Name.Local == "id" && a.Value != "" {
						part += "#" + a.Value
					}
				}
				out = append(out, part)
			}
			depth++
		case xml.EndElement:
			depth--
		}
	}
}

// TestEveryPartHasID: app.js replaces only the parts of main that changed, and can tell them apart only when each
// has an id; one without makes every refresh replace the whole page, which empties what the scripts filled
// (questions, timeline, containers) and moves what is being read.
func TestEveryPartHasID(t *testing.T) {
	t.Parallel()
	f := setup(t)
	land := f.landRun(t, 7)
	for _, path := range []string{"/", "/overview", "/questions", "/flows", "/tickets", "/tests", "/settings", "/compare",
		"/runs/" + f.ids[0], "/runs/" + f.ids[3], "/runs/" + land.ID(), "/runs/" + f.ids[0] + "/1.1"} {
		parts := mainParts(t, f.page(t, path))
		if len(parts) == 0 {
			t.Errorf("%s: main has no parts", path)
		}
		for _, p := range parts {
			if !strings.Contains(p, "#") {
				t.Errorf("%s: a <%s> directly in main has no id, so every refresh replaces the whole page", path, p)
			}
		}
	}
}

// TestQuestionsPartStays: a refresh whose questions are the same leaves the filled part alone; new ones replace it.
func TestQuestionsPartStays(t *testing.T) {
	path, err := filepath.Abs(filepath.Join("static", "questions.js"))
	if err != nil {
		t.Fatal(err)
	}
	if out, err := nodetest.Run(t, "", "-e", questionsStayTest, path); err != nil || !strings.Contains(out, "ok") {
		t.Fatalf("node: %v\n%s", err, out)
	}
}

const questionsStayTest = `
const assert = require('assert');
let replaced = 0, html = 'one', refresh = null;
const part = {
  hidden: true, firstElementChild: null,
  getAttribute: k => ({'data-questions': 'run', 'data-run': 'r1'})[k] || null,
  querySelector: () => null, querySelectorAll: () => [],
  replaceChildren: function () { replaced++; part.firstElementChild = arguments.length ? {} : null; }
};
global.document = {
  addEventListener: () => {}, querySelector: () => null, getElementById: () => null, importNode: n => n,
  createElement: () => ({}), body: {getAttribute: () => null},
  querySelectorAll: sel => (sel === '[data-questions]' ? [part] : [])
};
global.DOMParser = function () {
  this.parseFromString = h => ({querySelector: () => (h === 'none' ? null : {}), querySelectorAll: () => (h === 'none' ? [] : [{querySelector: () => ({})}])});
};
global.window = {wavego: {token: 'tok', onRefresh: fn => { refresh = fn; }}};
global.setTimeout = () => {};
global.fetch = url => Promise.resolve({ok: true, text: () => Promise.resolve(html), json: () => Promise.resolve({blocking: 0})});
const settle = () => new Promise(r => setImmediate(() => setImmediate(r)));
(async () => {
  require(process.argv[1]);
  await settle();
  assert.strictEqual(replaced, 1);
  assert.strictEqual(part.hidden, false);
  refresh(); await settle();
  assert.strictEqual(replaced, 1, 'the same questions were drawn again');
  part.firstElementChild = null; // the page's refresh emptied the part
  refresh(); await settle();
  assert.strictEqual(replaced, 2);
  html = 'two'; refresh(); await settle();
  assert.strictEqual(replaced, 3);
  html = 'none'; refresh(); await settle(); refresh(); await settle();
  assert.strictEqual(replaced, 4);
  assert.strictEqual(part.hidden, true);
  console.log('ok');
})().catch(e => { console.error(e); process.exit(1); });
`
