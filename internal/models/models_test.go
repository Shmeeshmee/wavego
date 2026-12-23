package models

import "testing"

func TestPinned(t *testing.T) {
	for name, want := range map[string]string{
		"claude-opus-5-5":            "opus",
		"claude-opus-5":              "opus",
		"claude-opus-4-20250514":     "opus",
		"claude-sonnet-5-6":          "sonnet",
		"claude-haiku-5-5":           "haiku",
		"claude-fable-5-2":           "fable",
		"claude-3-5-sonnet-20241022": "sonnet",
		"claude-3-5-haiku-latest":    "haiku",
		"claude-opus-5-5[1m]":        "opus[1m]",
		" Claude-Opus-5-5 ":          "opus",
		"opus":                       "",
		"opus[1m]":                   "",
		"fable":                      "",
		"":                           "",
		"claude-opus":                "",
		"claude-other-5":             "",
		"other-model-5":              "",
	} {
		alias, pinned := Pinned(name)
		if alias != want || pinned != (want != "") {
			t.Errorf("Pinned(%q) = %q %v, want %q", name, alias, pinned, want)
		}
	}
}

func TestWarning(t *testing.T) {
	want := "package 1.2 pins claude-opus-5-5; `opus` follows the newest version"
	if got := Warning("package 1.2", "claude-opus-5-5"); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := Warning("package 1.2", "opus"); got != "" {
		t.Errorf("an alias warns: %q", got)
	}
}

func TestTooOld(t *testing.T) {
	need := Need{Models: "Opus 5.6 and Sonnet 5.6", ClaudeCode: "2.1.354"}
	for version, old := range map[string]bool{
		"2.1.337 (Claude Code)":   true,
		"2.1.353":                 true,
		"2.0.999":                 true,
		"1.9.400":                 true,
		"2.1.354 (Claude Code)\n": false,
		"2.1.1000":                false,
		"2.2.0":                   false,
		"3.0.0":                   false,
		"":                        false,
		"unknown":                 false,
	} {
		want := Need{}
		if old {
			want = need
		}
		if got, tooOld := TooOld(version); tooOld != old || got != want {
			t.Errorf("TooOld(%q) = %+v %v, want %v", version, got, tooOld, old)
		}
	}
}
