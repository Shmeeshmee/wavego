package plan

import (
	"reflect"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// TestTypeColumn: the type column and "# type:" header are read, a row's type wins over the header, an empty
// or "-" cell takes the header, and without a header it is none.
func TestTypeColumn(t *testing.T) {
	p, err := Parse([]byte("# prefix: demo\n# type: Feature\n# package\ttitle\ttype\tmodel\n" +
		"1.1\tContracts\tcontracts\t-\n1.2\tThe page\t\t-\n1.3\tDocs\t-\tclaude-sonnet-5-5\n1.4\tShort row\n"))
	if err != nil {
		t.Fatal(err)
	}
	if p.DefaultType != "feature" {
		t.Fatalf("header: %q", p.DefaultType)
	}
	var got []string
	for _, pk := range p.Packages {
		got = append(got, pk.Type+"|"+TypeOf(p, pk.ID))
	}
	if want := []string{"contracts|contracts", "|feature", "|feature", "|feature"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("types %v, want %v", got, want)
	}
	if TypeOf(p, core.IntegrationPkg(1)) != "" || TypeOf(nil, "1.1") != "" {
		t.Fatal("an integration session or no plan has a type")
	}

	p, err = Parse([]byte("# prefix: demo\n# package\ttitle\ttype\n1.1\tA\tdocs\n1.2\tB\t\n"))
	if err != nil {
		t.Fatal(err)
	}
	if p.DefaultType != "" || TypeOf(p, "1.1") != "docs" || TypeOf(p, "1.2") != "" {
		t.Fatalf("without a header: %q %q %q", p.DefaultType, TypeOf(p, "1.1"), TypeOf(p, "1.2"))
	}
	p, err = Parse([]byte("# prefix: demo\n# type: -\n1.1\t-\tA\n"))
	if err != nil || p.DefaultType != "" {
		t.Fatalf("header \"-\": %q %v", p.DefaultType, err)
	}
}

// TestTypeColumnAbsent: a plan without the column or header reads as before, with no type anywhere.
func TestTypeColumnAbsent(t *testing.T) {
	text := "# prefix: demo\n# model: claude-opus-5-5\n# package\ttickets\ttitle\thold\tmodel\n1.1\t-\tA\t\t-\n1.2\tT-1\tB\thold\tclaude-sonnet-5-5\n"
	p, err := Parse([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	want := []core.Package{{ID: "1.1", Title: "A"}, {ID: "1.2", Tickets: []string{"T-1"}, Title: "B", Hold: true,
		Settings: core.Settings{Model: "claude-sonnet-5-5"}}}
	if p.DefaultType != "" || !reflect.DeepEqual(p.Packages, want) {
		t.Fatalf("%q %+v", p.DefaultType, p.Packages)
	}
}
