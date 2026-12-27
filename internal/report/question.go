package report

import (
	"regexp"
	"strings"
)

// ParseQuestion reads STATUS: question, QUESTION: (numbered lines until the next field) and DEFAULT: of a
// package report (v2.12 SPEC Q2). ok is false when the report does not ask: its STATUS is not question, or it
// has no QUESTION: field with at least one line. def is "" when DEFAULT: is missing.
func ParseQuestion(report string) (questions []string, def string, ok bool) {
	fields := reportFields(report)
	status, found := fields.first("STATUS")
	if !found || strings.ToLower(strings.Trim(strings.Join(status, " "), "`_ .")) != "question" {
		return nil, "", false
	}
	lines, _ := fields.first("QUESTION")
	questions = reportItems(lines, true)
	if len(questions) == 0 {
		return nil, "", false
	}
	d, _ := fields.first("DEFAULT")
	return questions, strings.Join(strings.Fields(strings.Join(d, " ")), " "), true
}

// Defaults returns the items under QUESTIONS FOR A PERSON (one per line or per "- " bullet; none: nil)
// (v2.12 SPEC Q6).
func Defaults(report string) []string {
	lines, _ := reportFields(report).first("QUESTIONS FOR A PERSON")
	return reportItems(lines, false)
}

// field is one field of a report: its upper-case key and its lines, the value on the key's own line first
// (when not empty), trimmed, blank lines left out.
type field struct {
	key   string
	lines []string
}

type fieldList []field

// first returns the lines of the first field with this key.
func (fs fieldList) first(key string) ([]string, bool) {
	for _, f := range fs {
		if f.key == key {
			return f.lines, true
		}
	}
	return nil, false
}

// fieldKeyRe is a field line once list, heading and bold marks are removed: an upper-case name and a colon
// ("STOP REASON:"), or one of the lower-case notes of the template.
var fieldKeyRe = regexp.MustCompile(`^([A-Z][A-Z ]*[A-Z]|integration|wiring):`)

// templateKeys are the fields of the report templates, read even behind a list or heading mark.
var templateKeys = map[string]bool{"PACKAGE": true, "BATCH": true, "STATUS": true, "COMMIT": true, "BUILT": true,
	"CHECKS": true, "READINGS": true, "INTEGRATION": true, "WIRING": true, "DEFERRED": true, "QUESTION": true,
	"DEFAULT": true, "QUESTIONS FOR A PERSON": true, "STOP REASON": true, "STOPPED FOR": true}

// reportFields splits a report into its fields, code fence lines skipped.
func reportFields(report string) fieldList {
	var out fieldList
	for _, line := range strings.Split(strings.ReplaceAll(report, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(line)
		if t == "" || isFence(t) {
			continue
		}
		bare := strings.ReplaceAll(strings.TrimLeft(t, "-*#> \t"), "**", "")
		m := fieldKeyRe.FindStringSubmatch(bare)
		if m != nil && bare != strings.ReplaceAll(t, "**", "") && !templateKeys[strings.ToUpper(m[1])] {
			m = nil // a bullet such as "- API: rename it?" is an item, not a field
		}
		if m != nil {
			f := field{key: strings.ToUpper(m[1])}
			if v := strings.TrimSpace(bare[len(m[0]):]); v != "" {
				f.lines = append(f.lines, v)
			}
			out = append(out, f)
			continue
		}
		if len(out) > 0 {
			out[len(out)-1].lines = append(out[len(out)-1].lines, t)
		}
	}
	return out
}

func isFence(t string) bool { return strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") }

// itemRe is the mark that starts an item: a "- " or "* " bullet, or a number ("1." "2)").
var itemRe = regexp.MustCompile(`^(?:[-*]\s+|\d+[.)]\s*)`)

// reportItems splits a field's lines into items. With any marked line (bullet or number), each mark starts an item
// and unmarked lines continue the item before them; without one, each line is an item (or, with joinPlain,
// all the lines are one item). Items that say none are left out.
func reportItems(lines []string, joinPlain bool) []string {
	marked := false
	for _, l := range lines {
		if itemRe.MatchString(l) {
			marked = true
			break
		}
	}
	var out []string
	add := func(s string) { out = append(out, s) }
	for i, l := range lines {
		loc := itemRe.FindStringIndex(l)
		switch {
		case loc != nil:
			add(strings.TrimSpace(l[loc[1]:]))
		case len(out) > 0 && (marked || joinPlain):
			out[len(out)-1] += " " + l
		case i == 0 || !marked:
			add(l)
		}
	}
	kept := out[:0]
	for _, s := range out {
		s = strings.Join(strings.Fields(s), " ")
		switch strings.ToLower(strings.Trim(s, " .-()<>")) {
		case "", "none", "no", "n/a":
			continue
		}
		kept = append(kept, s)
	}
	if len(kept) == 0 {
		return nil
	}
	return kept
}
