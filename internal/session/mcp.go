package session

// The `claude mcp` subcommands wavego setup runs (SPEC Q4; docs/CLAUDE_CLI.md, "MCP servers"). Every command
// line for claude is built in this package.

// MCPScope is the scope wavego registers its server in: the user's, so every project sees it.
const MCPScope = "user"

// MCPGet returns the argv (without "claude") that prints the server name: exit 0 and its command when it is
// registered, non-zero when it is not.
func MCPGet(name string) []string { return []string{"mcp", "get", name} }

// MCPAdd returns the argv (without "claude") that registers the stdio server name, run as command with args,
// in the user scope.
func MCPAdd(name, command string, args ...string) []string {
	return append([]string{"mcp", "add", "--scope", MCPScope, name, "--", command}, args...)
}

// MCPRemove returns the argv (without "claude") that removes the server name from the user scope.
func MCPRemove(name string) []string { return []string{"mcp", "remove", "--scope", MCPScope, name} }
