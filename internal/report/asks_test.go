package report

import "testing"

func TestAsks(t *testing.T) {
	for _, item := range []string{
		"none. I applied no default",
		"None.",
		"**None.**",
		"none (the plan answered everything)",
		"None — every choice was in the SPEC.",
		"None - the defaults of the plan held.",
		"None, all decided by INTERFACES.md §3.",
		"None for the owner.",
		"None needed; the package followed its section word for word.",
		"None from this batch.",
		"None: nothing to confirm.",
		"No questions.",
		"No open questions; the tests cover both cases.",
		"No questions for a person.",
		"N/A",
		"Nothing to decide.",
		"Nothing.",
		"none at this time",
		"Next run: `wavego run docs/demo --all` once the pull request is merged.",
		"**Next run:** batch 3, packages 3.1 and 3.2.",
		"None. Next run: package 1.4.",
		"Defaults applied: D1, D3 and D6 of the SPEC, as written.",
		"Default taken: 25 rows a page.",
		"DEFERRED:",
		"**WIRING:**",
		"Deferred: none.",
		"-",
		"",
	} {
		if Asks(item) {
			t.Errorf("shown: %q", item)
		}
	}
	for _, item := range []string{
		"Should lands count in the basis? Right now they don't.",
		"The retention is 14 days; the SPEC names none.",
		"None of the endpoints returned a total, so I added one to /api/list.",
		"None blocking. I named the flag --keep.",
		"None, but the timeout of 30 s is a guess.",
		"None. Overrule if the old rows should go.",
		"No migration was written for the old rows; they read as empty.",
		"No index on created_at: the table is small.",
		"Nothing reads the old column now; I left it in place.",
		"Nothing in the SPEC says who may delete a view, so everyone can.",
		"Defaults applied: 14 days of retention. Is that long enough?",
		"Defaults applied: the old names stay; say so if they should go.",
		"Default page size: 25, the plan did not say.",
		"The default is applied at read time, not written to the file.",
		"DEFERRED: the export of archived rows waits for a decision on the format.",
		"Label: \"Start a flow\" or \"New flow\"? I took the first.",
		"Next run of the importer will rewrite the cache.",
		"I kept Node 20 because CI has it. Next run: package 2.1.",
		"Next run: batch 2, or should it wait for the review?",
		"Is \"none\" a valid value of the field? I accept it.",
		"Confirm the colour of a finished run: green.",
		"Money is rounded to the cent when shown, never when stored.",
	} {
		if !Asks(item) {
			t.Errorf("left out: %q", item)
		}
	}
}

func TestAskText(t *testing.T) {
	for in, want := range map[string]string{
		"I kept Node 20. Next run: package 2.1.":      "I kept Node 20.",
		"Keep it? **Next run:** `wavego resume demo`": "Keep it?",
		"Next run: package 2.1.":                      "",
		"Keep it. Next run: 2.1, or is 2.2 better?":   "Keep it. Next run: 2.1, or is 2.2 better?",
		"The label reads Next run: 3 h":               "The label reads Next run: 3 h",
		"The next run cleans it up.":                  "The next run cleans it up.",
		"Uses `wavego gc`. Next run: a. Next run: b.": "Uses `wavego gc`. Next run: a.",
		"  Money is rounded to the cent. ":            "Money is rounded to the cent.",
	} {
		if got := AskText(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
