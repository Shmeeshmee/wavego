package budget

import (
	"encoding/json"
	"slices"
	"testing"
)

func tool(name string, in map[string]string) ToolInput {
	b, _ := json.Marshal(in)
	return ToolInput{Name: name, Input: b}
}

// TestUsed: a Read of an absolute path, an Edit of a relative one, a Grep path, a Bash command and the report
// count as used; an unrelated path, a folder and a file named only by a longer name do not.
func TestUsed(t *testing.T) {
	inlined := []string{
		"internal/a/read.go",          // Read, absolute in the worktree
		"internal/a/edit.go",          // Edit, relative
		"internal/a/grep.go",          // Grep path
		"internal/a/bash.go",          // Bash command
		"docs/report.md",              // named by the report
		"internal/a/other.go",         // an unrelated path only
		"internal/a/range.go:120-200", // a Read in another checkout, by its path ending
		"internal/a/glued.go",         // only inside longer names
		"internal/a/dir.go",           // only its folder
		"internal/a/edit.go:1-10",     // named twice
	}
	tools := []ToolInput{
		tool("Read", map[string]string{"file_path": "/work/tree/internal/a/read.go"}),
		tool("Edit", map[string]string{"file_path": "./internal/a/edit.go", "old_string": "internal/a/other.go"}),
		tool("Grep", map[string]string{"pattern": "func ", "path": "internal/a/grep.go"}),
		tool("Bash", map[string]string{"command": "gofmt -l internal/a/bash.go && go vet ./internal/a/..."}),
		tool("Read", map[string]string{"file_path": "/elsewhere/copy/internal/a/range.go"}),
		tool("Bash", map[string]string{"command": "cat internal/a/glued.go.bak xinternal/a/glued.go internal/a/glued.go-old"}),
		tool("Glob", map[string]string{"pattern": "internal/a/*.go", "path": "internal/a"}),
		tool("Write", map[string]string{"file_path": "/work/tree/internal/b/other.go"}),
		tool("TodoWrite", map[string]string{"file_path": "internal/a/dir.go"}),
		{Name: "Read", Input: json.RawMessage(`not json`)},
	}
	report := "PACKAGE: 1.4\nBUILT: wrote docs/report.md.\n"
	u := Used(inlined, "/work/tree", "/main", tools, report)
	wantUsed := []string{"internal/a/read.go", "internal/a/edit.go", "internal/a/grep.go", "internal/a/bash.go",
		"docs/report.md", "internal/a/range.go"}
	wantUnused := []string{"internal/a/other.go", "internal/a/glued.go", "internal/a/dir.go"}
	if !slices.Equal(u.Used, wantUsed) {
		t.Errorf("used = %q, want %q", u.Used, wantUsed)
	}
	if !slices.Equal(u.Unused, wantUnused) {
		t.Errorf("unused = %q, want %q", u.Unused, wantUnused)
	}
}

// TestUsedPaths: each way a path field or a text names a file, and the ways it does not.
func TestUsedPaths(t *testing.T) {
	const rel = "internal/x/y.go"
	for _, c := range []struct {
		name string
		tool ToolInput
		want bool
	}{
		{"read in the main checkout", tool("Read", map[string]string{"file_path": "/main/internal/x/y.go"}), true},
		{"write relative", tool("Write", map[string]string{"file_path": "internal/x/y.go"}), true},
		{"multiedit", tool("MultiEdit", map[string]string{"file_path": "/work/tree/internal/x/y.go"}), true},
		{"glob pattern", tool("Glob", map[string]string{"pattern": "internal/x/y.go"}), true},
		{"grep pattern names it", tool("Grep", map[string]string{"pattern": "internal/x/y.go"}), true},
		{"bash absolute", tool("Bash", map[string]string{"command": "sed -n 1,9p /work/tree/internal/x/y.go"}), true},
		{"bash quoted", tool("Bash", map[string]string{"command": `wc -l "internal/x/y.go"`}), true},
		{"bash with a line", tool("Bash", map[string]string{"command": "grep -n f internal/x/y.go:12"}), true},
		{"another file", tool("Read", map[string]string{"file_path": "/work/tree/internal/x/yy.go"}), false},
		{"a longer name", tool("Read", map[string]string{"file_path": "/work/tree/xinternal/x/y.go"}), false},
		{"the folder", tool("Grep", map[string]string{"path": "internal/x"}), false},
		{"bash inside a folder name", tool("Bash", map[string]string{"command": "ls internal/x/y.go/z"}), false},
		{"description only", tool("Bash", map[string]string{"description": "read internal/x/y.go"}), false},
	} {
		u := Used([]string{rel}, "/work/tree", "/main", []ToolInput{c.tool}, "")
		if got := slices.Equal(u.Used, []string{rel}); got != c.want {
			t.Errorf("%s: used %v, want %v (%+v)", c.name, got, c.want, u)
		}
	}
}

// TestUsedNone: no inlined reads give the zero Use; reads and no tools are all unused.
func TestUsedNone(t *testing.T) {
	if u := Used(nil, "/w", "/r", []ToolInput{tool("Read", map[string]string{"file_path": "a.go"})}, "a.go"); u.Used != nil || u.Unused != nil {
		t.Errorf("no inlined: %+v", u)
	}
	if u := Used([]string{"a.go", "b.go"}, "/w", "/r", nil, ""); u.Used != nil || !slices.Equal(u.Unused, []string{"a.go", "b.go"}) {
		t.Errorf("no tools: %+v", u)
	}
}
