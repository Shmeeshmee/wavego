package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// mcpServer is one registered server in $FAKECLAUDE_DIR/mcp.json.
type mcpServer struct {
	Scope   string   `json:"scope"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

// runMCP answers `claude mcp get|add|remove` (docs/CLAUDE_CLI.md, testdata/claude-cli/mcp-help.txt), keeping
// the servers in $FAKECLAUDE_DIR/mcp.json. FAKECLAUDE_MCP_FAIL=<subcommand> makes that subcommand fail.
func runMCP(argv []string, fakeDir string) int {
	if len(argv) == 0 {
		warn("Usage: claude mcp [options] [command]  (fakeclaude: get, add, remove)")
		return 1
	}
	sub, rest := argv[0], argv[1:]
	if fakeDir == "" {
		warn("fakeclaude: claude mcp needs FAKECLAUDE_DIR, where it keeps its servers")
		return 2
	}
	if os.Getenv("FAKECLAUDE_MCP_FAIL") == sub {
		warn("fakeclaude: mcp %s failed as FAKECLAUDE_MCP_FAIL asked", sub)
		return 1
	}
	file := filepath.Join(fakeDir, "mcp.json")
	servers, err := loadServers(file)
	if err != nil {
		warn("fakeclaude: %v", err)
		return 2
	}
	switch sub {
	case "get":
		if len(rest) != 1 {
			warn("error: claude mcp get takes one name")
			return 1
		}
		s, ok := servers[rest[0]]
		if !ok {
			warn("No MCP server found with name: %s", rest[0])
			return 1
		}
		fmt.Printf("%s:\n  Scope: %s\n  Type: stdio\n  Command: %s\n  Args: %s\n\nTo remove this server, run: claude mcp remove %q -s %s\n",
			rest[0], s.Scope, s.Command, strings.Join(s.Args, " "), rest[0], s.Scope)
		return 0
	case "add":
		scope, words, err := scopeAndWords(rest)
		if err != nil {
			warn("%v", err)
			return 1
		}
		dash := -1
		for i, w := range words {
			if w == "--" {
				dash = i
				break
			}
		}
		if dash != 1 || len(words) < 3 {
			warn("error: usage: claude mcp add [--scope <scope>] <name> -- <command> [args...]")
			return 1
		}
		name := words[0]
		if _, ok := servers[name]; ok {
			warn("MCP server %s already exists in %s config", name, scope)
			return 1
		}
		servers[name] = mcpServer{Scope: scope, Command: words[2], Args: append([]string{}, words[3:]...)}
		if err := saveServers(file, servers); err != nil {
			warn("fakeclaude: %v", err)
			return 2
		}
		fmt.Printf("Added stdio MCP server %s with command: %s to %s config\n", name, strings.Join(words[2:], " "), scope)
		return 0
	case "remove":
		_, words, err := scopeAndWords(rest)
		if err != nil {
			warn("%v", err)
			return 1
		}
		if len(words) != 1 {
			warn("error: claude mcp remove takes one name")
			return 1
		}
		if _, ok := servers[words[0]]; !ok {
			warn("No MCP server found with name: %s", words[0])
			return 1
		}
		delete(servers, words[0])
		if err := saveServers(file, servers); err != nil {
			warn("fakeclaude: %v", err)
			return 2
		}
		fmt.Printf("Removed MCP server %s\n", words[0])
		return 0
	}
	warn("error: unknown command 'mcp %s' (fakeclaude: get, add, remove)", sub)
	return 1
}

// scopeAndWords takes -s/--scope out of argv (default "local") and returns the other words; everything from
// "--" on is kept as it is.
func scopeAndWords(argv []string) (scope string, words []string, err error) {
	scope = "local"
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		switch {
		case a == "--":
			return scope, append(words, argv[i:]...), nil
		case a == "-s" || a == "--scope":
			if i+1 >= len(argv) {
				return "", nil, fmt.Errorf("error: option '%s' argument missing", a)
			}
			i++
			scope = argv[i]
		case strings.HasPrefix(a, "--scope="):
			scope = strings.TrimPrefix(a, "--scope=")
		case strings.HasPrefix(a, "-"):
			return "", nil, fmt.Errorf("error: unknown option '%s'", a)
		default:
			words = append(words, a)
		}
	}
	if scope != "local" && scope != "user" && scope != "project" {
		return "", nil, fmt.Errorf("error: invalid scope '%s'", scope)
	}
	return scope, words, nil
}

func loadServers(file string) (map[string]mcpServer, error) {
	servers := map[string]mcpServer{}
	b, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return servers, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &servers); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return servers, nil
}

func saveServers(file string, servers map[string]mcpServer) error {
	b, err := json.MarshalIndent(servers, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	return os.WriteFile(file, append(b, '\n'), 0o644)
}
