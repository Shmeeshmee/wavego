package brief

import (
	"bytes"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseReads(t *testing.T) {
	line := "- **Reads:** `INTERFACES.md §2`; `SPEC.md` §1 (L1, L2), §2, §8; `internal/brief/brief.go`,\n" +
		"  `internal/brief/runner.md`, `internal/brief/brief_test.go` (the first two tests, as a pattern); " +
		"internal/x/big.go:40-120 (the loop), ./web/a.html:7, docs/DESIGN.md, `brief.Result` and `config.Run` " +
		"(see `notes/n.md`), https://example.com/page.html, /home/user/abs.go, ../up.go, v1.7, e.g. INTERFACES.md §3."
	got := ParseReads(line)
	want := []ReadRef{
		{Path: "internal/brief/brief.go"},
		{Path: "internal/brief/runner.md"},
		{Path: "internal/brief/brief_test.go", Note: "the first two tests, as a pattern"},
		{Path: "internal/x/big.go", From: 40, To: 120, Note: "the loop"},
		{Path: "web/a.html", From: 7, To: 7},
		{Path: "docs/DESIGN.md"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParseReads:\n%+v\nwant\n%+v", got, want)
	}
	if got := ParseReads("- **Reads:** INTERFACES.md §2, §4."); len(got) != 0 {
		t.Errorf("section references alone gave %+v", got)
	}
}

func TestReadsLine(t *testing.T) {
	sec := "### 1.1 T\n\n- **Reads:** `a.go`,\n  `b.go` (two).\n- **Do:** `c.go`\n"
	if got := readsLine(sec); got != "- **Reads:** `a.go`, `b.go` (two)." {
		t.Errorf("readsLine = %q", got)
	}
	if readsLine("### 1.1 T\n\nno reads\n") != "" {
		t.Error("a section without Reads gave a line")
	}
}

// inlineFixture is a plan whose 1.1 section reads the given Reads text, in a temporary repository.
func inlineFixture(t *testing.T, reads string, files map[string]string) (fixture, PackageInput) {
	t.Helper()
	root := t.TempDir()
	write(t, filepath.Join(root, "docs/p/IMPLEMENTATION_PLAN.md"), "# P\n\n## Batch 1\n\n### 1.1 One\n\n- **Reads:** "+
		reads+"\n- **Do:** FIRST-BODY\n")
	write(t, filepath.Join(root, "docs/p/INTERFACES.md"), ifaceMD)
	for p, s := range files {
		write(t, filepath.Join(root, p), s)
	}
	f := fixture{root: root, wt: filepath.Join(t.TempDir(), "wt")}
	in := f.input("1.1")
	in.InlineFile, in.InlineTotal = 12<<10, 60<<10
	return f, in
}

// bigGo is a Go file of more than n bytes with a type, a method and a function.
func bigGo(n int) string {
	var b strings.Builder
	b.WriteString("package big\n\ntype T struct{}\n\nfunc (t *T) M() {\n")
	for b.Len() < n {
		b.WriteString("\t_ = 1 // padding padding padding padding padding\n")
	}
	b.WriteString("}\n\nfunc F() {}\n")
	return b.String()
}

func TestInlineSmallFileWhole(t *testing.T) {
	src := "package a\n\n" + strings.Repeat("var _ = 0\n", 12)
	_, in := inlineFixture(t, "`INTERFACES.md §2`; `internal/a.go` (the start)", map[string]string{"internal/a.go": src})
	out := mustPackage(t, in)
	b := out.Brief
	if !strings.Contains(b, "## `internal/a.go` (the start)\n\n```go\npackage a\n") {
		t.Errorf("the small file is not under its path in a go fence:\n%s", b)
	}
	if !strings.Contains(b, "var _ = 0  // 10\n") || strings.Contains(b, "// 11") {
		t.Errorf("line 10 should carry its number in a comment, and only every tenth line:\n%s", b)
	}
	if !strings.Contains(b, "These are in this brief. Do not read them again: `internal/a.go`.\n") {
		t.Errorf("the do-not-read sentence does not list exactly the inlined file:\n%s", b)
	}
	if !reflect.DeepEqual(out.Inlined, []string{"internal/a.go"}) || out.Outlined != nil || out.Missing != nil {
		t.Errorf("lists: %v %v %v", out.Inlined, out.Outlined, out.Missing)
	}
	// After the section, before the interfaces.
	if i, j, k := strings.Index(b, "FIRST-BODY"), strings.Index(b, "# Files of the Reads line"), strings.Index(b, "TYPES-BODY"); !(i < j && j < k) {
		t.Errorf("order section %d, files %d, interfaces %d", i, j, k)
	}
	// Bytes is the brief without the files, BytesWithInlined with them.
	off := in
	off.InlineFile = 0
	plain := mustPackage(t, off)
	if out.Bytes != plain.Bytes || out.BytesWithInlined != len(b) || out.BytesWithInlined <= out.Bytes {
		t.Errorf("Bytes %d (want %d), BytesWithInlined %d (want %d)", out.Bytes, plain.Bytes, out.BytesWithInlined, len(b))
	}
	if strings.Replace(b, b[strings.Index(b, "\n\n# Files of the Reads line"):strings.Index(b, "\n\n# Interfaces")], "", 1) != plain.Brief {
		t.Error("taking the files out does not give the brief without inlining")
	}
}

func TestInlineOverLimitIsOutline(t *testing.T) {
	md := "# Guide\n\n" + strings.Repeat("words words words words\n", 600) + "\n## Part two\n\nend\n"
	html := "<html>\n<body id=\"page\">\n" + strings.Repeat("<p>text text text text</p>\n", 600) + "<div id=\"foot\">x</div>\n</body>\n</html>\n"
	plain := strings.Repeat("just a line of text\n", 800)
	_, in := inlineFixture(t, "`internal/big.go`, `docs/guide.md`, `web/page.html`, `notes.txt`", map[string]string{
		"internal/big.go": bigGo(13 << 10), "docs/guide.md": md, "web/page.html": html, "notes.txt": plain,
	})
	out := mustPackage(t, in)
	b := out.Brief
	nGo := len(splitLines([]byte(bigGo(13 << 10))))
	for _, want := range []string{
		"3-3 type T",
		fmt.Sprintf("5-%d func (*T) M", nGo-2),
		fmt.Sprintf("%d-%d func F", nGo, nGo),
		"1-606 # Guide", "604-606 ## Part two",
		"2-602 #page", "603-605 #foot",
		"## `notes.txt`\n\n800 lines (15.6 KB); no parts found to outline.",
		"`sed -n '40,80p' internal/big.go`",
	} {
		if !strings.Contains(b, want) {
			t.Errorf("brief misses %q:\n%s", want, b)
		}
	}
	if len(out.Outlined) != 4 || out.Inlined != nil || strings.Contains(b, "Do not read them again") {
		t.Errorf("all four should be outlines: inlined %v, outlined %v", out.Inlined, out.Outlined)
	}
}

func TestInlineTotalTurnsLaterFilesIntoOutlines(t *testing.T) {
	ten := "package a\n\n" + strings.Repeat("var _ = 0 // ten kilobytes of padding\n", 270)
	small := "package c\n"
	_, in := inlineFixture(t, "`a.go`, `b.go`, `c.go`", map[string]string{"a.go": ten, "b.go": ten, "c.go": small})
	in.InlineTotal = 15 << 10
	out := mustPackage(t, in)
	if !reflect.DeepEqual(out.Inlined, []string{"a.go"}) || !reflect.DeepEqual(out.Outlined, []string{"b.go", "c.go"}) {
		t.Errorf("inlined %v, outlined %v; want a.go, then b.go and c.go as outlines", out.Inlined, out.Outlined)
	}
	if !strings.Contains(out.Brief, "Do not read them again: `a.go`.\n") {
		t.Errorf("the do-not-read sentence should name a.go only:\n%s", out.Brief)
	}
}

func TestInlineLineRange(t *testing.T) {
	var src strings.Builder
	for i := 1; i <= 200; i++ {
		fmt.Fprintf(&src, "line-%03d\n", i)
	}
	_, in := inlineFixture(t, "`big.sh:40-45`", map[string]string{"big.sh": src.String()})
	out := mustPackage(t, in)
	b := out.Brief
	if !strings.Contains(b, "## `big.sh:40-45`\n\nLines 40 to 45 of the file.\n\n```sh\nline-040  # 40\nline-041\n") ||
		!strings.Contains(b, "line-045\n```\n") || strings.Contains(b, "line-039") || strings.Contains(b, "line-046") {
		t.Errorf("the range is not inlined alone:\n%s", b)
	}
	if !reflect.DeepEqual(out.Inlined, []string{"big.sh:40-45"}) {
		t.Errorf("inlined %v", out.Inlined)
	}
}

func TestInlineMissingBinaryHuge(t *testing.T) {
	bin := string(append([]byte("\x00\x01\x02"), bytes.Repeat([]byte{0xff}, 2045)...))
	huge := strings.Repeat("x", 1<<20+1)
	_, in := inlineFixture(t, "`gone.go`, `img.png`, `huge.txt`", map[string]string{"img.png": bin, "huge.txt": huge})
	out, err := Package(in)
	if err != nil {
		t.Fatalf("a missing file should not be an error: %v", err)
	}
	b := out.Brief
	for _, want := range []string{"may create them: `gone.go`.", "`img.png` (a binary file, 2.0 KB)", "`huge.txt` (1.0 MB, over 1 MB)"} {
		if !strings.Contains(b, want) {
			t.Errorf("brief misses %q:\n%s", want, b)
		}
	}
	if !reflect.DeepEqual(out.Missing, []string{"gone.go"}) || out.Inlined != nil || out.Outlined != nil {
		t.Errorf("lists: %v %v %v", out.Inlined, out.Outlined, out.Missing)
	}
}

func TestInlineReadsFromWorktreeFirst(t *testing.T) {
	f, in := inlineFixture(t, "`a.md`", map[string]string{"a.md": "ROOT-COPY\n"})
	write(t, filepath.Join(f.wt, "a.md"), "WORKTREE-COPY\n")
	b := mustPackage(t, in).Brief
	if !strings.Contains(b, "WORKTREE-COPY") || strings.Contains(b, "ROOT-COPY") {
		t.Errorf("the worktree's copy should win:\n%s", b)
	}
}

func TestInlineFenceLongerThanContent(t *testing.T) {
	_, in := inlineFixture(t, "`doc.md`", map[string]string{"doc.md": "# D\n\n````go\nx\n````\n"})
	b := mustPackage(t, in).Brief
	if !strings.Contains(b, "`````markdown\n# D\n") {
		t.Errorf("the fence should be longer than the file's own:\n%s", b)
	}
}

func TestBatchingRuleOnce(t *testing.T) {
	_, in := inlineFixture(t, "`a.go`", nil)
	b := mustPackage(t, in).Brief
	if strings.Count(b, "make independent reads and commands in the same turn") != 1 {
		t.Errorf("the batching rule should be in the brief once:\n%s", b)
	}
	if strings.Contains(b, "command -v go") {
		t.Error("the runner text still tells the session how to find go")
	}
}
