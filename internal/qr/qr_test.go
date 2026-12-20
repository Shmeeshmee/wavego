package qr

import (
	"bufio"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The files in testdata hold reference module matrices made by an independent encoder (rsc.io/qr's
// coding package, v0.2.0), one per mask: '#' dark, '.' light. annex-i.txt is the standard's worked
// example of Annex I, "01234567" at 1-M with mask pattern 010.

type golden struct {
	text    string
	version int
	masks   map[int][]string
}

func readGolden(t *testing.T, name string) golden {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	g := golden{masks: map[int][]string{}}
	mask := -1
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "text "):
			if g.text, err = strconv.Unquote(strings.TrimPrefix(line, "text ")); err != nil {
				t.Fatal(err)
			}
		case strings.HasPrefix(line, "version "):
			g.version, _ = strconv.Atoi(strings.TrimPrefix(line, "version "))
		case strings.HasPrefix(line, "mask "):
			mask, _ = strconv.Atoi(strings.TrimPrefix(line, "mask "))
		default:
			g.masks[mask] = append(g.masks[mask], line)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return g
}

func rows(d [][]bool) []string {
	out := make([]string, len(d))
	for y, row := range d {
		var b strings.Builder
		for _, dark := range row {
			if dark {
				b.WriteByte('#')
			} else {
				b.WriteByte('.')
			}
		}
		out[y] = b.String()
	}
	return out
}

func compareRows(t *testing.T, label string, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: %d rows, want %d", label, len(got), len(want))
	}
	for y := range want {
		if got[y] != want[y] {
			t.Errorf("%s: row %d\n got %s\nwant %s", label, y, got[y], want[y])
		}
	}
}

func TestGoldenMatrices(t *testing.T) {
	for _, name := range []string{"v1.txt", "v2.txt", "v7.txt", "v10.txt"} {
		t.Run(name, func(t *testing.T) {
			g := readGolden(t, name)
			if len(g.masks) != 8 {
				t.Fatalf("%d masks in the file, want 8", len(g.masks))
			}
			wantSize := 17 + 4*g.version
			for mask := 0; mask < 8; mask++ {
				c, err := encodeMask(g.text, mask)
				if err != nil {
					t.Fatal(err)
				}
				if c.Size != wantSize {
					t.Fatalf("size %d, want %d (version %d)", c.Size, wantSize, g.version)
				}
				compareRows(t, "mask "+strconv.Itoa(mask), rows(c.Dark), g.masks[mask])
			}

			// Encode picks the reference matrix of the mask with the lowest penalty.
			c, err := Encode(g.text)
			if err != nil {
				t.Fatal(err)
			}
			best, bestScore := -1, 0
			for mask := 0; mask < 8; mask++ {
				m, _ := encodeMask(g.text, mask)
				if s := penalty(m.Dark); best < 0 || s < bestScore {
					best, bestScore = mask, s
				}
			}
			compareRows(t, "Encode", rows(c.Dark), g.masks[best])
			if c.Size != len(c.Dark) {
				t.Errorf("Size %d for %d rows", c.Size, len(c.Dark))
			}
		})
	}
}

// The worked example of Annex I: the data codewords of "01234567" at 1-M (numeric mode), the error
// correction codewords the standard gives for them, and the finished symbol with mask pattern 010.
func TestAnnexIExample(t *testing.T) {
	data := []byte{
		0b00010000, 0b00100000, 0b00001100, 0b01010110, 0b01100001, 0b10000000, 0b11101100, 0b00010001,
		0b11101100, 0b00010001, 0b11101100, 0b00010001, 0b11101100, 0b00010001, 0b11101100, 0b00010001,
	}
	wantEC := []byte{
		0b10100101, 0b00100100, 0b11010100, 0b11000001, 0b11101101,
		0b00110110, 0b11000111, 0b10000111, 0b00101100, 0b01010101,
	}
	words := codewords(1, data)
	if got := words[16:]; string(got) != string(wantEC) {
		t.Fatalf("error correction codewords %08b, want %08b", got, wantEC)
	}
	g := readGolden(t, "annex-i.txt")
	compareRows(t, "annex I", rows(build(1, words, 2)), g.masks[2])
}

func TestFormatAndVersionBits(t *testing.T) {
	// Annex C: level M, mask 101 gives 100000011001110; Annex D: version 7 gives 000111110010010100.
	if got := formatBits(5); got != 0b100000011001110 {
		t.Errorf("format bits %015b", got)
	}
	if got := versionBits(7); got != 0b000111110010010100 {
		t.Errorf("version bits %018b", got)
	}
}

func TestVersionChoiceAndCapacity(t *testing.T) {
	limits := []int{0, 14, 26, 42, 62, 84, 106, 122, 152, 180, 213}
	for v := 1; v <= 10; v++ {
		if got := capacity(v); got != limits[v] {
			t.Errorf("capacity of version %d is %d, want %d", v, got, limits[v])
		}
		for _, n := range []int{limits[v-1] + 1, limits[v]} {
			c, err := Encode(strings.Repeat("a", n))
			if err != nil {
				t.Fatalf("%d bytes: %v", n, err)
			}
			if c.Size != 17+4*v {
				t.Errorf("%d bytes: size %d, want version %d", n, c.Size, v)
			}
		}
	}
	c, err := Encode("")
	if err != nil || c.Size != 21 {
		t.Errorf("empty text: %v, %v", c, err)
	}
}

func TestTooLong(t *testing.T) {
	_, err := Encode(strings.Repeat("x", MaxBytes+1))
	if !errors.Is(err, ErrTooLong) {
		t.Fatalf("error %v, want ErrTooLong", err)
	}
	if !strings.Contains(err.Error(), "214 bytes") {
		t.Errorf("error %q does not say the length", err)
	}
	// Bytes count, not characters: 107 two-byte characters are 214 bytes.
	if _, err := Encode(strings.Repeat("é", 107)); !errors.Is(err, ErrTooLong) {
		t.Errorf("214 bytes of UTF-8: %v", err)
	}
}

func TestPenaltyRules(t *testing.T) {
	line := func(s string) []bool {
		out := make([]bool, len(s))
		for i := range s {
			out[i] = s[i] == '#'
		}
		return out
	}
	runs := []struct {
		s    string
		want int
	}{
		{"#.#.#.#", 0},
		{"#####.#", 3},
		{"#######", 5},
		{".....##.....", 6},
		{"####.####", 0},
	}
	for _, r := range runs {
		if got := runPenalty(line(r.s)); got != r.want {
			t.Errorf("runPenalty(%s) = %d, want %d", r.s, got, r.want)
		}
	}
	finders := []struct {
		s    string
		want int
	}{
		{"....#.###.#....", 80}, // light on both sides counts once for each side
		{"#.###.#", 80},         // the quiet zone counts as light
		{"#.###.#....#", 80},
		{"##.###.#.##", 0},
		{"#.###.#.#.###.#", 80},      // the quiet zone on the outer sides; one light module between
		{"##.#.###.#.#.###.#.##", 0}, // no side with four light modules
		{"#.###.#....#.###.#", 160},  // the four light modules count for both patterns
	}
	for _, f := range finders {
		if got := finderPenalty(line(f.s)); got != f.want {
			t.Errorf("finderPenalty(%s) = %d, want %d", f.s, got, f.want)
		}
	}

	// A 5×5 all light: runs of 5 in 5 rows and 5 columns (30), sixteen 2×2 blocks (48), 0% dark (100).
	d := grid(5)
	if got := penalty(d); got != 30+48+100 {
		t.Errorf("penalty of a light 5×5 = %d, want 178", got)
	}
	// A 5×5 checkerboard: no runs, no blocks, 13 of 25 dark is 52% (0).
	for y := range d {
		for x := range d[y] {
			d[y][x] = (x+y)%2 == 0
		}
	}
	if got := penalty(d); got != 0 {
		t.Errorf("penalty of a checkerboard = %d, want 0", got)
	}
}

func TestReedSolomon(t *testing.T) {
	// The generator of degree 7 (Annex A): a^0, a^87, a^229, a^146, a^149, a^238, a^102, a^21.
	want := []int{87, 229, 146, 149, 238, 102, 21}
	for i, g := range rsGenerator(7) {
		if int(gfLog[g]) != want[i] {
			t.Errorf("coefficient %d is a^%d, want a^%d", i+1, gfLog[g], want[i])
		}
	}
}
