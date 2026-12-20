package triage

import (
	"fmt"
	"strings"
)

// Parse reads triage.md: the parts Cause, Kind, Next step and Confidence, each under a heading ("## Cause"), a
// bold label ("**Kind**: code error") or a label with a colon ("Confidence: high"), its text running to the
// next part. A kind outside Kinds reads as KindUnknown; a confidence outside Confidences is left empty.
// Finished is true when the cause and the next step are there. A missing part is an error naming it; the
// parts that were found are still returned.
func Parse(md []byte) (Result, error) {
	lines := strings.Split(strings.ReplaceAll(string(md), "\r\n", "\n"), "\n")
	lines = unwrapFence(lines)
	parts := map[string][]string{}
	seen := map[string]bool{}
	cur := ""
	for _, l := range lines {
		if key, rest, ok := label(strings.TrimSpace(l)); ok {
			cur = key
			seen[key] = true
			parts[key] = nil
			if rest = strings.TrimSpace(rest); rest != "" {
				parts[key] = append(parts[key], rest)
			}
			continue
		}
		if cur != "" {
			parts[cur] = append(parts[cur], strings.TrimRight(l, " \t"))
		}
	}
	text := func(key string) string { return strings.TrimSpace(strings.Join(parts[key], "\n")) }

	r := Result{Cause: text("cause"), Next: text("next")}
	r.Kind = oneOf(text("kind"), Kinds, KindUnknown)
	r.Confidence = oneOf(text("confidence"), Confidences, "")
	r.Finished = r.Cause != "" && r.Next != ""

	var missing []string
	for _, p := range []struct{ key, name string }{{"cause", "Cause"}, {"kind", "Kind"}, {"next", "Next step"},
		{"confidence", "Confidence"}} {
		if text(p.key) == "" {
			missing = append(missing, p.name)
		}
	}
	if len(missing) > 0 {
		return r, fmt.Errorf("triage: the diagnosis lacks %s", strings.Join(missing, ", "))
	}
	return r, nil
}

// label reads a line that starts a part and returns the part's key and the text after the label.
func label(t string) (key, rest string, ok bool) {
	if t == "" {
		return "", "", false
	}
	heading := strings.HasPrefix(t, "#")
	s := strings.TrimSpace(strings.TrimLeft(t, "#"))
	bold := false
	if strings.HasPrefix(s, "**") {
		s = s[2:]
		i := strings.Index(s, "**")
		if i < 0 {
			return "", "", false
		}
		bold = true
		s = s[:i] + s[i+2:]
	}
	head, after, colon := strings.Cut(s, ":")
	if !heading && !bold && !colon {
		return "", "", false
	}
	switch strings.ToLower(strings.Join(strings.Fields(strings.Trim(head, "*_ ")), " ")) {
	case "cause":
		key = "cause"
	case "kind":
		key = "kind"
	case "next step", "next steps", "next":
		key = "next"
	case "confidence":
		key = "confidence"
	default:
		return "", "", false
	}
	return key, after, true
}

// oneOf reads s as one of the values, by its first words; none when it is none of them.
func oneOf(s string, values []string, none string) string {
	n := strings.ToLower(strings.Join(strings.Fields(strings.Trim(firstLine(s), "*_`.:;- ")), " "))
	for _, v := range values {
		if n == v || strings.HasPrefix(n, v+" ") || strings.HasPrefix(n, v+",") || strings.HasPrefix(n, v+"(") ||
			strings.HasPrefix(n, v+".") || strings.HasPrefix(n, v+";") {
			return v
		}
	}
	return none
}

// unwrapFence drops a code fence around the whole text, which a session may add to its final message.
func unwrapFence(lines []string) []string {
	first, last := -1, -1
	for i, l := range lines {
		if strings.TrimSpace(l) != "" {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	if first < 0 || first == last {
		return lines
	}
	f, l := strings.TrimSpace(lines[first]), strings.TrimSpace(lines[last])
	if (strings.HasPrefix(f, "```") || strings.HasPrefix(f, "~~~")) && (l == "```" || l == "~~~" || strings.Trim(l, "`") == "") {
		return lines[first+1 : last]
	}
	return lines
}
