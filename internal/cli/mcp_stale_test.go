package cli

import (
	"bytes"
	"testing"
)

// TestVersionFlagLine pins the line of `wavego --version`: the MCP server of an older wavego reads the version
// out of it (internal/mcp/stale.go) and compares it with its own root command's version.
func TestVersionFlagLine(t *testing.T) {
	root := NewRoot("v9-3-ga1b2c3d")
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"--version"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "wavego version v9-3-ga1b2c3d\n" || root.Version != "v9-3-ga1b2c3d" {
		t.Fatalf("%q, version %q", got, root.Version)
	}
}
