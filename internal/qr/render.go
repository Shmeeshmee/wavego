package qr

import (
	"fmt"
	"strings"
)

// dark tells whether the module at (x, y) is dark; outside the matrix (the quiet zone) is light.
func (c *Code) dark(x, y int) bool {
	return x >= 0 && y >= 0 && x < c.Size && y < c.Size && c.Dark[y][x]
}

// Terminal draws the code with half blocks, two rows of modules to a line, with a quiet zone of 2.
// The glyphs draw the light modules and the terminal's background shows the dark ones, as on a
// terminal of light text on a dark background; a line past the code's last row counts as dark.
func (c *Code) Terminal() string {
	const quiet = 2
	n := c.Size + 2*quiet
	light := func(x, y int) bool {
		if y >= n {
			return false // below the last row: the terminal's background
		}
		return !c.dark(x-quiet, y-quiet)
	}
	var b strings.Builder
	for y := 0; y < n; y += 2 {
		for x := 0; x < n; x++ {
			top, bottom := light(x, y), light(x, y+1)
			switch {
			case top && bottom:
				b.WriteString("█")
			case top:
				b.WriteString("▀")
			case bottom:
				b.WriteString("▄")
			default:
				b.WriteByte(' ')
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// SVG draws the code as a square SVG image of px pixels, white with black modules, with a quiet
// zone of 4 modules. The view box counts in modules, so the image scales without blurring.
func (c *Code) SVG(px int) string {
	const quiet = 4
	n := c.Size + 2*quiet
	var path strings.Builder
	for y := 0; y < c.Size; y++ {
		for x := 0; x < c.Size; {
			if !c.Dark[y][x] {
				x++
				continue
			}
			run := 1
			for x+run < c.Size && c.Dark[y][x+run] {
				run++
			}
			fmt.Fprintf(&path, "M%d %dh%dv1h-%dz", x+quiet, y+quiet, run, run)
			x += run
		}
	}
	return fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d" shape-rendering="crispEdges">`+
		`<rect width="%d" height="%d" fill="#fff"/><path fill="#000" d="%s"/></svg>`,
		px, px, n, n, n, n, path.String())
}
