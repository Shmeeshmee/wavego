package brief

import (
	"reflect"
	"testing"
)

const goSrc = `// Package demo is a demo.
package demo

import "fmt"

// Size is a size.
type Size int

const (
	A = 1
	B = 2
)

var debug = false

// String writes a size.
func (s *Size) String() string {
	return fmt.Sprint(int(*s))
}

func (s Size) Double() Size { return s * 2 }

func helper() {
}
`

func TestOutlineGo(t *testing.T) {
	got, ok := Outline("internal/demo/demo.go", []byte(goSrc))
	want := []string{
		"4-4 import",
		"6-7 type Size",
		"9-12 const (A, B)",
		"14-14 var debug",
		"16-19 func (*Size) String",
		"21-21 func (Size) Double",
		"23-24 func helper",
	}
	if !ok || !reflect.DeepEqual(got, want) {
		t.Errorf("Go outline:\n%q\nwant\n%q", got, want)
	}
}

func TestOutlineGoThatDoesNotParse(t *testing.T) {
	got, ok := Outline("x.go", []byte("package x\n\nfunc broken( {\n"))
	if ok || len(got) != 0 {
		t.Errorf("a Go file that does not parse and has no top-level function lines gave %q", got)
	}
}

func TestOutlineMarkdown(t *testing.T) {
	src := "# Title\n\nintro\n\n## One\n\ntext\n\n```\n# not a heading\n```\n\n### One.a\n\nmore\n\n## Two\n\nend\n"
	got, ok := Outline("docs/x.md", []byte(src))
	want := []string{"1-19 # Title", "5-15 ## One", "13-15 ### One.a", "17-19 ## Two"}
	if !ok || !reflect.DeepEqual(got, want) {
		t.Errorf("Markdown outline:\n%q\nwant\n%q", got, want)
	}
}

func TestOutlineHTML(t *testing.T) {
	src := "<html>\n<body>\n<div id=\"top\">\n<p>hi</p>\n</div>\n\n<section id='list'>\n<ul></ul>\n</section>\n" +
		"<script>\nfunction draw(x) {\n  return x\n}\n</script>\n</body>\n</html>\n"
	got, ok := Outline("web/page.html", []byte(src))
	want := []string{"3-5 #top", "7-10 #list", "11-16 function draw"}
	if !ok || !reflect.DeepEqual(got, want) {
		t.Errorf("HTML outline:\n%q\nwant\n%q", got, want)
	}
}

func TestOutlineNoParts(t *testing.T) {
	if got, ok := Outline("notes.txt", []byte("one\ntwo\nthree\n")); ok || got != nil {
		t.Errorf("a file with no parts gave %q, %v", got, ok)
	}
}
