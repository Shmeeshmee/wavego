package plan

import (
	"slices"
	"strings"
	"testing"
)

// TestTurnsColumn: the turns column and "# turns:" header are read; an empty, "-" or 0 cell is unset; a value
// that is not a whole number of turns is refused with its line (v2.20 SPEC B1).
func TestTurnsColumn(t *testing.T) {
	p, err := Parse([]byte("# prefix: demo\n# turns: 45\n# package\ttitle\tturns\n" +
		"1.1\tContracts\t30\n1.2\tThe page\t\n1.3\tDocs\t-\n1.4\tZero\t0\n1.5\tShort row\n"))
	if err != nil {
		t.Fatal(err)
	}
	if p.DefaultTurns != 45 {
		t.Fatalf("header: %d", p.DefaultTurns)
	}
	var got []int
	for _, pk := range p.Packages {
		got = append(got, pk.Turns)
	}
	if want := []int{30, 0, 0, 0, 0}; !slices.Equal(got, want) {
		t.Fatalf("turns %v, want %v", got, want)
	}

	p, err = Parse([]byte("# prefix: demo\n1.1\t-\tA\n"))
	if err != nil || p.DefaultTurns != 0 || p.Packages[0].Turns != 0 {
		t.Fatalf("without column or header: %v %+v", err, p)
	}
	p, err = Parse([]byte("# prefix: demo\n# turns: -\n1.1\t-\tA\n"))
	if err != nil || p.DefaultTurns != 0 {
		t.Fatalf("header -: %v %+v", err, p)
	}

	for text, want := range map[string]string{
		"# prefix: demo\n# turns: many\n1.1\t-\tA\n":               "line 2: turns: \"many\" is not a number of turns",
		"# prefix: demo\n# turns: -3\n1.1\t-\tA\n":                 "line 2: turns:",
		"# prefix: demo\n# package\ttitle\tturns\n1.1\tA\t2.5\n":   "line 3: turns column: \"2.5\" is not a number of turns",
		"# prefix: demo\n# package\ttitle\tturns\n1.1\tA\tforty\n": "line 3: turns column",
	} {
		if _, err := Parse([]byte(text)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v; want %q", text, err, want)
		}
	}
}
