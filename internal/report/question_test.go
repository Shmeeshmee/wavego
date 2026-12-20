package report

import (
	"slices"
	"testing"
)

func TestParseQuestionNumbered(t *testing.T) {
	rep := "PACKAGE: 2.2 Rules\nSTATUS: question\nCOMMIT: abc123\nQUESTION:\n1. Should the page show the cost\n   in dollars or in tokens?\n2) Keep the old flag?\n\nDEFAULT: show dollars and keep the flag.\n" +
		"QUESTIONS FOR A PERSON: none\n"
	qs, def, ok := ParseQuestion(rep)
	if !ok {
		t.Fatal("the report asks")
	}
	want := []string{"Should the page show the cost in dollars or in tokens?", "Keep the old flag?"}
	if !slices.Equal(qs, want) {
		t.Errorf("questions %q, want %q", qs, want)
	}
	if def != "show dollars and keep the flag." {
		t.Errorf("default %q", def)
	}
}

func TestParseQuestionMarkedUp(t *testing.T) {
	rep := "```\n**PACKAGE:** 2.2\n**STATUS:** Question\n- **QUESTION:** Which name does the command take?\n" +
		"- **DEFAULT:** `wavego ask`\n```\n"
	qs, def, ok := ParseQuestion(rep)
	if !ok || !slices.Equal(qs, []string{"Which name does the command take?"}) || def != "`wavego ask`" {
		t.Errorf("got %q %q %v", qs, def, ok)
	}
}

func TestParseQuestionNoDefault(t *testing.T) {
	qs, def, ok := ParseQuestion("PACKAGE: 2.2\nSTATUS: question\nQUESTION:\n1. Delete the old records?\nSTOP REASON: asked\n")
	if !ok || !slices.Equal(qs, []string{"Delete the old records?"}) || def != "" {
		t.Errorf("got %q %q %v", qs, def, ok)
	}
}

func TestParseQuestionNotAsking(t *testing.T) {
	for name, rep := range map[string]string{
		"done":         "PACKAGE: 2.2\nSTATUS: done\nQUESTIONS FOR A PERSON: keep it?\n",
		"stopped":      "PACKAGE: 2.2\nSTATUS: stopped\nQUESTION:\n1. a?\nDEFAULT: b\n",
		"no QUESTION":  "PACKAGE: 2.2\nSTATUS: question\nDEFAULT: b\nQUESTIONS FOR A PERSON: keep it?\n",
		"empty":        "PACKAGE: 2.2\nSTATUS: question\nQUESTION:\nDEFAULT: b\n",
		"says none":    "PACKAGE: 2.2\nSTATUS: question\nQUESTION: none\n",
		"empty report": "",
	} {
		if qs, def, ok := ParseQuestion(rep); ok || qs != nil || def != "" {
			t.Errorf("%s: got %q %q %v", name, qs, def, ok)
		}
	}
}

func TestDefaults(t *testing.T) {
	for name, c := range map[string]struct {
		rep  string
		want []string
	}{
		"one line": {"STATUS: done\nQUESTIONS FOR A PERSON: keep the old flag?\nSTOP REASON: \n",
			[]string{"keep the old flag?"}},
		"bullets": {"STATUS: done\nQUESTIONS FOR A PERSON:\n- keep the old flag?\n- API: rename it to\n  wave_ask?\n* drop v1?\nintegration: none\n",
			[]string{"keep the old flag?", "API: rename it to wave_ask?", "drop v1?"}},
		"lines": {"STATUS: done\nQUESTIONS FOR A PERSON:\nkeep the old flag?\ndrop v1?\n\nDEFERRED: x\n",
			[]string{"keep the old flag?", "drop v1?"}},
		"none":          {"STATUS: done\nQUESTIONS FOR A PERSON: none\nDEFERRED: x\n", nil},
		"none dot":      {"STATUS: done\nQUESTIONS FOR A PERSON: None.\n", nil},
		"missing":       {"STATUS: done\nDEFERRED: x\n", nil},
		"bold, at end":  {"**QUESTIONS FOR A PERSON:** keep it?", []string{"keep it?"}},
		"numbered":      {"QUESTIONS FOR A PERSON:\n1. a?\n2. b?\n", []string{"a?", "b?"}},
		"not QUESTION:": {"STATUS: question\nQUESTION:\n1. a?\nQUESTIONS FOR A PERSON: none\n", nil},
	} {
		if got := Defaults(c.rep); !slices.Equal(got, c.want) {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
}
