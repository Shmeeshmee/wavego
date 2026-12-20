package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// loadMCP reads the [mcp] table of the file at path, failing the test on any error.
func loadMCP(t *testing.T, path string) MCP {
	t.Helper()
	c, err := LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return c.MCP
}

func TestSetMCPCreatesAMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wavego", "config.toml")
	if err := SetMCP(path, []string{"/home/user/example-app"}, []string{"/home/user/code"}); err != nil {
		t.Fatal(err)
	}
	m := loadMCP(t, path)
	if !slices.Equal(m.AllowRepos, []string{"/home/user/example-app"}) || !slices.Equal(m.AllowParents, []string{"/home/user/code"}) {
		t.Fatalf("read back %+v", m)
	}
	b, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(b), "[mcp]\n") {
		t.Fatalf("file:\n%s", b)
	}
}

const before = "\uFEFF# wavego config\n\n[run]\nmax = 2 # two at once\ntimeout = \"60m\"\n\n# the MCP server\n"
const mcpTable = "[mcp] # allow list\n# keep this comment\nallow_repos = [\n  \"/home/user/old\", # old one\n  \"/home/user/older\",\n]\n# trailing comment\n\n"
const after = "[serve]\naddr = \"127.0.0.1:9999\"\r\n\n[purge]\nplan = \"keep\"\n# last line has no newline"

func TestSetMCPKeepsEverythingOutsideTheTable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(before+mcpTable+after), 0o600); err != nil {
		t.Fatal(err)
	}
	repos := []string{"/home/user/a", `/home/user/we"ird\path`}
	if err := SetMCP(path, repos, []string{"/home/user/code"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	got := string(b)
	if !strings.HasPrefix(got, before) || !strings.HasSuffix(got, after) {
		t.Fatalf("outside [mcp] changed:\n%s", got)
	}
	table := strings.TrimSuffix(strings.TrimPrefix(got, before), after)
	for _, want := range []string{"[mcp] # allow list\n", "# keep this comment\n", "# trailing comment\n", "allow_parents"} {
		if !strings.Contains(table, want) {
			t.Fatalf("table lost %q:\n%s", want, table)
		}
	}
	if strings.Contains(table, "old") {
		t.Fatalf("old entries kept:\n%s", table)
	}
	m := loadMCP(t, path)
	if !slices.Equal(m.AllowRepos, repos) || !slices.Equal(m.AllowParents, []string{"/home/user/code"}) {
		t.Fatalf("read back %+v", m)
	}
	c, _ := LoadFile(path)
	if c.Run.Max != 2 || c.Serve.Addr != "127.0.0.1:9999" || c.Purge.Plan != "keep" {
		t.Fatalf("other tables: %+v", c)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode().Perm())
	}

	// Again, with both keys in place: replaced where they stand; emptied lists stay readable.
	if err := SetMCP(path, nil, nil); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(path)
	if got := string(b); !strings.HasPrefix(got, before) || !strings.HasSuffix(got, after) {
		t.Fatalf("outside [mcp] changed:\n%s", got)
	}
	if m := loadMCP(t, path); len(m.AllowRepos) != 0 || len(m.AllowParents) != 0 {
		t.Fatalf("read back %+v", m)
	}
}

func TestSetMCPAddsTheTable(t *testing.T) {
	for _, text := range []string{"[run]\nmax = 2\n", "# only a comment, no newline", "[mcp]", "[mcp]\nallow_parents = []"} {
		path := filepath.Join(t.TempDir(), "config.toml")
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := SetMCP(path, []string{"/home/user/x"}, nil); err != nil {
			t.Fatalf("%q: %v", text, err)
		}
		b, _ := os.ReadFile(path)
		if !strings.HasPrefix(string(b), strings.TrimSuffix(text, "allow_parents = []")) {
			t.Fatalf("%q: prefix changed:\n%s", text, b)
		}
		if m := loadMCP(t, path); !slices.Equal(m.AllowRepos, []string{"/home/user/x"}) {
			t.Fatalf("%q: read back %+v from\n%s", text, m, b)
		}
		if strings.Count(string(b), "[mcp]") != 1 || strings.Count(string(b), "allow_parents") != 1 {
			t.Fatalf("%q: duplicated:\n%s", text, b)
		}
	}
}

func TestSetMCPRefusesABrokenFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	text := "[run]\nmax = = 2\n"
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	err := SetMCP(path, []string{"/home/user/x"}, nil)
	if err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("err %v", err)
	}
	if b, _ := os.ReadFile(path); string(b) != text {
		t.Fatalf("file changed:\n%s", b)
	}
}
