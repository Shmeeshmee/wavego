package jira

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestADFText: real-shaped ADF documents, as Jira's API v3 sends descriptions and comments, read as plain text.
func TestADFText(t *testing.T) {
	cases := []struct{ name, doc, want string }{
		{"paragraphs", `{"type":"doc","version":1,"content":[
			{"type":"paragraph","content":[{"type":"text","text":"First paragraph."}]},
			{"type":"paragraph","content":[{"type":"text","text":"Second "},{"type":"text","text":"bold","marks":[{"type":"strong"}]},{"type":"text","text":" one."}]}]}`,
			"First paragraph.\n\nSecond bold one."},
		{"heading", `{"type":"doc","version":1,"content":[
			{"type":"heading","attrs":{"level":2},"content":[{"type":"text","text":"Steps"}]},
			{"type":"paragraph","content":[{"type":"text","text":"Do this."}]}]}`,
			"Steps\n\nDo this."},
		{"bullet list", `{"type":"doc","version":1,"content":[
			{"type":"paragraph","content":[{"type":"text","text":"Packages:"}]},
			{"type":"bulletList","content":[
				{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"one"}]}]},
				{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"two"}]},
					{"type":"bulletList","content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"nested"}]}]}]}]}]}]}`,
			"Packages:\n\n- one\n- two\n  - nested"},
		{"ordered list", `{"type":"doc","version":1,"content":[{"type":"orderedList","attrs":{"order":3},"content":[
			{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"third"}]}]},
			{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"fourth"}]}]}]}]}`,
			"3. third\n4. fourth"},
		{"code block", `{"type":"doc","version":1,"content":[
			{"type":"paragraph","content":[{"type":"text","text":"Run:"}]},
			{"type":"codeBlock","attrs":{"language":"bash"},"content":[{"type":"text","text":"make build\nmake check"}]}]}`,
			"Run:\n\n```bash\nmake build\nmake check\n```"},
		{"inline code and link", `{"type":"doc","version":1,"content":[{"type":"paragraph","content":[
			{"type":"text","text":"Call "},{"type":"text","text":"ADFText","marks":[{"type":"code"}]},
			{"type":"text","text":", see "},{"type":"text","text":"the docs","marks":[{"type":"link","attrs":{"href":"https://example.com/docs"}}]},
			{"type":"text","text":" or "},{"type":"text","text":"https://example.com/a","marks":[{"type":"link","attrs":{"href":"https://example.com/a"}}]},
			{"type":"text","text":"."}]}]}`,
			"Call `ADFText`, see the docs (https://example.com/docs) or https://example.com/a."},
		{"mention and hard break", `{"type":"doc","version":1,"content":[{"type":"paragraph","content":[
			{"type":"mention","attrs":{"id":"5b10ac8d82e05b22cc7d4ef5","text":"@Jane Doe","accessLevel":""}},
			{"type":"text","text":" please look"},{"type":"hardBreak"},{"type":"text","text":"second line "},
			{"type":"mention","attrs":{"id":"abc","text":"Bob"}},{"type":"text","text":" "},
			{"type":"emoji","attrs":{"shortName":":smile:","text":"😄"}}]}]}`,
			"@Jane Doe please look\nsecond line @Bob 😄"},
		{"unknown node", `{"type":"doc","version":1,"content":[
			{"type":"futureBlock","attrs":{"x":1},"content":[{"type":"paragraph","content":[{"type":"text","text":"inside"}]},
				{"type":"paragraph","content":[{"type":"futureInline","content":[{"type":"text","text":"deep"}]}]}]},
			{"type":"paragraph","content":[{"type":"inlineCard","attrs":{"url":"https://example.atlassian.net/browse/APP-1"}}]},
			{"type":"mediaSingle","content":[{"type":"media","attrs":{"id":"x","type":"file"}}]}]}`,
			"inside\n\ndeep\n\nhttps://example.atlassian.net/browse/APP-1"},
		{"blockquote, rule, table", `{"type":"doc","version":1,"content":[
			{"type":"blockquote","content":[{"type":"paragraph","content":[{"type":"text","text":"quoted"}]}]},
			{"type":"rule"},
			{"type":"table","content":[{"type":"tableRow","content":[
				{"type":"tableHeader","content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]},
				{"type":"tableCell","content":[{"type":"paragraph","content":[{"type":"text","text":"b"}]}]}]}]}]}`,
			"> quoted\n\n---\n\na | b"},
		{"v2 string", `"plain text from v2"`, "plain text from v2"},
		{"null", `null`, ""},
		{"empty", ``, ""},
		{"broken", `{"type":`, ""},
	}
	for _, c := range cases {
		if got := ADFText(json.RawMessage(c.doc)); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

func decode(t *testing.T, raw json.RawMessage) node {
	t.Helper()
	var n node
	if err := json.Unmarshal(raw, &n); err != nil {
		t.Fatalf("%v: %s", err, raw)
	}
	return n
}

// TestTextADF: the shape of the document: blocks, lists, hard breaks, code marks, links and fences.
func TestTextADF(t *testing.T) {
	text := "wavego: done.\n\nPackages:\n- 1.1 `adf.go`\n- see https://example.com/x.\nlast line\n\n```go\nx := 1\n\ny := 2\n```"
	d := decode(t, TextADF(text))
	if d.Type != "doc" || d.Version != 1 {
		t.Fatalf("root %+v", d)
	}
	var types []string
	for _, c := range d.Content {
		types = append(types, c.Type)
	}
	if got := strings.Join(types, " "); got != "paragraph paragraph bulletList paragraph codeBlock" {
		t.Fatalf("blocks: %s", got)
	}
	list := d.Content[2]
	if len(list.Content) != 2 {
		t.Fatalf("items %d", len(list.Content))
	}
	code := list.Content[0].Content[0].Content[1]
	if code.Text != "adf.go" || len(code.Marks) != 1 || code.Marks[0].Type != "code" {
		t.Errorf("code mark %+v", code)
	}
	item2 := list.Content[1].Content[0].Content
	if len(item2) != 3 || item2[1].Text != "https://example.com/x" || item2[1].Marks[0].Attrs["href"] != "https://example.com/x" || item2[2].Text != "." {
		t.Errorf("link %+v", item2)
	}
	cb := d.Content[4]
	if cb.Attrs["language"] != "go" || cb.Content[0].Text != "x := 1\n\ny := 2" {
		t.Errorf("code block %+v", cb)
	}
	p := decode(t, TextADF("one\ntwo")).Content[0]
	if len(p.Content) != 3 || p.Content[1].Type != "hardBreak" {
		t.Errorf("hard break %+v", p)
	}
	if e := decode(t, TextADF("  \n")); e.Type != "doc" || len(e.Content) != 0 {
		t.Errorf("empty %+v", e)
	}
	if !strings.Contains(string(TextADF("")), `"content":[]`) {
		t.Errorf("empty doc must carry content: %s", TextADF(""))
	}
	// A URL in parentheses keeps its own brackets but not the closing one around it.
	for in, want := range map[string]string{
		"(see https://example.com/a)":             "https://example.com/a",
		"https://en.wikipedia.org/wiki/Go_(lang)": "https://en.wikipedia.org/wiki/Go_(lang)",
	} {
		var href string
		for _, n := range decode(t, TextADF(in)).Content[0].Content {
			for _, m := range n.Marks {
				href, _ = m.Attrs["href"].(string)
			}
		}
		if href != want {
			t.Errorf("%q: href %q, want %q", in, href, want)
		}
	}
}
