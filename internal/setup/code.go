package setup

import (
	"context"
	"strconv"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/session"
)

// serverName is the name wavego's MCP server is registered under.
const serverName = "wavego"

// stepCode registers wavego with Claude Code (SPEC Q4): `claude mcp get wavego`, then nothing when it already
// runs this binary, remove and add when it runs another, add when it is missing. The command lines come from
// internal/session. A dry run runs only the get.
func stepCode(ctx context.Context, o Options) Step {
	s := Step{Name: "claude code mcp"}
	if o.NoCode {
		s.Status, s.Detail = Skipped, "--no-code"
		return s
	}
	claude, err := o.LookPath("claude")
	if err != nil {
		s.Status, s.Detail = Skipped, "the Claude Code CLI (claude) is not on PATH"
		s.Fix = "install Claude Code, then run wavego setup again"
		return s
	}
	if o.Exe == "" {
		s.Status, s.Detail = Failed, "the path of the running binary is unknown"
		return s
	}
	add := session.MCPAdd(serverName, o.Exe, "mcp")
	remove := session.MCPRemove(serverName)
	manualAdd := shellLine("claude", add)
	manualBoth := shellLine("claude", remove) + " && " + manualAdd

	stdout, stderr, code, err := o.Exec.Run(ctx, claude, session.MCPGet(serverName)...)
	if err != nil {
		s.Status, s.Detail, s.Fix = Failed, "claude mcp get: "+err.Error(), manualAdd
		return s
	}
	var steps [][]string
	fix := manualAdd
	if code == 0 {
		old, known := registeredCommand(stdout)
		if old == o.Exe || (!known && strings.Contains(string(stdout), o.Exe)) {
			s.Status, s.Detail = OK, "already registered ("+o.Exe+")"
			return s
		}
		if !known {
			old = "another path"
		}
		s.Detail = "was " + old + ", now " + o.Exe
		steps, fix = [][]string{remove, add}, manualBoth
	} else {
		s.Detail = "registered " + o.Exe + " mcp in the user scope"
		steps = [][]string{add}
	}
	if o.DryRun {
		var lines []string
		for _, a := range steps {
			lines = append(lines, shellLine("claude", a))
		}
		s.Status, s.Detail = Changed, "would change: "+strings.Join(lines, " && ")+" ("+s.Detail+")"
		return s
	}
	for _, a := range steps {
		_, stderr, code, err = o.Exec.Run(ctx, claude, a...)
		if err != nil || code != 0 {
			why := lastLine(stderr)
			if err != nil {
				why = err.Error()
			}
			if why == "" {
				why = "exit status " + strconv.Itoa(code)
			}
			s.Status, s.Detail, s.Fix = Failed, "claude "+strings.Join(a[:2], " ")+" failed: "+why, fix
			return s
		}
	}
	s.Status = Changed
	return s
}

// registeredCommand reads the server's command from `claude mcp get` output: the value of its "Command:" line.
// known is false when there is no such line.
func registeredCommand(out []byte) (command string, known bool) {
	for _, line := range strings.Split(string(out), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "Command:"); ok {
			if v = strings.TrimSpace(v); v != "" {
				return v, true
			}
		}
	}
	return "", false
}

// shellLine is name and args as one line to paste into a shell, quoting the words that need it.
func shellLine(name string, args []string) string {
	words := []string{name}
	for _, a := range args {
		words = append(words, shellQuote(a))
	}
	return strings.Join(words, " ")
}

// shellQuote quotes w for a POSIX shell when it holds anything but safe characters.
func shellQuote(w string) string {
	if w != "" && strings.Trim(w, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./=:@+,") == "" {
		return w
	}
	return "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
}
