// Package term is what `wavego watch` needs of a terminal: whether a file is one, its size, a mode that
// reads single keys, and the escape codes of a redraw. Built on the standard library and syscall only; on a
// system other than Linux and macOS no file is a terminal.
package term

import (
	"strings"
	"unicode/utf8"
)

// ClearScreen moves the cursor home and clears the screen: what a redraw writes first.
const ClearScreen = "\x1b[H\x1b[2J"

// The colours of a screen, and Reset that ends one.
const (
	Bold   = "\x1b[1m"
	Dim    = "\x1b[2m"
	Red    = "\x1b[31m"
	Green  = "\x1b[32m"
	Yellow = "\x1b[33m"
	Cyan   = "\x1b[36m"
	Reset  = "\x1b[0m"
)

// The size of a terminal whose size cannot be learned, and of anything that is not a terminal.
const (
	DefaultCols = 80
	DefaultRows = 24
)

// Paint wraps s in a colour when color is set and s is not empty.
func Paint(s, colour string, color bool) string {
	if !color || s == "" || colour == "" {
		return s
	}
	return colour + s + Reset
}

// Width is how many characters s shows: its runes, escape sequences left out.
func Width(s string) int {
	n := 0
	for i := 0; i < len(s); {
		if s[i] == 0x1b {
			i = skipEscape(s, i)
			continue
		}
		_, size := utf8.DecodeRuneInString(s[i:])
		i += size
		n++
	}
	return n
}

// skipEscape returns the index after the escape sequence that starts at i.
func skipEscape(s string, i int) int {
	i++
	if i < len(s) && s[i] == '[' {
		i++
		for i < len(s) && (s[i] < 0x40 || s[i] > 0x7e) {
			i++
		}
	}
	return i + 1
}

// Cut shortens a line of plain text to at most width characters, ending a shortened one with "…".
func Cut(s string, width int) string {
	if width <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= width {
		return s
	}
	r := []rune(s)
	if width == 1 {
		return "…"
	}
	return strings.TrimRight(string(r[:width-1]), " ") + "…"
}

// Pad fills s with spaces on the right to width characters.
func Pad(s string, width int) string {
	if n := Width(s); n < width {
		return s + strings.Repeat(" ", width-n)
	}
	return s
}
