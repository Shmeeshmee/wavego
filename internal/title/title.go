// Package title makes the titles of runs, plans and flows: what a person would call them. Its functions are
// pure. The project is never inside a title: the page draws it before it (v2.28 INTERFACES §3).
package title

import (
	"cmp"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// maxLen is how many characters a title may have, the "…" of a cut one included.
const maxLen = 80

// storePrefix is what a run's plan carries when it came from the plan store.
const storePrefix = "store:"

// version is a version at the start of a title: "v2", "v2.27", "2.27.1".
var version = regexp.MustCompile(`^(?:[vV][0-9]+(?:\.[0-9]+)*|[0-9]+(?:\.[0-9]+)+)`)

// Plan is what a stored plan or a plan run is about: planTitle without a leading project name, version or plan
// name and without the parentheses at its end. A title with nothing else in it gives the plan's name; name may
// be a stored plan's name, with or without "store:", or a plan folder. The result is empty only when there is
// no name either.
func Plan(project, name, planTitle string) string {
	name = planName(name)
	s := dropParens(clean(planTitle))
	for {
		rest, ok := dropLead(s, project, name)
		if !ok {
			break
		}
		s = rest
	}
	if s == "" {
		return cut(name)
	}
	return cut(capital(s))
}

// planName is the name of a plan as a run or the store gives it: without "store:" and the folders above it.
func planName(name string) string {
	name = strings.TrimRight(strings.TrimPrefix(clean(name), storePrefix), "/")
	return name[strings.LastIndex(name, "/")+1:]
}

// clean makes s one line of valid text with single spaces.
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	return strings.Join(strings.Fields(s), " ")
}

// dropParens drops every parenthesis at the end of s, except one that is all of it.
func dropParens(s string) string {
	for strings.HasSuffix(s, ")") {
		depth, open := 0, -1
		for i := len(s) - 1; i >= 0 && open < 0; i-- {
			switch s[i] {
			case ')':
				depth++
			case '(':
				if depth--; depth == 0 {
					open = i
				}
			}
		}
		if open <= 0 {
			break
		}
		s = strings.TrimSpace(s[:open])
	}
	return s
}

// dropLead drops one leading project name, plan name or version from s, with the colon or dash after it. The
// plan's name goes only when a colon or a dash follows it, or nothing: in "Recipes for a rainy day" it is
// a word of the sentence.
func dropLead(s, project, name string) (string, bool) {
	project = clean(project)
	for _, lead := range []string{project, name, version.FindString(s)} {
		if lead == "" || len(s) < len(lead) || !strings.EqualFold(s[:len(lead)], lead) {
			continue
		}
		rest := s[len(lead):]
		if rest != "" && rest[0] != ' ' && rest[0] != ':' {
			continue // only the start of a longer word
		}
		rest = strings.TrimSpace(rest)
		ended := rest == ""
		for _, sep := range []string{":", "- ", "– ", "— "} {
			if after, ok := strings.CutPrefix(rest, sep); ok {
				rest, ended = strings.TrimSpace(after), true
				break
			}
		}
		if !ended && strings.EqualFold(lead, name) && !strings.EqualFold(lead, project) {
			continue
		}
		return rest, true
	}
	return s, false
}

func capital(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[n:]
}

// cut shortens s to maxLen characters, on a word, with "…".
func cut(s string) string {
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	head := string(r[:maxLen-1])
	if r[maxLen-1] != ' ' {
		if i := strings.LastIndexByte(head, ' '); i > 0 {
			head = head[:i]
		}
	}
	return strings.TrimRight(head, " ,;:-–—") + "…"
}

// Land is the title of a run that lands pull requests.
func Land(prs []int) string {
	switch n := len(prs); {
	case n == 0:
		return "Landed pull requests"
	case n == 1:
		return "Landed pull request #" + strconv.Itoa(prs[0])
	case n > 4:
		return fmt.Sprintf("Landed %d pull requests", n)
	}
	names := make([]string, len(prs))
	for i, pr := range prs {
		names[i] = "#" + strconv.Itoa(pr)
	}
	return "Landed pull requests " + strings.Join(names, ", ")
}

// Test is the title of a test run: the areas it tested and where ("local", "staging", or empty).
func Test(areas []string, where string) string {
	var s string
	switch n := len(areas); {
	case n == 0:
		s = "Test run"
	case n == 1:
		s = "Tested " + clean(areas[0])
	case n > 3:
		s = fmt.Sprintf("Tested %d areas", n)
	default:
		s = "Tested " + clean(strings.Join(areas[:n-1], ", ")) + " and " + clean(areas[n-1])
	}
	if where != "" {
		s += ", " + where
	}
	return s
}

// Flow is the title of a flow and the small print under it; plans are the titles of its plans, in order. A
// name the owner gave is the title and the plans are the small print. Without one (the name is then the date
// and time of the id) the plans are the title.
func Flow(id, name string, plans []string) (main, sub string) {
	name = clean(name)
	if name != "" && name != strings.TrimPrefix(id, "flow-") && name != id {
		return name, strings.Join(plans, ", ")
	}
	if len(plans) == 0 {
		return id, ""
	}
	all := strings.Join(plans, ", ")
	if utf8.RuneCountInString(all) <= maxLen {
		return all, ""
	}
	for n := len(plans) - 1; n > 0; n-- {
		s := fmt.Sprintf("%s and %d more", strings.Join(plans[:n], ", "), len(plans)-n)
		if n == 1 || utf8.RuneCountInString(s) <= maxLen {
			return s, ""
		}
	}
	return cut(all), ""
}

// Natural reports whether a sorts before b: numbers inside the names compare as numbers (v2.2 before v2.10)
// and letters without their case.
func Natural(a, b string) bool {
	x, y := strings.ToLower(a), strings.ToLower(b)
	for x != "" && y != "" {
		nx, ny := digits(x), digits(y)
		if nx > 0 && ny > 0 {
			p, q := strings.TrimLeft(x[:nx], "0"), strings.TrimLeft(y[:ny], "0")
			if c := cmp.Or(cmp.Compare(len(p), len(q)), cmp.Compare(p, q)); c != 0 {
				return c < 0
			}
			x, y = x[nx:], y[ny:]
			continue
		}
		if x[0] != y[0] {
			return x[0] < y[0]
		}
		x, y = x[1:], y[1:]
	}
	if len(x) != len(y) {
		return x == ""
	}
	return a < b
}

// digits is how many ASCII digits s starts with.
func digits(s string) int {
	n := 0
	for n < len(s) && s[n] >= '0' && s[n] <= '9' {
		n++
	}
	return n
}
