package jira

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// node is one node of an Atlassian Document Format document, as Jira sends and takes it.
type node struct {
	Type    string         `json:"type"`
	Version int            `json:"version,omitempty"`
	Attrs   map[string]any `json:"attrs,omitempty"`
	Content []node         `json:"content,omitempty"`
	Text    string         `json:"text,omitempty"`
	Marks   []mark         `json:"marks,omitempty"`
}

type mark struct {
	Type  string         `json:"type"`
	Attrs map[string]any `json:"attrs,omitempty"`
}

// inlineTypes are the ADF nodes that sit inside a paragraph or heading.
var inlineTypes = map[string]bool{
	"text": true, "hardBreak": true, "mention": true, "emoji": true, "inlineCard": true, "date": true,
	"status": true, "mediaInline": true, "placeholder": true, "inlineExtension": true,
}

// ADFText turns an ADF document (a description or a comment) into plain text (SPEC J2): paragraphs and headings
// as their text, separated by a blank line; bullet lists as "- ", ordered lists as "1. ", nested lists indented;
// code blocks fenced with ```; inline code in backticks; links as "text (url)" (the bare URL when the text is
// the URL); mentions as "@name"; hard breaks as a new line. An unknown node gives the text it holds. A JSON
// string (an API v2 text) is returned as it is; anything unreadable gives "".
func ADFText(doc json.RawMessage) string {
	if len(doc) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(doc, &s) == nil {
		return s
	}
	var n node
	if json.Unmarshal(doc, &n) != nil {
		return ""
	}
	return strings.TrimSpace(block(n))
}

// block renders a node that stands on lines of its own.
func block(n node) string {
	switch n.Type {
	case "doc", "panel", "layoutSection", "layoutColumn", "expand", "nestedExpand", "bodiedExtension":
		return blocks(n.Content)
	case "paragraph", "heading":
		return inlines(n.Content)
	case "bulletList", "orderedList":
		return list(n)
	case "codeBlock":
		lang, _ := n.Attrs["language"].(string)
		return "```" + lang + "\n" + plain(n.Content) + "\n```"
	case "blockquote":
		return prefixLines(blocks(n.Content), "> ", "> ")
	case "rule":
		return "---"
	case "table":
		var rows []string
		for _, r := range n.Content {
			var cells []string
			for _, c := range r.Content {
				cells = append(cells, strings.ReplaceAll(blocks(c.Content), "\n", " "))
			}
			rows = append(rows, strings.Join(cells, " | "))
		}
		return strings.Join(rows, "\n")
	case "mediaSingle", "mediaGroup", "media":
		return ""
	case "blockCard", "embedCard":
		u, _ := n.Attrs["url"].(string)
		return u
	}
	if inlineTypes[n.Type] {
		return inline(n)
	}
	return unknown(n)
}

// unknown gives the text an unknown node holds: its own text, else its children's.
func unknown(n node) string {
	if n.Text != "" {
		return n.Text
	}
	if len(n.Content) == 0 {
		if t, ok := n.Attrs["text"].(string); ok {
			return t
		}
		return ""
	}
	for _, c := range n.Content {
		if !inlineTypes[c.Type] {
			return blocks(n.Content)
		}
	}
	return inlines(n.Content)
}

// blocks renders block nodes separated by a blank line, skipping empty ones.
func blocks(ns []node) string {
	var out []string
	for _, c := range ns {
		if s := strings.TrimRight(block(c), " \n"); strings.TrimSpace(s) != "" {
			out = append(out, s)
		}
	}
	return strings.Join(out, "\n\n")
}

// list renders a bullet or ordered list, one item per line, its nested blocks indented under it.
func list(n node) string {
	num := 1
	if o, ok := n.Attrs["order"].(float64); ok && o >= 0 {
		num = int(o)
	}
	var lines []string
	for _, item := range n.Content {
		marker := "- "
		if n.Type == "orderedList" {
			marker = fmt.Sprintf("%d. ", num)
			num++
		}
		var parts []string
		for _, c := range item.Content {
			if s := strings.TrimRight(block(c), " \n"); strings.TrimSpace(s) != "" {
				parts = append(parts, s)
			}
		}
		body := strings.Join(parts, "\n")
		if item.Type != "listItem" && item.Type != "taskItem" && len(item.Content) == 0 {
			body = block(item)
		}
		lines = append(lines, prefixLines(body, marker, strings.Repeat(" ", len(marker))))
	}
	return strings.Join(lines, "\n")
}

// prefixLines puts first before the first line and rest before every later non-empty line.
func prefixLines(s, first, rest string) string {
	ls := strings.Split(s, "\n")
	for i, l := range ls {
		switch {
		case i == 0:
			ls[i] = first + l
		case l != "":
			ls[i] = rest + l
		}
	}
	return strings.Join(ls, "\n")
}

func inlines(ns []node) string {
	var b strings.Builder
	for _, c := range ns {
		b.WriteString(inline(c))
	}
	return b.String()
}

// inline renders a node inside a paragraph.
func inline(n node) string {
	switch n.Type {
	case "text":
		t := n.Text
		href := ""
		for _, m := range n.Marks {
			switch m.Type {
			case "code":
				t = "`" + t + "`"
			case "link":
				href, _ = m.Attrs["href"].(string)
			}
		}
		if href != "" && href != n.Text {
			t += " (" + href + ")"
		}
		return t
	case "hardBreak":
		return "\n"
	case "mention":
		name, _ := n.Attrs["text"].(string)
		if name == "" {
			name, _ = n.Attrs["id"].(string)
		}
		return "@" + strings.TrimPrefix(name, "@")
	case "emoji":
		if t, _ := n.Attrs["text"].(string); t != "" {
			return t
		}
		s, _ := n.Attrs["shortName"].(string)
		return s
	case "inlineCard":
		u, _ := n.Attrs["url"].(string)
		return u
	case "status":
		t, _ := n.Attrs["text"].(string)
		return t
	}
	if !inlineTypes[n.Type] && n.Type != "" && len(n.Content) > 0 {
		return block(n)
	}
	return unknown(n)
}

// plain is the bare text of the nodes, marks ignored (a code block's content).
func plain(ns []node) string {
	var b strings.Builder
	for _, c := range ns {
		if c.Type == "hardBreak" {
			b.WriteByte('\n')
			continue
		}
		b.WriteString(c.Text)
		b.WriteString(plain(c.Content))
	}
	return b.String()
}

// TextADF turns text wavego writes into an ADF document (SPEC J2): blocks split on blank lines; in a block,
// consecutive lines starting with "- " become a bullet list and the other lines a paragraph with hard breaks;
// a ``` fence gives a code block; `code` gets the code mark and bare http(s) URLs the link mark.
func TextADF(text string) json.RawMessage {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	doc := node{Type: "doc", Version: 1, Content: []node{}}
	lines := strings.Split(text, "\n")
	var para []string
	var items []string
	flushPara := func() {
		if len(para) > 0 {
			doc.Content = append(doc.Content, paragraph(para))
			para = nil
		}
	}
	flushList := func() {
		if len(items) > 0 {
			l := node{Type: "bulletList"}
			for _, it := range items {
				l.Content = append(l.Content, node{Type: "listItem", Content: []node{paragraph([]string{it})}})
			}
			doc.Content = append(doc.Content, l)
			items = nil
		}
	}
	for i := 0; i < len(lines); i++ {
		l := strings.TrimRight(lines[i], " \t")
		switch {
		case strings.HasPrefix(strings.TrimSpace(l), "```"):
			flushPara()
			flushList()
			lang := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "```"))
			var code []string
			for i++; i < len(lines) && strings.TrimSpace(lines[i]) != "```"; i++ {
				code = append(code, lines[i])
			}
			cb := node{Type: "codeBlock"}
			if lang != "" {
				cb.Attrs = map[string]any{"language": lang}
			}
			if c := strings.Join(code, "\n"); c != "" {
				cb.Content = []node{{Type: "text", Text: c}}
			}
			doc.Content = append(doc.Content, cb)
		case strings.TrimSpace(l) == "":
			flushPara()
			flushList()
		case strings.HasPrefix(l, "- "):
			flushPara()
			items = append(items, strings.TrimSpace(l[2:]))
		default:
			flushList()
			para = append(para, l)
		}
	}
	flushPara()
	flushList()
	// The root always carries "content", even empty: Jira refuses a doc without it.
	b, _ := json.Marshal(struct {
		Type    string `json:"type"`
		Version int    `json:"version"`
		Content []node `json:"content"`
	}{doc.Type, doc.Version, doc.Content})
	return b
}

// paragraph is one paragraph of the lines, a hard break between them.
func paragraph(lines []string) node {
	p := node{Type: "paragraph"}
	for i, l := range lines {
		if i > 0 {
			p.Content = append(p.Content, node{Type: "hardBreak"})
		}
		p.Content = append(p.Content, inlineNodes(l)...)
	}
	return p
}

// codeSpan is a backquoted span on one line; urlRE a bare http(s) URL.
var (
	codeSpan = regexp.MustCompile("`[^`]+`")
	urlRE    = regexp.MustCompile(`https?://[^\s<>"]+`)
)

// inlineNodes splits a line into text nodes: code spans with the code mark, bare URLs with the link mark.
func inlineNodes(l string) []node {
	var out []node
	last := 0
	for _, m := range codeSpan.FindAllStringIndex(l, -1) {
		out = append(out, linkNodes(l[last:m[0]])...)
		out = append(out, node{Type: "text", Text: l[m[0]+1 : m[1]-1], Marks: []mark{{Type: "code"}}})
		last = m[1]
	}
	return append(out, linkNodes(l[last:])...)
}

func linkNodes(s string) []node {
	var out []node
	text := func(t string) {
		if t != "" {
			out = append(out, node{Type: "text", Text: t})
		}
	}
	last := 0
	for _, m := range urlRE.FindAllStringIndex(s, -1) {
		end := m[1]
		for end > m[0] && strings.ContainsRune(".,;:!?)]}'", rune(s[end-1])) {
			// A closing bracket that the URL itself opened stays part of it.
			if s[end-1] == ')' && strings.Count(s[m[0]:end], "(") >= strings.Count(s[m[0]:end], ")") {
				break
			}
			end--
		}
		if end <= m[0]+len("https://") {
			continue
		}
		text(s[last:m[0]])
		u := s[m[0]:end]
		out = append(out, node{Type: "text", Text: u, Marks: []mark{{Type: "link", Attrs: map[string]any{"href": u}}}})
		last = end
	}
	text(s[last:])
	return out
}
