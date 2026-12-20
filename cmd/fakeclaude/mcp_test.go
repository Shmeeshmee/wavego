package main

import (
	"strings"
	"testing"
)

// TestMCPGetAddRemove: claude mcp get, add and remove keep the servers in a file under FAKECLAUDE_DIR, with
// the exit codes of SPEC Q4.
func TestMCPGetAddRemove(t *testing.T) {
	f := newFixture(t)
	if r := f.run(f.main, nil, "mcp", "get", "wavego"); r.code == 0 || !strings.Contains(r.stderr, "No MCP server") {
		t.Errorf("get before add: exit %d, %q", r.code, r.stderr)
	}
	if r := f.run(f.main, nil, "mcp", "add", "--scope", "user", "wavego", "--", "/opt/w/wavego", "mcp"); r.code != 0 {
		t.Fatalf("add: exit %d, %q", r.code, r.stderr)
	}
	r := f.run(f.main, nil, "mcp", "get", "wavego")
	if r.code != 0 || !strings.Contains(r.stdout, "  Command: /opt/w/wavego\n") ||
		!strings.Contains(r.stdout, "  Args: mcp\n") || !strings.Contains(r.stdout, "Scope: user") {
		t.Errorf("get: exit %d\n%s", r.code, r.stdout)
	}
	if r := f.run(f.main, nil, "mcp", "add", "--scope", "user", "wavego", "--", "/b", "mcp"); r.code == 0 {
		t.Error("a second add of the same name succeeded")
	}
	if r := f.run(f.main, nil, "mcp", "remove", "--scope", "user", "wavego"); r.code != 0 {
		t.Fatalf("remove: exit %d, %q", r.code, r.stderr)
	}
	if r := f.run(f.main, nil, "mcp", "get", "wavego"); r.code == 0 {
		t.Error("get after remove succeeded")
	}
	if r := f.run(f.main, nil, "mcp", "remove", "--scope", "user", "wavego"); r.code == 0 {
		t.Error("remove of a missing server succeeded")
	}
	if r := f.run(f.main, []string{"FAKECLAUDE_MCP_FAIL=add"}, "mcp", "add", "--scope", "user", "w", "--", "/b"); r.code == 0 || r.stderr == "" {
		t.Errorf("FAKECLAUDE_MCP_FAIL=add: exit %d, %q", r.code, r.stderr)
	}
}
