package session

import (
	"strings"
	"testing"
)

// TestMCPArgs: the three commands of SPEC Q4, as docs/CLAUDE_CLI.md records them.
func TestMCPArgs(t *testing.T) {
	for _, c := range []struct {
		got  []string
		want string
	}{
		{MCPGet("wavego"), "mcp get wavego"},
		{MCPAdd("wavego", "/opt/w/wavego", "mcp"), "mcp add --scope user wavego -- /opt/w/wavego mcp"},
		{MCPAdd("x", "/bin/x"), "mcp add --scope user x -- /bin/x"},
		{MCPRemove("wavego"), "mcp remove --scope user wavego"},
	} {
		if g := strings.Join(c.got, " "); g != c.want {
			t.Errorf("got %q, want %q", g, c.want)
		}
	}
}
