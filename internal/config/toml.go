package config

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// This file reads the part of TOML that config.toml uses (SPEC v1.1 §2): `[section]` lines, `key = value` with a
// string, an integer, a boolean or an array of strings (on one line or over several), and `#` comments. Anything
// else is an error that names its line.

// kind is the type of a value.
type kind int

const (
	kString kind = iota
	kInt
	kBool
	kStrings
	kFloat // only for keys that take a number: an integer is accepted there too
)

func (k kind) String() string {
	switch k {
	case kString:
		return "a string"
	case kInt:
		return "an integer"
	case kBool:
		return "a boolean"
	case kFloat:
		return "a number"
	default:
		return "an array of strings"
	}
}

// value is one parsed value.
type value struct {
	kind kind
	s    string
	i    int
	b    bool
	ss   []string
	f    float64
	tok  string // the float as written
}

// entry is one `key = value` line of a section.
type entry struct {
	section, key string
	line         int
	val          value
}

// tomlParser walks the text; line is the 1-based line of s[i].
type tomlParser struct {
	s    string
	i    int
	line int
}

func (p *tomlParser) errf(format string, a ...any) error {
	return fmt.Errorf("line %d: %s", p.line, fmt.Sprintf(format, a...))
}

func (p *tomlParser) eof() bool { return p.i >= len(p.s) }

func (p *tomlParser) peek() byte {
	if p.eof() {
		return 0
	}
	return p.s[p.i]
}

// skipSpace skips spaces and tabs.
func (p *tomlParser) skipSpace() {
	for !p.eof() && (p.s[p.i] == ' ' || p.s[p.i] == '\t') {
		p.i++
	}
}

// skipComment skips a `#` comment up to (not over) the end of the line.
func (p *tomlParser) skipComment() {
	if p.peek() != '#' {
		return
	}
	for !p.eof() && p.s[p.i] != '\n' {
		p.i++
	}
}

// newline consumes "\n" or "\r\n" and reports whether it did.
func (p *tomlParser) newline() bool {
	if strings.HasPrefix(p.s[p.i:], "\r\n") {
		p.i += 2
	} else if p.peek() == '\n' {
		p.i++
	} else {
		return false
	}
	p.line++
	return true
}

// endOfLine expects only spaces and a comment before the end of the line, and consumes the line break.
func (p *tomlParser) endOfLine(after string) error {
	p.skipSpace()
	p.skipComment()
	if p.eof() || p.newline() {
		return nil
	}
	return p.errf("unexpected %q after %s", rest(p.s[p.i:]), after)
}

// rest returns the text up to the end of the line, shortened for a message.
func rest(s string) string {
	if n := strings.IndexAny(s, "\r\n"); n >= 0 {
		s = s[:n]
	}
	if len(s) > 30 {
		s = s[:30] + "..."
	}
	return s
}

func isBareKey(c byte) bool {
	return c == '_' || c == '-' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// parseTOML reads text into its entries, in order. sections holds the section names the caller knows.
func parseTOML(text string, sections map[string]bool) ([]entry, error) {
	p := &tomlParser{s: text, line: 1}
	if strings.HasPrefix(p.s, "\uFEFF") {
		p.i = len("\uFEFF")
	}
	var out []entry
	section := ""
	seenSection := map[string]bool{}
	seenKey := map[string]int{}
	for {
		p.skipSpace()
		if p.eof() {
			return out, nil
		}
		switch c := p.peek(); {
		case c == '#':
			p.skipComment()
			continue
		case c == '\n' || c == '\r':
			if !p.newline() {
				return nil, p.errf("stray carriage return")
			}
			continue
		case c == '[':
			name, err := p.header()
			if err != nil {
				return nil, err
			}
			if !sections[name] {
				return nil, p.errf("unknown section [%s]", name)
			}
			if seenSection[name] {
				return nil, p.errf("section [%s] appears twice", name)
			}
			seenSection[name] = true
			section = name
			if err := p.endOfLine("[" + name + "]"); err != nil {
				return nil, err
			}
		default:
			e, err := p.keyValue()
			if err != nil {
				return nil, err
			}
			e.section = section
			full := e.key
			if section != "" {
				full = section + "." + e.key
			}
			if first, ok := seenKey[full]; ok {
				return nil, p.errf("key %s already set on line %d", full, first)
			}
			seenKey[full] = e.line
			out = append(out, e)
			if err := p.endOfLine("the value of " + full); err != nil {
				return nil, err
			}
		}
	}
}

// header reads `[name]`.
func (p *tomlParser) header() (string, error) {
	p.i++ // '['
	if p.peek() == '[' {
		return "", p.errf("an array of tables ([[...]]) is not supported")
	}
	p.skipSpace()
	start := p.i
	for !p.eof() && isBareKey(p.s[p.i]) {
		p.i++
	}
	name := p.s[start:p.i]
	p.skipSpace()
	switch c := p.peek(); {
	case c == '.':
		return "", p.errf("a nested table is not supported")
	case c == '"' || c == '\'':
		return "", p.errf("a quoted table name is not supported")
	case c != ']' || name == "":
		return "", p.errf("bad section line; write it like [run]")
	}
	p.i++
	return name, nil
}

// keyValue reads `key = value`.
func (p *tomlParser) keyValue() (entry, error) {
	line := p.line
	if c := p.peek(); c == '"' || c == '\'' {
		return entry{}, p.errf("a quoted key is not supported")
	}
	start := p.i
	for !p.eof() && isBareKey(p.s[p.i]) {
		p.i++
	}
	key := p.s[start:p.i]
	if key == "" {
		return entry{}, p.errf("unexpected %q; want key = value", rest(p.s[p.i:]))
	}
	p.skipSpace()
	if p.peek() == '.' {
		return entry{}, p.errf("a dotted key (nested table) is not supported")
	}
	if p.peek() != '=' {
		return entry{}, p.errf("want = after key %s", key)
	}
	p.i++
	p.skipSpace()
	v, err := p.value(true)
	if err != nil {
		return entry{}, err
	}
	return entry{key: key, line: line, val: v}, nil
}

// value reads a value; arrays are allowed only at the top level.
func (p *tomlParser) value(top bool) (value, error) {
	switch c := p.peek(); {
	case p.eof() || c == '\n' || c == '\r' || c == '#':
		return value{}, p.errf("missing value")
	case c == '"':
		s, err := p.basicString()
		return value{kind: kString, s: s}, err
	case c == '\'':
		s, err := p.literalString()
		return value{kind: kString, s: s}, err
	case c == '[':
		if !top {
			return value{}, p.errf("an array inside an array is not supported")
		}
		ss, err := p.array()
		return value{kind: kStrings, ss: ss}, err
	case c == '{':
		return value{}, p.errf("an inline table is not supported")
	}
	start := p.i
	for !p.eof() && !strings.ContainsRune(" \t\r\n,]#", rune(p.s[p.i])) {
		p.i++
	}
	tok := p.s[start:p.i]
	switch tok {
	case "true":
		return value{kind: kBool, b: true}, nil
	case "false":
		return value{kind: kBool, b: false}, nil
	}
	if n, ok := parseInt(tok); ok {
		return value{kind: kInt, i: n}, nil
	}
	if looksLikeDate(tok) {
		return value{}, p.errf("a date or time (%s) is not supported", tok)
	}
	if tok == "inf" || tok == "nan" || strings.HasSuffix(tok, "inf") || strings.HasSuffix(tok, "nan") {
		return value{}, p.errf("a float (%s) is not supported", tok)
	}
	if f, err := strconv.ParseFloat(strings.ReplaceAll(tok, "_", ""), 64); err == nil {
		return value{kind: kFloat, f: f, tok: tok}, nil
	}
	return value{}, p.errf("bad value %q; use a quoted string, an integer, true, false or [\"a\", \"b\"]", tok)
}

// parseInt reads a decimal integer with an optional sign and single underscores between digits.
func parseInt(tok string) (int, bool) {
	digits := strings.TrimLeft(tok, "+-")
	if len(tok)-len(digits) > 1 || digits == "" {
		return 0, false
	}
	if len(digits) > 1 && digits[0] == '0' {
		return 0, false
	}
	for i := 0; i < len(digits); i++ {
		c := digits[i]
		if c == '_' {
			if i == 0 || i == len(digits)-1 || digits[i+1] == '_' {
				return 0, false
			}
			continue
		}
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(strings.ReplaceAll(tok, "_", ""), 10, strconv.IntSize)
	if err != nil {
		return 0, false
	}
	return int(n), true
}

// looksLikeDate reports a TOML date or time: 1979-05-27, 07:32:00, 1979-05-27T07:32:00Z.
func looksLikeDate(tok string) bool {
	if len(tok) >= 5 && tok[2] == ':' && isDigits(tok[:2]) {
		return true
	}
	return len(tok) >= 10 && isDigits(tok[:4]) && tok[4] == '-' && isDigits(tok[5:7]) && tok[7] == '-' && isDigits(tok[8:10])
}

func isDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s != ""
}

// basicString reads "..." with escapes.
func (p *tomlParser) basicString() (string, error) {
	if strings.HasPrefix(p.s[p.i:], `"""`) {
		return "", p.errf("a multi-line string is not supported")
	}
	p.i++
	var b strings.Builder
	for {
		if p.eof() || p.peek() == '\n' || p.peek() == '\r' {
			return "", p.errf("string not closed on its line")
		}
		c := p.s[p.i]
		p.i++
		switch c {
		case '"':
			return b.String(), nil
		case '\\':
			if p.eof() {
				return "", p.errf("string not closed on its line")
			}
			e := p.s[p.i]
			p.i++
			switch e {
			case '"', '\\':
				b.WriteByte(e)
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			case 'b':
				b.WriteByte('\b')
			case 'f':
				b.WriteByte('\f')
			case 'u', 'U':
				n := 4
				if e == 'U' {
					n = 8
				}
				if p.i+n > len(p.s) {
					return "", p.errf("bad escape \\%c in string", e)
				}
				r, err := strconv.ParseUint(p.s[p.i:p.i+n], 16, 32)
				if err != nil || !utf8.ValidRune(rune(r)) {
					return "", p.errf("bad escape \\%c%s in string", e, p.s[p.i:p.i+n])
				}
				p.i += n
				b.WriteRune(rune(r))
			default:
				return "", p.errf("bad escape \\%c in string", e)
			}
		default:
			b.WriteByte(c)
		}
	}
}

// literalString reads '...' without escapes.
func (p *tomlParser) literalString() (string, error) {
	if strings.HasPrefix(p.s[p.i:], "'''") {
		return "", p.errf("a multi-line string is not supported")
	}
	p.i++
	start := p.i
	for !p.eof() && p.s[p.i] != '\'' {
		if p.s[p.i] == '\n' || p.s[p.i] == '\r' {
			return "", p.errf("string not closed on its line")
		}
		p.i++
	}
	if p.eof() {
		return "", p.errf("string not closed on its line")
	}
	s := p.s[start:p.i]
	p.i++
	return s, nil
}

// skipBlank skips spaces, comments and line breaks inside an array.
func (p *tomlParser) skipBlank() {
	for {
		p.skipSpace()
		p.skipComment()
		if !p.newline() {
			return
		}
	}
}

// array reads ["a", "b"], over one line or several, with an optional trailing comma.
func (p *tomlParser) array() ([]string, error) {
	open := p.line
	p.i++ // '['
	out := []string{}
	for {
		p.skipBlank()
		if p.eof() {
			p.line = open
			return nil, p.errf("array not closed")
		}
		if p.peek() == ']' {
			p.i++
			return out, nil
		}
		v, err := p.value(false)
		if err != nil {
			return nil, err
		}
		if v.kind != kString {
			return nil, p.errf("an array may hold only strings, not %s", v.kind)
		}
		out = append(out, v.s)
		p.skipBlank()
		switch p.peek() {
		case ',':
			p.i++
		case ']':
			p.i++
			return out, nil
		default:
			if p.eof() {
				p.line = open
				return nil, p.errf("array not closed")
			}
			return nil, p.errf("want , or ] in array, not %q", rest(p.s[p.i:]))
		}
	}
}
