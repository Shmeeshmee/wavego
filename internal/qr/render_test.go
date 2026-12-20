package qr

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// tiny is a 3×3 code for the drawing tests: a diagonal of dark modules.
func tiny() *Code {
	return &Code{Size: 3, Dark: [][]bool{
		{true, false, false},
		{false, true, false},
		{false, false, true},
	}}
}

func TestTerminal(t *testing.T) {
	// 3 modules and a quiet zone of 2 on each side: 7 columns and 7 rows, so 4 lines. The glyphs draw
	// the light modules; the row past the last counts as dark.
	want := "███████\n" + // rows 0 and 1: quiet zone
		"██▄▀███\n" + // rows 2 and 3: dark (0,0) on the top at column 2, dark (1,1) below at column 3
		"████▄██\n" + // rows 4 and 5: dark (2,2) on the top at column 4, quiet zone below
		"▀▀▀▀▀▀▀\n" // row 6: quiet zone, nothing below
	if got := tiny().Terminal(); got != want {
		t.Errorf("Terminal\n%s\nwant\n%s", got, want)
	}
}

func TestTerminalOfARealCode(t *testing.T) {
	c, err := Encode("https://10.0.0.2:7443/pair")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(c.Terminal(), "\n"), "\n")
	n := c.Size + 4
	if len(lines) != (n+1)/2 {
		t.Errorf("%d lines for a %d-module code, want %d", len(lines), c.Size, (n+1)/2)
	}
	for i, l := range lines {
		if got := len([]rune(l)); got != n {
			t.Errorf("line %d: %d columns, want %d", i, got, n)
		}
	}
	if lines[0] != strings.Repeat("█", n) {
		t.Errorf("first line is not the light quiet zone: %q", lines[0])
	}
}

func TestSVG(t *testing.T) {
	got := tiny().SVG(110)
	want := `<svg xmlns="http://www.w3.org/2000/svg" width="110" height="110" viewBox="0 0 11 11" shape-rendering="crispEdges">` +
		`<rect width="11" height="11" fill="#fff"/><path fill="#000" d="M4 4h1v1h-1zM5 5h1v1h-1zM6 6h1v1h-1z"/></svg>`
	if got != want {
		t.Errorf("SVG\n got %s\nwant %s", got, want)
	}

	// A real code: one rectangle per run of dark modules, all inside the quiet zone of 4, as many dark
	// modules as the matrix has.
	c, err := Encode("wavego pairing")
	if err != nil {
		t.Fatal(err)
	}
	svg := c.SVG(240)
	if !strings.Contains(svg, `width="240" height="240" viewBox="0 0 29 29"`) {
		t.Errorf("SVG head: %.160s", svg)
	}
	dark := 0
	for _, row := range c.Dark {
		for _, d := range row {
			if d {
				dark++
			}
		}
	}
	drawn := 0
	for _, m := range regexp.MustCompile(`M(\d+) (\d+)h(\d+)`).FindAllStringSubmatch(svg, -1) {
		x, _ := strconv.Atoi(m[1])
		y, _ := strconv.Atoi(m[2])
		w, _ := strconv.Atoi(m[3])
		if x < 4 || y < 4 || x+w > 4+c.Size || y >= 4+c.Size {
			t.Errorf("run at %d,%d width %d outside the code", x, y, w)
		}
		for i := 0; i < w; i++ {
			if !c.Dark[y-4][x-4+i] {
				t.Errorf("run at %d,%d covers a light module", x, y)
			}
		}
		drawn += w
	}
	if drawn != dark {
		t.Errorf("%d modules drawn, %d dark", drawn, dark)
	}
}
