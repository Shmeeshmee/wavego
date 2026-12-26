package title

import (
	"sort"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestPlan(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("word ", 30)
	for _, c := range []struct{ project, name, in, want string }{
		{"wavego", "v2.27", "wavego v2.27: a merge method per repository (land.merge_by_repo)", "A merge method per repository"},
		{"example-app", "v3", "a list of items (#27)", "A list of items"},
		{"example-app", "v3", "Example-App V3 - due dates (new) (#27)", "Due dates"},
		{"example-app", "due-dates", "due-dates: remind people", "Remind people"},
		{"example-app", "v3", "v3.1.2 fixes (a (nested) one)", "Fixes"},
		{"app", "x", "Apple pie", "Apple pie"},
		{"app", "x", "app-store badges", "App-store badges"},
		{"app", "x", "2 fixes for v2.1", "2 fixes for v2.1"},
		{"app", "x", "(draft)", "(draft)"},
		{"app", "x", "lists (old) and items", "Lists (old) and items"},
		{"app", "x", "unbalanced)", "Unbalanced)"},
		{"example-app", "v3", "", "v3"},
		{"example-app", "store:v3", "  \n", "v3"},
		{"example-app", "docs/due-dates/", "", "due-dates"},
		{"example-app", "v3", "example-app v3:", "v3"},
		{"example-app", "v3", "v2.27", "v3"},
		{"", "", "", ""},
		{"", "", "two\nlines\tand \x00 more", "Two lines and more"},
		{"app", "x", "širina stranice (čćž)", "Širina stranice"},
		{"app", "x", "bad \xff bytes", "Bad bytes"},
		{"app", "x", long, "Word" + strings.Repeat(" word", 15) + "…"},
		{"app", "x", strings.Repeat("ž", 100), "Ž" + strings.Repeat("ž", 78) + "…"},
	} {
		got := Plan(c.project, c.name, c.in)
		if got != c.want {
			t.Errorf("Plan(%q, %q, %q) = %q, want %q", c.project, c.name, c.in, got, c.want)
		}
		if n := utf8.RuneCountInString(got); n > 80 || !utf8.ValidString(got) {
			t.Errorf("Plan(%q) has %d characters: %q", c.in, n, got)
		}
	}
}

// The plan's name at the start of a title goes only when a colon or a dash follows it; else it is a word of the
// sentence.
func TestPlanNameInSentence(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ project, name, in, want string }{
		{"example-app", "recipes", "Recipes for a rainy day: soups", "Recipes for a rainy day: soups"},
		{"example-app", "store:recipes", "example-app: recipes for a rainy day", "Recipes for a rainy day"},
		{"example-app", "docs/reminders", "Reminders by mail", "Reminders by mail"},
		{"example-app", "v3", "V3 of the import", "V3 of the import"},
		{"example-app", "recipes", "recipes: add soups", "Add soups"},
		{"example-app", "recipes", "Recipes : add soups", "Add soups"},
		{"example-app", "recipes", "Recipes - add soups", "Add soups"},
		{"example-app", "recipes", "recipes – add soups", "Add soups"},
		{"example-app", "recipes", "recipes — add soups", "Add soups"},
		{"example-app", "recipes", "example-app v3 recipes: soups", "Soups"},
		{"example-app", "recipes", "Recipes", "recipes"},
	} {
		if got := Plan(c.project, c.name, c.in); got != c.want {
			t.Errorf("Plan(%q, %q, %q) = %q, want %q", c.project, c.name, c.in, got, c.want)
		}
	}
}

func TestLandAndTest(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ got, want string }{
		{Land(nil), "Landed pull requests"},
		{Land([]int{27}), "Landed pull request #27"},
		{Land([]int{24, 25}), "Landed pull requests #24, #25"},
		{Land([]int{1, 2, 3, 4}), "Landed pull requests #1, #2, #3, #4"},
		{Land([]int{1, 2, 3, 4, 5, 6, 7}), "Landed 7 pull requests"},
		{Test([]string{"read-api", "write-api"}, "local"), "Tested read-api and write-api, local"},
		{Test([]string{"a"}, "staging"), "Tested a, staging"},
		{Test([]string{"a", "b", "c"}, ""), "Tested a, b and c"},
		{Test([]string{"a", "b", "c", "d", "e"}, "local"), "Tested 5 areas, local"},
		{Test(nil, "local"), "Test run, local"},
	} {
		if c.got != c.want {
			t.Errorf("%q, want %q", c.got, c.want)
		}
	}
}

func TestFlow(t *testing.T) {
	t.Parallel()
	const id = "flow-20261223-101500"
	forty := strings.Repeat("x", 40)
	for _, c := range []struct {
		name      string
		plans     []string
		main, sub string
	}{
		{"december", []string{"Lists", "Due dates"}, "december", "Lists, Due dates"},
		{"20261223-101500", []string{"Lists", "Due dates"}, "Lists, Due dates", ""},
		{"", []string{"Lists"}, "Lists", ""},
		{"20250101-000000", []string{"Lists"}, "20250101-000000", "Lists"},
		{"20261223-101500", nil, id, ""},
		{"", []string{forty, "Lists", forty, "a", "b", "c"}, forty + ", Lists and 4 more", ""},
		{"", []string{strings.Repeat("y", 79), "Lists"}, strings.Repeat("y", 79) + " and 1 more", ""},
	} {
		if main, sub := Flow(id, c.name, c.plans); main != c.main || sub != c.sub {
			t.Errorf("Flow(%q, %v) = %q, %q; want %q, %q", c.name, c.plans, main, sub, c.main, c.sub)
		}
	}
}

func TestNatural(t *testing.T) {
	t.Parallel()
	want := []string{"", "2", "10", "a", "a1", "a01b", "a1c", "B", "v2", "v2.2", "v2.10", "v2.10a", "v99999999999999999999999", "v100000000000000000000000"}
	got := make([]string, len(want))
	for i := range want {
		got[i] = want[len(want)-1-i]
	}
	sort.Slice(got, func(i, j int) bool { return Natural(got[i], got[j]) })
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("got %q\nwant %q", got, want)
	}
	for _, a := range want {
		for _, b := range want {
			if Natural(a, b) && Natural(b, a) || a != b && !Natural(a, b) && !Natural(b, a) || a == b && Natural(a, b) {
				t.Errorf("no order between %q and %q", a, b)
			}
		}
	}
}
