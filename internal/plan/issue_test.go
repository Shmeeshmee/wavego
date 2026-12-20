package plan

import (
	"reflect"
	"strings"
	"testing"
)

const issuePlan = "# prefix: iss1\n# title: Fix the thing\n# issue: 12\n1.1\t\tOne\t\n"

func TestIssueHeaderParsed(t *testing.T) {
	for _, v := range []string{"12", "#12", " 12 "} {
		data := []byte(strings.Replace(issuePlan, "# issue: 12", "# issue: "+v, 1))
		if _, err := Parse(data); err != nil {
			t.Errorf("%q: %v", v, err)
		}
		if n, err := IssueOf(data); err != nil || n != 12 {
			t.Errorf("%q: IssueOf %d %v", v, n, err)
		}
	}
	src := memSource{name: "issue-12", files: map[string][]byte{
		RunFile:     []byte(issuePlan),
		"README.md": []byte("\n# Make the export keep the column order.\n\nMore text.\n"),
	}}
	n, sum, err := Issue(src)
	if err != nil || n != 12 || sum != "Make the export keep the column order." {
		t.Errorf("Issue: %d %q %v", n, sum, err)
	}
	delete(src.files, "README.md")
	if n, sum, err := Issue(src); err != nil || n != 12 || sum != "" {
		t.Errorf("Issue without README: %d %q %v", n, sum, err)
	}
}

func TestIssueHeaderRefused(t *testing.T) {
	for _, v := range []string{"", "0", "-3", "twelve", "1.5", "12 13"} {
		data := []byte(strings.Replace(issuePlan, "# issue: 12", "# issue: "+v, 1))
		_, err := Parse(data)
		if err == nil || !strings.Contains(err.Error(), "line 3: issue:") {
			t.Errorf("Parse %q: %v", v, err)
		}
		if _, err := IssueOf(data); err == nil || !strings.Contains(err.Error(), "line 3: issue:") {
			t.Errorf("IssueOf %q: %v", v, err)
		}
		if _, _, err := Issue(memSource{files: map[string][]byte{RunFile: data}}); err == nil {
			t.Errorf("Issue %q: no error", v)
		}
	}
}

// TestNoIssueHeaderUnchanged: the header changes nothing else of the plan, and a plan without it, such as the
// sample plans, has issue 0 and no summary even when it has a README.md.
func TestNoIssueHeaderUnchanged(t *testing.T) {
	with, err := Parse([]byte(issuePlan))
	if err != nil {
		t.Fatal(err)
	}
	without, err := Parse([]byte(strings.Replace(issuePlan, "# issue: 12\n", "", 1)))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(with, without) {
		t.Errorf("the header changed the plan:\n%+v\n%+v", with, without)
	}
	src := memSource{files: map[string][]byte{RunFile: []byte(strings.Replace(issuePlan, "# issue: 12\n", "", 1)),
		"README.md": []byte("# A plan\n")}}
	if n, sum, err := Issue(src); n != 0 || sum != "" || err != nil {
		t.Errorf("no header: %d %q %v", n, sum, err)
	}
	demo := Dir(repoRoot(t) + "/testdata/plans/demo")
	if n, sum, err := Issue(demo); n != 0 || sum != "" || err != nil {
		t.Errorf("demo plan: %d %q %v", n, sum, err)
	}
}
