package session

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// CLI is what docs/CLAUDE_CLI.md says the installed claude command supports.
type CLI struct {
	Effort    bool   // the --effort flag exists
	StrictMCP string // the flag that ignores every configured MCP server; "" when there is none
}

// StrictMCPFlag is the flag of testdata/claude-cli/claude-help.txt that starts a session with only the MCP
// servers of --mcp-config, so with none when --mcp-config is not given.
const StrictMCPFlag = "--strict-mcp-config"

// Installed is the claude command captured in docs/CLAUDE_CLI.md (2.1.337): it has --effort and
// --strict-mcp-config.
var Installed = CLI{Effort: true, StrictMCP: StrictMCPFlag}

// Args returns the claude arguments for spec (without the command name) and warnings about what was left out.
// Fresh: --session-id; resume: --resume and no --session-id. The prompt is the last argument.
func Args(cli CLI, spec core.SessionSpec) (args []string, warnings []string) {
	args = []string{"-p", "--output-format", "stream-json", "--verbose"}
	// --add-dir takes several values, so a single-valued flag must follow it before the prompt.
	if len(spec.AddDirs) > 0 {
		args = append(args, "--add-dir")
		args = append(args, spec.AddDirs...)
	}
	args = append(args, "--permission-mode", "auto", "--permission-prompts", "none")
	if spec.Model != "" {
		args = append(args, "--model", spec.Model)
	}
	if spec.Effort != "" {
		if cli.Effort {
			args = append(args, "--effort", spec.Effort)
		} else {
			warnings = append(warnings, fmt.Sprintf("effort %q not passed: the claude command in CLAUDE_CLI.md has no --effort flag", spec.Effort))
		}
	}
	if spec.StrictMCP {
		if cli.StrictMCP != "" {
			args = append(args, cli.StrictMCP)
		} else {
			warnings = append(warnings, "mcp none not applied: the claude command in CLAUDE_CLI.md has no flag that ignores the configured MCP servers")
		}
	}
	if spec.ResumeID != "" {
		args = append(args, "--resume", spec.ResumeID)
	} else if spec.SessionID != "" {
		args = append(args, "--session-id", spec.SessionID)
	}
	if spec.Name != "" {
		args = append(args, "--name", spec.Name)
	}
	args = append(args, spec.Prompt)
	return args, warnings
}

// CapFor returns the memory cap of a session with the given estimate: max(1.5 × estimate, 8 GB) (SPEC §8).
func CapFor(estimate int64) int64 {
	c := estimate + estimate/2
	if floor := int64(8 << 30); c < floor {
		return floor
	}
	return c
}

// uniqueScope returns the unit name of one start: asked with a dash and a random part before ".scope". A unit
// name stays taken while any process of the unit lives, so a resumed session cannot have the name of its first
// start (v2.32 SPEC S3). An empty asked is "wavego".
func uniqueScope(asked string) string {
	base := strings.TrimSuffix(asked, ".scope")
	if base == "" {
		base = "wavego"
	}
	var b [4]byte
	_, _ = rand.Read(b[:]) // never fails: crypto/rand ends the program instead
	return base + "-" + hex.EncodeToString(b[:]) + ".scope"
}

// ScopeArgv wraps argv to run in a user systemd scope named unit, with MemoryMax and swap off. With survive a
// process killed at the cap dies alone (OOMPolicy=continue, see SurviveSystemd); else systemd ends the scope.
func ScopeArgv(unit string, memMax int64, survive bool, argv []string) []string {
	out := []string{"systemd-run", "--user", "--scope", "--quiet", "--collect", "--unit=" + unit,
		"-p", "MemoryMax=" + strconv.FormatInt(memMax, 10), "-p", "MemorySwapMax=0"}
	if survive {
		out = append(out, "-p", "OOMPolicy=continue")
	}
	return append(append(out, "--"), argv...)
}
