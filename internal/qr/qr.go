// Package qr encodes text as a QR code (ISO/IEC 18004): byte mode, error correction level M,
// versions 1 to 10, with the mask of the lowest penalty of the eight. It draws the code for a
// terminal (half blocks) and for a page (SVG).
package qr

import (
	"errors"
	"fmt"
)

// MaxBytes is the most text a code of version 10 at level M holds in byte mode.
const MaxBytes = 213

// ErrTooLong is the error, wrapped, of Encode for text longer than MaxBytes.
var ErrTooLong = errors.New("qr: text too long")

// Code is a QR code's module matrix: Dark[y][x] for the row y and the column x, both 0 to Size-1,
// without the quiet zone.
type Code struct {
	Size int
	Dark [][]bool
}

// version holds what level M needs of a version: the alignment pattern centres and the blocks.
type version struct {
	align  []int
	ecLen  int   // error correction codewords per block
	blocks []int // data codewords of each block
}

// versions[v] for v 1 to 10 (ISO/IEC 18004 tables 9 and E.1, level M).
var versions = [...]version{
	{},
	{nil, 10, []int{16}},
	{[]int{6, 18}, 16, []int{28}},
	{[]int{6, 22}, 26, []int{44}},
	{[]int{6, 26}, 18, []int{32, 32}},
	{[]int{6, 30}, 24, []int{43, 43}},
	{[]int{6, 34}, 16, []int{27, 27, 27, 27}},
	{[]int{6, 22, 38}, 18, []int{31, 31, 31, 31}},
	{[]int{6, 24, 42}, 22, []int{38, 38, 39, 39}},
	{[]int{6, 26, 46}, 22, []int{36, 36, 36, 37, 37}},
	{[]int{6, 28, 50}, 26, []int{43, 43, 43, 43, 44}},
}

const maxVersion = len(versions) - 1

func (v version) dataLen() int {
	n := 0
	for _, b := range v.blocks {
		n += b
	}
	return n
}

// countBits is the length of byte mode's character count: 8 bits for versions 1 to 9, 16 from 10.
func countBits(v int) int {
	if v < 10 {
		return 8
	}
	return 16
}

// capacity is the bytes of text version v holds.
func capacity(v int) int {
	return (versions[v].dataLen()*8 - 4 - countBits(v)) / 8
}

// Encode returns the smallest QR code of versions 1 to 10 that holds text in byte mode at level M,
// with the mask of the lowest penalty. Text longer than MaxBytes is an error wrapping ErrTooLong.
func Encode(text string) (*Code, error) {
	ver, err := pickVersion(text)
	if err != nil {
		return nil, err
	}
	words := codewords(ver, dataCodewords(ver, []byte(text)))
	var best [][]bool
	bestScore := -1
	for mask := 0; mask < 8; mask++ {
		m := build(ver, words, mask)
		if s := penalty(m); bestScore < 0 || s < bestScore {
			best, bestScore = m, s
		}
	}
	return &Code{Size: len(best), Dark: best}, nil
}

// encodeMask is Encode with a given mask, for the tests.
func encodeMask(text string, mask int) (*Code, error) {
	ver, err := pickVersion(text)
	if err != nil {
		return nil, err
	}
	m := build(ver, codewords(ver, dataCodewords(ver, []byte(text))), mask)
	return &Code{Size: len(m), Dark: m}, nil
}

func pickVersion(text string) (int, error) {
	for v := 1; v <= maxVersion; v++ {
		if len(text) <= capacity(v) {
			return v, nil
		}
	}
	return 0, fmt.Errorf("%w: %d bytes, a QR code holds at most %d", ErrTooLong, len(text), MaxBytes)
}

// dataCodewords is the data bit stream of version v: mode, count, the bytes, the terminator and the
// padding, as codewords.
func dataCodewords(v int, data []byte) []byte {
	n := versions[v].dataLen()
	var bits []bool
	put := func(val, width int) {
		for i := width - 1; i >= 0; i-- {
			bits = append(bits, val>>i&1 == 1)
		}
	}
	put(0b0100, 4)
	put(len(data), countBits(v))
	for _, b := range data {
		put(int(b), 8)
	}
	for i := 0; i < 4 && len(bits) < n*8; i++ {
		bits = append(bits, false)
	}
	for len(bits)%8 != 0 {
		bits = append(bits, false)
	}
	out := make([]byte, 0, n)
	for i := 0; i < len(bits); i += 8 {
		var b byte
		for j := 0; j < 8; j++ {
			if bits[i+j] {
				b |= 0x80 >> j
			}
		}
		out = append(out, b)
	}
	for pad := byte(0xEC); len(out) < n; pad ^= 0xEC ^ 0x11 {
		out = append(out, pad)
	}
	return out
}

// codewords splits data into the blocks of version v, adds each block's error correction and
// interleaves them: the final sequence of codewords.
func codewords(v int, data []byte) []byte {
	info := versions[v]
	var blocks, ecs [][]byte
	maxLen := 0
	for _, n := range info.blocks {
		b := data[:n]
		data = data[n:]
		blocks = append(blocks, b)
		ecs = append(ecs, rsEncode(b, info.ecLen))
		maxLen = max(maxLen, n)
	}
	var out []byte
	for i := 0; i < maxLen; i++ {
		for _, b := range blocks {
			if i < len(b) {
				out = append(out, b[i])
			}
		}
	}
	for i := 0; i < info.ecLen; i++ {
		for _, e := range ecs {
			out = append(out, e[i])
		}
	}
	return out
}

// matrix is a code under construction: the modules and which of them are function patterns.
type matrix struct {
	size     int
	dark     [][]bool
	function [][]bool
}

func (m *matrix) set(x, y int, dark bool) {
	m.dark[y][x] = dark
	m.function[y][x] = true
}

// build draws the code of version v for the final codewords with the given mask.
func build(v int, words []byte, mask int) [][]bool {
	size := 17 + 4*v
	m := &matrix{size: size, dark: grid(size), function: grid(size)}
	m.drawFunctionPatterns(v)
	m.drawFormat(mask) // reserve the format areas before the data goes in
	m.drawData(words)
	m.applyMask(mask)
	m.drawFormat(mask)
	return m.dark
}

func grid(size int) [][]bool {
	g := make([][]bool, size)
	for i := range g {
		g[i] = make([]bool, size)
	}
	return g
}

func (m *matrix) drawFunctionPatterns(v int) {
	for i := 0; i < m.size; i++ {
		m.set(6, i, i%2 == 0)
		m.set(i, 6, i%2 == 0)
	}
	m.drawFinder(3, 3)
	m.drawFinder(m.size-4, 3)
	m.drawFinder(3, m.size-4)
	align := versions[v].align
	last := len(align) - 1
	for i, cx := range align {
		for j, cy := range align {
			if (i == 0 && j == 0) || (i == 0 && j == last) || (i == last && j == 0) {
				continue // the finder patterns' corners
			}
			m.drawAlignment(cx, cy)
		}
	}
	if v >= 7 {
		m.drawVersion(v)
	}
}

// drawFinder draws a finder pattern centred on (cx, cy) with its light separator.
func (m *matrix) drawFinder(cx, cy int) {
	for dy := -4; dy <= 4; dy++ {
		for dx := -4; dx <= 4; dx++ {
			x, y := cx+dx, cy+dy
			if x < 0 || y < 0 || x >= m.size || y >= m.size {
				continue
			}
			d := max(abs(dx), abs(dy))
			m.set(x, y, d != 2 && d != 4)
		}
	}
}

func (m *matrix) drawAlignment(cx, cy int) {
	for dy := -2; dy <= 2; dy++ {
		for dx := -2; dx <= 2; dx++ {
			m.set(cx+dx, cy+dy, max(abs(dx), abs(dy)) != 1)
		}
	}
}

// formatBits is the 15-bit format information of level M and the mask: BCH(15,5) and the 0x5412 mask.
func formatBits(mask int) int {
	data := 0b00<<3 | mask // level M is 00
	rem := data
	for i := 0; i < 10; i++ {
		rem = rem<<1 ^ (rem>>9)*0x537
	}
	return (data<<10 | rem) ^ 0x5412
}

func (m *matrix) drawFormat(mask int) {
	bits := formatBits(mask)
	bit := func(i int) bool { return bits>>i&1 == 1 }
	// Around the top left finder.
	for i := 0; i <= 5; i++ {
		m.set(8, i, bit(i))
	}
	m.set(8, 7, bit(6))
	m.set(8, 8, bit(7))
	m.set(7, 8, bit(8))
	for i := 9; i < 15; i++ {
		m.set(14-i, 8, bit(i))
	}
	// The second copy, by the other two finders.
	for i := 0; i < 8; i++ {
		m.set(m.size-1-i, 8, bit(i))
	}
	for i := 8; i < 15; i++ {
		m.set(8, m.size-15+i, bit(i))
	}
	m.set(8, m.size-8, true) // the dark module
}

// versionBits is the 18-bit version information: BCH(18,6).
func versionBits(v int) int {
	rem := v
	for i := 0; i < 12; i++ {
		rem = rem<<1 ^ (rem>>11)*0x1F25
	}
	return v<<12 | rem
}

func (m *matrix) drawVersion(v int) {
	bits := versionBits(v)
	for i := 0; i < 18; i++ {
		dark := bits>>i&1 == 1
		a, b := m.size-11+i%3, i/3
		m.set(a, b, dark)
		m.set(b, a, dark)
	}
}

// drawData places the codewords' bits, most significant first, in the zigzag of two-module columns
// from the bottom right, skipping the vertical timing pattern. The remainder bits stay light.
func (m *matrix) drawData(words []byte) {
	i := 0
	for right := m.size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		upward := (right+1)&2 == 0
		for vert := 0; vert < m.size; vert++ {
			y := vert
			if upward {
				y = m.size - 1 - vert
			}
			for j := 0; j < 2; j++ {
				x := right - j
				if m.function[y][x] {
					continue
				}
				if i < len(words)*8 {
					m.dark[y][x] = words[i/8]>>(7-i%8)&1 == 1
					i++
				}
			}
		}
	}
}

// maskFuncs[k](row, column) tells whether mask pattern k inverts a module.
var maskFuncs = [8]func(i, j int) bool{
	func(i, j int) bool { return (i+j)%2 == 0 },
	func(i, j int) bool { return i%2 == 0 },
	func(i, j int) bool { return j%3 == 0 },
	func(i, j int) bool { return (i+j)%3 == 0 },
	func(i, j int) bool { return (i/2+j/3)%2 == 0 },
	func(i, j int) bool { return i*j%2+i*j%3 == 0 },
	func(i, j int) bool { return (i*j%2+i*j%3)%2 == 0 },
	func(i, j int) bool { return ((i+j)%2+i*j%3)%2 == 0 },
}

func (m *matrix) applyMask(mask int) {
	f := maskFuncs[mask]
	for y := 0; y < m.size; y++ {
		for x := 0; x < m.size; x++ {
			if !m.function[y][x] && f(y, x) {
				m.dark[y][x] = !m.dark[y][x]
			}
		}
	}
}

// penalty scores a finished code by the four rules of ISO/IEC 18004 7.8.3.1: runs of five or more
// modules of one colour in a row or column (N1 = 3, plus 1 per module past five), 2×2 blocks of one
// colour (N2 = 3), the 1:1:3:1:1 finder-like pattern with four light modules on a side (N3 = 40,
// the quiet zone counting as light), and the dark share's distance from 50% in steps of 5% (N4 = 10).
func penalty(d [][]bool) int {
	size := len(d)
	score := 0
	line := make([]bool, size)
	for pass := 0; pass < 2; pass++ {
		for a := 0; a < size; a++ {
			for b := 0; b < size; b++ {
				if pass == 0 {
					line[b] = d[a][b]
				} else {
					line[b] = d[b][a]
				}
			}
			score += runPenalty(line) + finderPenalty(line)
		}
	}
	dark := 0
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			if d[y][x] {
				dark++
			}
			if x+1 < size && y+1 < size {
				c := d[y][x]
				if d[y][x+1] == c && d[y+1][x] == c && d[y+1][x+1] == c {
					score += 3
				}
			}
		}
	}
	total := size * size
	score += abs(dark*100-total*50) / (total * 5) * 10
	return score
}

func runPenalty(line []bool) int {
	score, run := 0, 1
	for i := 1; i <= len(line); i++ {
		if i < len(line) && line[i] == line[i-1] {
			run++
			continue
		}
		if run >= 5 {
			score += 3 + run - 5
		}
		run = 1
	}
	return score
}

var finderLike = [2][11]bool{
	{true, false, true, true, true, false, true, false, false, false, false},
	{false, false, false, false, true, false, true, true, true, false, true},
}

func finderPenalty(line []bool) int {
	at := func(i int) bool { return i >= 0 && i < len(line) && line[i] }
	score := 0
	for start := -4; start+11 <= len(line)+4; start++ {
		for _, p := range finderLike {
			match := true
			for k, want := range p {
				if at(start+k) != want {
					match = false
					break
				}
			}
			if match {
				score += 40
			}
		}
	}
	return score
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
