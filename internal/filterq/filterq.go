// Package filterq reads and writes the filter language of the Overview (SPEC §2): terms such as
// `project:example-app model:opus -status:failed` and the range of a request.
package filterq

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// Problem is one term of a filter that could not be applied, with why.
type Problem struct{ Term, Message string }

// keys is every key of the language, in the order Format writes them.
var keys = []string{"project", "plan", "model", "effort", "status", "kind", "pkg", "type", "class", "pr", "outcome"}

// allowed holds the values a closed key accepts; keys not listed take any value.
var allowed = map[string][]string{
	"status":  {"finished", "stopped", "interrupted", "cancelled", "running"},
	"kind":    {"plan", "land", "integration"},
	"class":   {"bare", "stack", "svc"},
	"pr":      {"merged", "open", "none"},
	"outcome": {"resumed", "pressure", "uncapped", "ratelimited"},
}

// field gives the slice of the filter that holds the plain (not negated) values of a key.
func field(f *core.RunFilter, key string) *[]string {
	switch key {
	case "project":
		return &f.Projects
	case "plan":
		return &f.Plans
	case "model":
		return &f.Models
	case "effort":
		return &f.Efforts
	case "status":
		return &f.Statuses
	case "kind":
		return &f.Kinds
	case "pkg":
		return &f.Packages
	case "type":
		return &f.Types
	case "class":
		return &f.Classes
	case "pr":
		return &f.PR
	case "outcome":
		return &f.Outcomes
	}
	return nil
}

func known(key string) bool { return field(&core.RunFilter{}, key) != nil }

// term is one space-separated term of a query, as written and as read.
type term struct {
	raw    string   // the term as written
	neg    bool     // a leading "-"
	key    string   // "" for free text
	values []string // free text has exactly one
}

// split cuts a query into terms at spaces outside double quotes.
func split(q string) []string {
	var out []string
	var b strings.Builder
	inQ, esc, any := false, false, false
	for _, r := range q {
		switch {
		case esc:
			esc = false
		case inQ && r == '\\':
			esc = true
		case r == '"':
			inQ = !inQ
		case !inQ && (r == ' ' || r == '\t' || r == '\n' || r == '\r'):
			if any {
				out = append(out, b.String())
				b.Reset()
				any = false
			}
			continue
		}
		b.WriteRune(r)
		any = true
	}
	if any {
		out = append(out, b.String())
	}
	return out
}

// unquote removes double quotes and their escapes and cuts at commas outside quotes when commas is set.
func unquote(s string, commas bool) []string {
	var out []string
	var b strings.Builder
	inQ, esc := false, false
	for _, r := range s {
		switch {
		case esc:
			b.WriteRune(r)
			esc = false
		case inQ && r == '\\':
			esc = true
		case r == '"':
			inQ = !inQ
		case commas && !inQ && r == ',':
			out = append(out, b.String())
			b.Reset()
		default:
			b.WriteRune(r)
		}
	}
	return append(out, b.String())
}

// read makes a term of one raw term. A key is the part before the first ":" outside quotes.
func read(raw string) term {
	t := term{raw: raw}
	s := raw
	if strings.HasPrefix(s, "-") {
		t.neg, s = true, s[1:]
	}
	if i := strings.IndexAny(s, ":\""); i > 0 && s[i] == ':' {
		t.key = strings.ToLower(s[:i])
		t.values = unquote(s[i+1:], true)
		return t
	}
	t.values = unquote(s, false)
	return t
}

// Parse reads the filter language of SPEC §2. Unknown keys and values become Problems; the rest applies.
func Parse(q string) (core.RunFilter, []Problem) {
	var f core.RunFilter
	var probs []Problem
	for _, raw := range split(q) {
		t := read(raw)
		if t.key == "" {
			if t.neg {
				probs = append(probs, Problem{raw, "free text cannot be negated; put it in quotes to search for the dash"})
				continue
			}
			if t.values[0] != "" {
				f.Text = append(f.Text, t.values[0])
			}
			continue
		}
		if !known(t.key) {
			probs = append(probs, Problem{raw, fmt.Sprintf("%q is not a filter key; the keys are %s", t.key, strings.Join(keys, ", "))})
			continue
		}
		var vals []string
		for _, v := range t.values {
			v = strings.TrimSpace(v)
			if v == "" {
				continue
			}
			if ok := allowed[t.key]; ok != nil {
				lv := strings.ToLower(v)
				if !contains(ok, lv) {
					probs = append(probs, Problem{raw, fmt.Sprintf("%q is not a %s; it can be %s", v, t.key, strings.Join(ok, ", "))})
					continue
				}
				v = lv
			}
			vals = append(vals, v)
		}
		if len(vals) == 0 {
			if len(t.values) == 1 && strings.TrimSpace(t.values[0]) == "" {
				probs = append(probs, Problem{raw, fmt.Sprintf("%s: needs a value", t.key)})
			}
			continue
		}
		switch {
		case !t.neg:
			p := field(&f, t.key)
			*p = append(*p, vals...)
		case t.key == "project":
			f.NotProjects = append(f.NotProjects, vals...)
		default:
			if f.Not == nil {
				f.Not = map[string][]string{}
			}
			f.Not[t.key] = append(f.Not[t.key], vals...)
		}
	}
	return f, probs
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// quote writes a value so that Parse reads it back whole. Text also needs quotes for a ":" or a leading "-".
func quote(v string, text bool) string {
	plain := v != "" && !strings.ContainsAny(v, " \t\n\r,\"\\")
	if text {
		plain = plain && !strings.Contains(v, ":") && !strings.HasPrefix(v, "-")
	}
	if plain {
		return v
	}
	v = strings.ReplaceAll(v, `\`, `\\`)
	return `"` + strings.ReplaceAll(v, `"`, `\"`) + `"`
}

func formatTerm(neg bool, key string, vals []string) string {
	q := make([]string, len(vals))
	for i, v := range vals {
		q[i] = quote(v, false)
	}
	s := key + ":" + strings.Join(q, ",")
	if neg {
		s = "-" + s
	}
	return s
}

// Format writes a filter back in a stable order, so that Parse(Format(f)) gives f.
// The order is: each key with its values, then its negation, in the order of SPEC §2; free text last.
func Format(f core.RunFilter) string {
	var terms []string
	for _, k := range keys {
		if vals := *field(&f, k); len(vals) > 0 {
			terms = append(terms, formatTerm(false, k, vals))
		}
		neg := f.Not[k]
		if k == "project" {
			neg = f.NotProjects
		}
		if len(neg) > 0 {
			terms = append(terms, formatTerm(true, k, neg))
		}
	}
	for _, t := range f.Text {
		if t != "" {
			terms = append(terms, quote(t, true))
		}
	}
	return strings.Join(terms, " ")
}

// Toggle adds the term when it is absent and removes it when present; used for links.
// A value present with the other sign is removed and the term added with the asked sign. An empty key
// toggles a free word. Other terms keep their words.
func Toggle(q, key, value string, negate bool) string {
	key = strings.ToLower(key)
	same := func(v string) bool {
		if key == "" || allowed[key] == nil {
			return v == value
		}
		return strings.EqualFold(v, value)
	}
	var out []string
	found := false
	for _, raw := range split(q) {
		t := read(raw)
		if t.key != key || !containsFn(t.values, same) {
			out = append(out, raw)
			continue
		}
		if t.neg == negate {
			found = true
		}
		if key == "" {
			continue
		}
		var rest []string
		for _, v := range t.values {
			if !same(v) {
				rest = append(rest, v)
			}
		}
		if len(rest) > 0 {
			out = append(out, formatTerm(t.neg, key, rest))
		}
	}
	if !found {
		if key == "" {
			out = append(out, quote(value, true))
		} else {
			out = append(out, formatTerm(negate, key, []string{value}))
		}
	}
	return strings.Join(out, " ")
}

func containsFn(list []string, fn func(string) bool) bool {
	for _, x := range list {
		if fn(x) {
			return true
		}
	}
	return false
}

// maxBuckets is the most buckets bucket=auto gives for a bounded range.
const maxBuckets = 62

var presets = map[string]func(now time.Time) time.Time{
	"24h": func(n time.Time) time.Time { return n.Add(-24 * time.Hour) },
	"7d":  func(n time.Time) time.Time { return n.AddDate(0, 0, -7) },
	"30d": func(n time.Time) time.Time { return n.AddDate(0, 0, -30) },
	"90d": func(n time.Time) time.Time { return n.AddDate(0, 0, -90) },
	"all": func(time.Time) time.Time { return time.Time{} },
}

// Range resolves range=, from=, to= and bucket= of a request into times and a bucket size.
//
// from= and to= win over range=; each is a date (2006-01-02, the whole day in loc), a time without a zone
// (2006-01-02T15:04, in loc) or an RFC 3339 time. A missing from= reaches back to the first run (zero start),
// a missing to= is now. Days and weeks follow the calendar of loc, so a range across a daylight-saving
// change keeps whole days. The end is exclusive. "all" gives a zero start. bucket=auto picks the finest of
// hour, day and week that gives at most maxBuckets buckets; when even weeks are more (a custom range over
// about 14 months, or "all") it gives week.
func Range(now time.Time, loc *time.Location, rng, from, to, bucket string) (start, end time.Time, size string, err error) {
	if loc == nil {
		loc = time.Local
	}
	now = now.In(loc)
	if from != "" || to != "" {
		end = now
		if from != "" {
			if start, err = parseTime(from, loc, false); err != nil {
				return time.Time{}, time.Time{}, "", fmt.Errorf("from: %w", err)
			}
		}
		if to != "" {
			if end, err = parseTime(to, loc, true); err != nil {
				return time.Time{}, time.Time{}, "", fmt.Errorf("to: %w", err)
			}
		}
		if !end.After(start) {
			return time.Time{}, time.Time{}, "", errors.New("the end of the range must come after its start")
		}
	} else {
		if rng == "" {
			rng = "7d"
		}
		p, ok := presets[rng]
		if !ok {
			return time.Time{}, time.Time{}, "", fmt.Errorf("range %q is not one of 24h, 7d, 30d, 90d, all", rng)
		}
		start, end = p(now), now
	}
	switch bucket {
	case "hour", "day", "week":
		size = bucket
	case "", "auto":
		size = "week"
		if !start.IsZero() {
			for _, s := range []string{"hour", "day", "week"} {
				if buckets(start, end, s) <= maxBuckets {
					size = s
					break
				}
			}
		}
	default:
		return time.Time{}, time.Time{}, "", fmt.Errorf("bucket %q is not one of auto, hour, day, week", bucket)
	}
	return start, end, size, nil
}

// parseTime reads a date, a zone-less time or an RFC 3339 time. A date as an end means the end of that day.
func parseTime(s string, loc *time.Location, isEnd bool) (time.Time, error) {
	if d, err := time.ParseInLocation("2006-01-02", s, loc); err == nil {
		if isEnd {
			d = time.Date(d.Year(), d.Month(), d.Day()+1, 0, 0, 0, 0, loc)
		}
		return d, nil
	}
	for _, layout := range []string{"2006-01-02T15:04", "2006-01-02T15:04:05"} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			return t, nil
		}
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.In(loc), nil
	}
	return time.Time{}, fmt.Errorf("%q is neither a date like 2026-12-01 nor a time like 2026-12-01T09:30:00+01:00", s)
}

// buckets counts the buckets of a size between start and end, each aligned to the calendar of start's zone:
// whole hours, days from midnight, weeks from Monday.
func buckets(start, end time.Time, size string) int {
	if !end.After(start) {
		return 0
	}
	b := floor(start, size)
	n := 0
	for b.Before(end) {
		n++
		b = next(b, size)
		if n > 1<<20 {
			break
		}
	}
	return n
}

func floor(t time.Time, size string) time.Time {
	switch size {
	case "hour":
		return t.Truncate(time.Hour)
	case "week":
		d := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
		return d.AddDate(0, 0, -((int(d.Weekday()) + 6) % 7))
	}
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

func next(t time.Time, size string) time.Time {
	switch size {
	case "hour":
		return t.Add(time.Hour)
	case "week":
		return t.AddDate(0, 0, 7)
	}
	return t.AddDate(0, 0, 1)
}
