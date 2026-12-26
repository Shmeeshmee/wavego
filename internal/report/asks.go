package report

import (
	"regexp"
	"strings"
)

// What of a report's QUESTIONS FOR A PERSON asks something (v2.28 SPEC S5). Defaults returns every item, since
// a default's id is its position; who shows the items leaves out those that do not ask, after numbering them.

var (
	// noneRe is an item that answers "none", then the end or a mark or word that ends the statement. "None of the
	// endpoints ..." is not one, nor is "None blocking".
	noneRe = regexp.MustCompile(`^(?:none|n/a|not applicable|nothing|(?:no|zero) (?:\w+ )?(?:questions?|decisions?)|nothing (?:\w+ )?(?:to (?:ask|decide|confirm|review)|open))` +
		`(?: (?:for (?:a person|the owner|you|now|this package|this batch|review)|at (?:this|the) (?:time|moment|point|stage)|needed|remain(?:s|ing)?|left|open|arose|came up|from (?:this|the) (?:package|batch|session)|so far|yet))*` +
		`(?:$|[.,;:!()\[–—-]| [(\[–—-])`)
	// appliedRe is a note of the defaults a session took.
	appliedRe = regexp.MustCompile(`^(?:the )?(?:plan's |spec's )?defaults? (?:was |were )?(?:applied|taken|used|chosen)\b`)
	// labelRe is a label at the start of an item, such as "DEFERRED:".
	labelRe = regexp.MustCompile(`^[a-z][a-z0-9 /_'-]{0,40}:\s*`)
	// wantsRe is a word that turns a note into something for the owner after all.
	wantsRe = regexp.MustCompile(`\b(?:but|however|except|although|though|unless|overrule|confirm|decide|please|should|want|prefer|your call|say so|tell me|let me know)\b`)
	// nothingRe is "nothing to confirm" and its like, whose verb asks for nothing.
	nothingRe = regexp.MustCompile(`\b(?:nothing|none|no one|nobody)(?: \w+){0,3} (?:confirm|decide|overrule)\b`)
	// nextRunRe is the note of what to run next, at the start of an item or after a sentence.
	nextRunRe = regexp.MustCompile("(?i)(?:^|[.?!:;)`\"] +)[*_`]*next run[*_`]*:")
)

// AskText is the text of an item without the "Next run: ..." note at its end; a note with a question in it
// stays.
func AskText(item string) string {
	item = strings.TrimSpace(item)
	locs := nextRunRe.FindAllStringIndex(item, -1)
	if len(locs) == 0 {
		return item
	}
	at := locs[len(locs)-1][0]
	if strings.Contains(item[at+1:], "?") {
		return item
	}
	if at > 0 {
		at++ // the mark that ends the sentence before
	}
	return strings.TrimSpace(item[:at])
}

// Asks reports whether an item of Defaults has something for the owner to read and answer. It is false for
// "none" in its many wordings, for "Next run: ..." and "Defaults applied: ..." notes and for a label with
// nothing after it. When in doubt it is true.
func Asks(item string) bool {
	s := strings.ToLower(AskText(item))
	s = strings.Join(strings.Fields(strings.NewReplacer("*", "", "`", "", "_", " ", "’", "'").Replace(s)), " ")
	s = strings.TrimLeft(s, " -.()<>[]")
	if strings.Trim(s, " -–—.:;()<>[]") == "" {
		return false
	}
	if strings.Contains(s, "?") {
		return true
	}
	wants := wantsRe.MatchString(nothingRe.ReplaceAllString(s, ""))
	if noneRe.MatchString(s) || appliedRe.MatchString(s) {
		return wants
	}
	if l := labelRe.FindString(s); l != "" {
		rest := s[len(l):]
		return rest != "" && (!noneRe.MatchString(rest) || wants)
	}
	return true
}
