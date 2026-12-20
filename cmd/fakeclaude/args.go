package main

import (
	"fmt"
	"os"
	"strings"
)

// argKind says what a flag of the real `claude` command takes after it.
type argKind int

const (
	argNone     argKind = iota // a switch
	argOne                     // exactly one value
	argOptional                // an optional value: the next argument unless it starts with "-"
	argMany                    // one or more values, up to the next flag
)

// flagSpec is one flag of `claude --help` (testdata/claude-cli/claude-help.txt).
type flagSpec struct {
	names []string
	kind  argKind
}

// claudeFlags lists every option of the captured `claude --help`.
var claudeFlags = []flagSpec{
	{[]string{"--add-dir"}, argMany},
	{[]string{"--agent"}, argOne},
	{[]string{"--agents"}, argOne},
	{[]string{"--allow-dangerously-skip-permissions"}, argNone},
	{[]string{"--allowedTools", "--allowed-tools"}, argMany},
	{[]string{"--append-system-prompt"}, argOne},
	{[]string{"--autocompact"}, argOne},
	{[]string{"--ax-screen-reader"}, argNone},
	{[]string{"--bg", "--background"}, argNone},
	{[]string{"--bare"}, argNone},
	{[]string{"--betas"}, argMany},
	{[]string{"--brief"}, argNone},
	{[]string{"--chrome"}, argNone},
	{[]string{"--cloud"}, argOptional},
	{[]string{"-c", "--continue"}, argNone},
	{[]string{"--dangerously-skip-permissions"}, argNone},
	{[]string{"-d", "--debug"}, argOptional},
	{[]string{"--debug-file"}, argOne},
	{[]string{"--desktop"}, argNone},
	{[]string{"--disable-slash-commands"}, argNone},
	{[]string{"--disallowedTools", "--disallowed-tools"}, argMany},
	{[]string{"--effort"}, argOne},
	{[]string{"--environment"}, argOne},
	{[]string{"--exclude-dynamic-system-prompt-sections"}, argNone},
	{[]string{"--fallback-model"}, argOne},
	{[]string{"--file"}, argMany},
	{[]string{"--fork-session"}, argNone},
	{[]string{"--forward-subagent-text"}, argNone},
	{[]string{"--from-pr"}, argOptional},
	{[]string{"-h", "--help"}, argNone},
	{[]string{"--ide"}, argNone},
	{[]string{"--include-hook-events"}, argNone},
	{[]string{"--include-partial-messages"}, argNone},
	{[]string{"--input-format"}, argOne},
	{[]string{"--json-schema"}, argOne},
	{[]string{"--max-budget-usd"}, argOne},
	{[]string{"--mcp-config"}, argMany},
	{[]string{"--model"}, argOne},
	{[]string{"-n", "--name"}, argOne},
	{[]string{"--no-chrome"}, argNone},
	{[]string{"--no-session-persistence"}, argNone},
	{[]string{"--output-format"}, argOne},
	{[]string{"--permission-mode"}, argOne},
	{[]string{"--permission-prompts"}, argOne},
	{[]string{"--plugin-dir"}, argOne},
	{[]string{"--plugin-url"}, argOne},
	{[]string{"-p", "--print"}, argNone},
	{[]string{"--prompt-suggestions"}, argOptional},
	{[]string{"--remote-control"}, argOptional},
	{[]string{"--remote-control-session-name-prefix"}, argOne},
	{[]string{"--replay-user-messages"}, argNone},
	{[]string{"--restricted"}, argNone},
	{[]string{"-r", "--resume"}, argOptional},
	{[]string{"--safe-mode"}, argNone},
	{[]string{"--session-id"}, argOne},
	{[]string{"--setting-sources"}, argOne},
	{[]string{"--settings"}, argOne},
	{[]string{"--strict-mcp-config"}, argNone},
	{[]string{"--system-prompt"}, argOne},
	{[]string{"--system-prompt-snapshot"}, argOne},
	{[]string{"--teleport"}, argOptional},
	{[]string{"--tmux"}, argNone},
	{[]string{"--tools"}, argMany},
	{[]string{"--verbose"}, argNone},
	{[]string{"-v", "--version"}, argNone},
	{[]string{"-w", "--worktree"}, argOptional},
}

// args is the parsed command line. Values are keyed by the flag's last (long) name.
type args struct {
	values  map[string][]string // flag -> values given (a switch has one empty value)
	prompt  string
	warning string
}

func lookupFlag(name string) (flagSpec, bool) {
	for _, f := range claudeFlags {
		for _, n := range f.names {
			if n == name {
				return f, true
			}
		}
	}
	return flagSpec{}, false
}

// parseArgs reads argv the way the real command does, with one leniency: when a variadic flag
// (such as --add-dir) swallows the last argument and no prompt is left, that argument is the prompt.
func parseArgs(argv []string) (*args, error) {
	a := &args{values: map[string][]string{}}
	var positional []string
	lastVariadic := ""
	for i := 0; i < len(argv); i++ {
		arg := argv[i]
		if arg == "--" {
			positional = append(positional, argv[i+1:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			positional = append(positional, arg)
			lastVariadic = ""
			continue
		}
		name, inline, hasInline := strings.Cut(arg, "=")
		spec, ok := lookupFlag(name)
		if !ok {
			return nil, fmt.Errorf("error: unknown option '%s'", name)
		}
		key := spec.names[len(spec.names)-1]
		lastVariadic = ""
		switch spec.kind {
		case argNone:
			if hasInline {
				return nil, fmt.Errorf("error: option '%s' does not take a value", name)
			}
			a.values[key] = append(a.values[key], "")
		case argOne:
			if hasInline {
				a.values[key] = append(a.values[key], inline)
				continue
			}
			if i+1 >= len(argv) {
				return nil, fmt.Errorf("error: option '%s' argument missing", name)
			}
			i++
			a.values[key] = append(a.values[key], argv[i])
		case argOptional:
			if hasInline {
				a.values[key] = append(a.values[key], inline)
				continue
			}
			if i+1 < len(argv) && !strings.HasPrefix(argv[i+1], "-") {
				i++
				a.values[key] = append(a.values[key], argv[i])
			} else {
				a.values[key] = append(a.values[key], "")
			}
		case argMany:
			if hasInline {
				a.values[key] = append(a.values[key], inline)
			}
			for i+1 < len(argv) && !strings.HasPrefix(argv[i+1], "-") {
				i++
				a.values[key] = append(a.values[key], argv[i])
			}
			if len(a.values[key]) == 0 {
				return nil, fmt.Errorf("error: option '%s' argument missing", name)
			}
			lastVariadic = key
		}
	}
	switch {
	case len(positional) > 0:
		a.prompt = positional[len(positional)-1]
	case lastVariadic != "" && len(a.values[lastVariadic]) > 1:
		vals := a.values[lastVariadic]
		a.prompt = vals[len(vals)-1]
		a.values[lastVariadic] = vals[:len(vals)-1]
		a.warning = fmt.Sprintf("fakeclaude: the prompt was taken from the values of %s; the real claude may read it as one of them, so put another flag or -- before the prompt", lastVariadic)
	}
	return a, nil
}

// has reports whether a flag was given.
func (a *args) has(key string) bool { _, ok := a.values[key]; return ok }

// get returns the last value given for a flag, or "".
func (a *args) get(key string) string {
	v := a.values[key]
	if len(v) == 0 {
		return ""
	}
	return v[len(v)-1]
}

// all returns every value given for a flag.
func (a *args) all(key string) []string { return a.values[key] }

func warn(format string, v ...any) { fmt.Fprintf(os.Stderr, format+"\n", v...) }
