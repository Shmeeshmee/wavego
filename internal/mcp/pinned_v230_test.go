package mcp

import (
	"strings"
	"testing"
)

// v2.30 SPEC S1: a plan that pins model versions gets one warning per version, an alias none.
func TestCheckPlanPinnedModels(t *testing.T) {
	impl := "### 1.1 One\n\nDo.\n\n### 1.2 Two\n\nDo.\n"
	for name, c := range map[string]struct {
		header, one, two string
		want             []string
	}{
		"nothing named": {"", "-", "-", nil},
		"aliases":       {"# model: opus\n# integrate-model: opus[1m]\n", "opus", "-", nil},
		"the same everywhere": {"# model: claude-opus-5-5\n# integrate-model: claude-opus-5-5\n", "claude-opus-5-5", "claude-opus-5-5",
			[]string{"the plan (model, integrate-model, packages 1.1 1.2) pins claude-opus-5-5; `opus` follows the newest version"}},
		"the header only": {"# model: claude-opus-5-5\n", "-", "-",
			[]string{"the plan (model) pins claude-opus-5-5; `opus` follows the newest version"}},
		"integrate-model only": {"# integrate-model: claude-opus-5-5\n", "-", "-",
			[]string{"the plan (integrate-model) pins claude-opus-5-5; `opus` follows the newest version"}},
		"two versions": {"", "claude-opus-5-5", "claude-sonnet-5-5",
			[]string{"package 1.1 pins claude-opus-5-5; `opus` follows the newest version",
				"package 1.2 pins claude-sonnet-5-5; `sonnet` follows the newest version"}},
	} {
		problems, all := CheckPlan(memSource{name: "p", files: map[string][]byte{
			"RUN.tsv": []byte("# prefix: sp\n# title: t\n" + c.header + "# batch: 1.1 1.2\n# package\ttickets\ttitle\tmodel\n" +
				"1.1\t-\ta\t" + c.one + "\n1.2\t-\tb\t" + c.two + "\n"),
			"IMPLEMENTATION_PLAN.md": []byte(impl)}})
		if len(problems) > 0 {
			t.Fatalf("%s: problems %v", name, problems)
		}
		var got []string
		for _, w := range all {
			if strings.Contains(w, " pins ") {
				got = append(got, w)
			}
		}
		if strings.Join(got, "\n") != strings.Join(c.want, "\n") {
			t.Errorf("%s: warnings %q, want %q", name, got, c.want)
		}
	}
}
