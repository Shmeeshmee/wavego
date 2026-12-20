package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// This file is the one writer of config.toml: SetMCP replaces the two keys of the [mcp] table and leaves every
// other byte of the file as it was, comments included.

// span is one line-level item of the config text: a section header or a `key = value` entry (an array may run
// over several lines). start is the first byte of its line; end is just past its line break.
type span struct {
	header     bool
	section    string // the section of an entry, or the name of a header
	key        string // the key of an entry
	start, end int
	// valStart and valEnd are the bytes of an entry's value, without the spaces and comment after it.
	valStart, valEnd int
}

// scanTOML walks text like parseTOML and returns the headers and entries with their byte ranges. It checks the
// syntax only, not the sections or keys.
func scanTOML(text string) ([]span, error) {
	p := &tomlParser{s: text, line: 1}
	if strings.HasPrefix(p.s, "\uFEFF") {
		p.i = len("\uFEFF")
	}
	var out []span
	section := ""
	for {
		start := p.i
		p.skipSpace()
		if p.eof() {
			return out, nil
		}
		switch c := p.peek(); {
		case c == '#':
			p.skipComment()
		case c == '\n' || c == '\r':
			if !p.newline() {
				return nil, p.errf("stray carriage return")
			}
		case c == '[':
			name, err := p.header()
			if err != nil {
				return nil, err
			}
			if err := p.endOfLine("[" + name + "]"); err != nil {
				return nil, err
			}
			section = name
			out = append(out, span{header: true, section: name, start: start, end: p.i})
		default:
			e, err := p.keyValue()
			if err != nil {
				return nil, err
			}
			valEnd := p.i
			valStart := start + strings.IndexByte(text[start:valEnd], '=') + 1
			for valStart < valEnd && (text[valStart] == ' ' || text[valStart] == '\t') {
				valStart++
			}
			if err := p.endOfLine("the value of " + e.key); err != nil {
				return nil, err
			}
			out = append(out, span{section: section, key: e.key, start: start, end: p.i, valStart: valStart, valEnd: valEnd})
		}
	}
}

// tomlString writes s as a TOML basic string.
func tomlString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\u%04X`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// tomlList writes `key = [...]`, one string per line, ending with a line break.
func tomlList(key string, ss []string) string {
	if len(ss) == 0 {
		return key + " = []\n"
	}
	var b strings.Builder
	b.WriteString(key + " = [\n")
	for _, s := range ss {
		b.WriteString("  " + tomlString(s) + ",\n")
	}
	b.WriteString("]\n")
	return b.String()
}

// SetMCP rewrites only the [mcp] table of the config file at path, creating the file when it is missing,
// and leaves every other byte as it was.
//
// Inside [mcp], allow_repos and allow_parents are replaced where they stand (a missing one is added after the
// table's last key); other lines of the table, comments included, stay. A file without [mcp] gets the table
// at its end. A file whose syntax cannot be read is refused and left alone.
func SetMCP(path string, repos, parents []string) error {
	if path == "" {
		return errors.New("no config file: set WAVEGO_CONFIG")
	}
	var text string
	mode := os.FileMode(0o644)
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return fmt.Errorf("read config %s: %w", path, err)
	default:
		text = string(b)
		if real, err := filepath.EvalSymlinks(path); err == nil {
			path = real // replace the file a link points to, not the link
		}
		if fi, err := os.Stat(path); err == nil {
			mode = fi.Mode().Perm()
		}
	}
	out, err := setMCPText(text, repos, parents)
	if err != nil {
		return fmt.Errorf("config %s: %w; fix the file first", path, err)
	}
	if out == text && b != nil {
		return nil
	}
	return writeAtomic(path, []byte(out), mode)
}

// setMCPText returns text with the [mcp] keys set.
func setMCPText(text string, repos, parents []string) (string, error) {
	spans, err := scanTOML(text)
	if err != nil {
		return "", err
	}
	values := map[string]string{
		"allow_repos":   tomlList("allow_repos", repos),
		"allow_parents": tomlList("allow_parents", parents),
	}
	head := -1
	for i, sp := range spans {
		if sp.header && sp.section == "mcp" {
			head = i
			break
		}
	}
	if head < 0 {
		var b strings.Builder
		b.WriteString(text)
		if text != "" {
			if !strings.HasSuffix(text, "\n") {
				b.WriteString("\n")
			}
			b.WriteString("\n")
		}
		b.WriteString("[mcp]\n" + values["allow_repos"] + values["allow_parents"])
		return b.String(), nil
	}
	// The table's entries, up to the next header.
	type edit struct {
		start, end int
		with       string
	}
	var edits []edit
	insertAt := spans[head].end
	seen := map[string]bool{}
	for _, sp := range spans[head+1:] {
		if sp.header {
			break
		}
		insertAt = sp.end
		if v, ok := values[sp.key]; ok && !seen[sp.key] {
			seen[sp.key] = true
			edits = append(edits, edit{sp.start, sp.end, v})
		}
	}
	add := ""
	for _, k := range []string{"allow_repos", "allow_parents"} {
		if !seen[k] {
			add += values[k]
		}
	}
	if add != "" {
		if insertAt > 0 && text[insertAt-1] != '\n' {
			add = "\n" + add
		}
		edits = append(edits, edit{insertAt, insertAt, add})
	}
	var b strings.Builder
	pos := 0
	for _, e := range edits { // in order: replacements, then the insertion at or after the last of them
		b.WriteString(text[pos:e.start])
		b.WriteString(e.with)
		pos = e.end
	}
	b.WriteString(text[pos:])
	return b.String(), nil
}

// writeAtomic writes data to path through a temporary file in the same folder, creating the folder.
func writeAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	f, err := os.CreateTemp(dir, ".config-*.toml")
	if err != nil {
		return fmt.Errorf("write config %s: %w", path, err)
	}
	tmp := f.Name()
	_, err = f.Write(data)
	if err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
		return fmt.Errorf("write config %s: %w", path, err)
	}
	return nil
}
