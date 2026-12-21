package prsize_test

import (
	"fmt"
	"testing"

	. "github.com/Shmeeshmee/wavego/internal/prsize"
)

// shape writes parts as "1+2:450 3:1100! 4:450": batch numbers, lines, ! for a batch over the limit.
func shape(parts []Part) string {
	s := ""
	for i, p := range parts {
		if i > 0 {
			s += " "
		}
		for j, b := range p.Batches {
			if j > 0 {
				s += "+"
			}
			s += fmt.Sprint(b.N)
		}
		s += fmt.Sprintf(":%d", p.Lines)
		if p.Over {
			s += "!"
		}
	}
	return s
}

func batches(lines ...int) []Batch {
	var out []Batch
	for i, l := range lines {
		out = append(out, Batch{N: i + 1, Commit: fmt.Sprintf("c%d", i+1), Lines: l})
	}
	return out
}

func TestSplit(t *testing.T) {
	for _, c := range []struct {
		lines []int
		max   int
		want  string
	}{
		// 2,000 real lines over four batches (the other 1,000 are tests) at a limit of 500.
		{[]int{250, 200, 1100, 450}, 500, "1+2:450 3:1100! 4:450"},
		{[]int{100, 100, 100}, 500, "1+2+3:300"},
		{[]int{500, 1, 499}, 500, "1:500 2+3:500"},
		{[]int{600}, 500, "1:600!"},
		{[]int{0, 700, 0}, 500, "1:0 2:700! 3:0"},
		{[]int{300, 300}, 0, "1+2:600"},
		{nil, 500, ""},
	} {
		if got := shape(Split(batches(c.lines...), c.max)); got != c.want {
			t.Errorf("Split(%v, %d) = %q, want %q", c.lines, c.max, got, c.want)
		}
	}
}

func TestSplitKeepsCommitsAndPackages(t *testing.T) {
	in := []Batch{{N: 1, Commit: "a", Lines: 10, Packages: []string{"1.1", "1.2"}}, {N: 2, Commit: "b", Lines: 20, Packages: []string{"2.1"}}}
	p := Split(in, 100)
	if len(p) != 1 || p[0].Batches[1].Commit != "b" || p[0].Batches[0].Packages[1] != "1.2" {
		t.Errorf("parts %+v", p)
	}
}
