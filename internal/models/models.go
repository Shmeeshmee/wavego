// Package models knows which model names pin a version, and which Claude Code the newest models need.
package models

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// families are the aliases of the claude command that follow the newest version.
const families = `(opus|sonnet|haiku|fable)`

// versioned are the full model names: "claude-opus-5-5", "claude-opus-4-20250514", and the older order
// "claude-3-5-sonnet-20241022"; each with an optional context mark such as "[1m]".
var versioned = []*regexp.Regexp{
	regexp.MustCompile(`^claude-` + families + `(?:-[0-9]+)+(\[[^\]]+\])?$`),
	regexp.MustCompile(`^claude(?:-[0-9]+)+-` + families + `(?:-[0-9]+|-latest)?(\[[^\]]+\])?$`),
}

// Pinned reports whether name is a full version, and the alias that follows the newest version instead. The
// alias keeps the name's context mark: "claude-opus-5-5[1m]" gives "opus[1m]".
func Pinned(name string) (alias string, pinned bool) {
	name = strings.ToLower(strings.TrimSpace(name))
	for _, re := range versioned {
		if m := re.FindStringSubmatch(name); m != nil {
			return m[1] + m[2], true
		}
	}
	return "", false
}

// Warning is the line about a pinned name at where, such as "package 1.2"; "" when name is not pinned.
func Warning(where, name string) string {
	alias, pinned := Pinned(name)
	if !pinned {
		return ""
	}
	return fmt.Sprintf("%s pins %s; `%s` follows the newest version", where, strings.TrimSpace(name), alias)
}

// Need is the oldest Claude Code that runs some models.
type Need struct{ Models, ClaudeCode string }

// newest is what the newest models need.
var newest = Need{Models: "Opus 5.6 and Sonnet 5.6", ClaudeCode: "2.1.354"}

// TooOld reports whether version, as `claude --version` prints it ("2.1.337 (Claude Code)"), is too old for
// the newest models, and what they need. A version it cannot read is not called too old.
func TooOld(version string) (Need, bool) {
	have, ok := parse(version)
	if !ok {
		return Need{}, false
	}
	want, _ := parse(newest.ClaudeCode)
	for i := range want {
		if have[i] != want[i] {
			if have[i] < want[i] {
				return newest, true
			}
			break
		}
	}
	return Need{}, false
}

var versionRE = regexp.MustCompile(`^v?([0-9]+)\.([0-9]+)\.([0-9]+)`)

// parse reads the three numbers a version line starts with.
func parse(version string) (v [3]int, ok bool) {
	m := versionRE.FindStringSubmatch(strings.TrimSpace(version))
	if m == nil {
		return v, false
	}
	for i := range v {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return v, false
		}
		v[i] = n
	}
	return v, true
}
