package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPRDefaults(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	c := Default()
	if !slices.Equal(c.PR.AutoViewed, DefaultAutoViewed) || c.PR.MaxLines != 0 {
		t.Fatalf("defaults %+v", c.PR)
	}
	if len(DefaultAutoViewed) != 19 || DefaultAutoViewed[0] != "*_test.go" || DefaultAutoViewed[18] != "*.webp" {
		t.Fatalf("default list %v", DefaultAutoViewed)
	}
	c.PR.AutoViewed[0] = "changed"
	if DefaultAutoViewed[0] != "*_test.go" {
		t.Fatal("Default shares the default list")
	}
}

func TestPRParse(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	c := Default()
	if err := Parse(&c, "[pr]\nauto_viewed = [\" *.md \", \"\", \"docs/**\"]\nmax_lines = 500\n"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(c.PR.AutoViewed, []string{"*.md", "docs/**"}) || c.PR.MaxLines != 500 {
		t.Fatalf("%+v", c.PR)
	}
	c = Default()
	if err := Parse(&c, "[pr]\nauto_viewed = []\n"); err != nil || len(c.PR.AutoViewed) != 0 || c.PR.AutoViewed == nil {
		t.Fatalf("empty list: %v %#v", err, c.PR.AutoViewed)
	}
	for text, want := range map[string]string{
		"[pr]\nmax_lines = -1\n":                "pr.max_lines = -1",
		"[pr]\nmax_lines = 2000000\n":           "pr.max_lines = 2000000",
		"[pr]\nauto_viewed = [\"/abs/*.go\"]\n": "starts with /",
		"[pr]\nauto_viewed = [\"a/[b\"]\n":      "malformed",
		"[pr]\nauto_viewed = \"*.md\"\n":        "pr.auto_viewed takes",
		"[pr]\nmax_line = 3\n":                  "unknown key pr.max_line",
	} {
		c := Default()
		if err := Parse(&c, text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", text, err, want)
		}
	}
}

func TestPRSettings(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	byKey := map[string]Setting{}
	for _, s := range Settings(Default()) {
		byKey[s.Key] = s
	}
	av, ml := byKey["pr.auto_viewed"], byKey["pr.max_lines"]
	if av.Group != GroupLand || !av.Editable || av.Kind != "lines" || av.Default != strings.Join(DefaultAutoViewed, "\n") || av.Value != av.Default {
		t.Fatalf("pr.auto_viewed %+v", av)
	}
	if ml.Group != GroupLand || !ml.Editable || ml.Kind != "int" || ml.Min != "0" || ml.Max != "1000000" || ml.Default != "0" {
		t.Fatalf("pr.max_lines %+v", ml)
	}
	for _, ok := range [][2]string{{"pr.max_lines", "0"}, {"pr.max_lines", "500"}, {"pr.auto_viewed", ""}, {"pr.auto_viewed", "*.md\n\ndocs/**\n"}} {
		if err := Validate(ok[0], ok[1], 0); err != nil {
			t.Errorf("%v: %v", ok, err)
		}
	}
	for _, bad := range [][2]string{{"pr.max_lines", "-1"}, {"pr.max_lines", "x"}, {"pr.auto_viewed", "*.md\n/abs"}, {"pr.auto_viewed", "a/[b"}} {
		if err := Validate(bad[0], bad[1], 0); err == nil {
			t.Errorf("%v taken", bad)
		}
	}
}

// The settings round trip: what the page sends is written, loads back, and the page shows it again.
func TestPRSettingsRoundTrip(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("# mine\n[run]\nmax = 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Set(path, map[string]string{"pr.auto_viewed": " *_test.go\r\n\ndocs/**\n\"q\".md \n", "pr.max_lines": "500"}); err != nil {
		t.Fatal(err)
	}
	c, err := LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"*_test.go", "docs/**", `"q".md`}
	if !slices.Equal(c.PR.AutoViewed, want) || c.PR.MaxLines != 500 || c.Run.Max != 2 {
		t.Fatalf("loaded %+v run.max %d", c.PR, c.Run.Max)
	}
	for _, s := range Settings(c) {
		switch s.Key {
		case "pr.auto_viewed":
			if s.Value != strings.Join(want, "\n") {
				t.Fatalf("shown %q", s.Value)
			}
		case "pr.max_lines":
			if s.Value != "500" {
				t.Fatalf("shown %q", s.Value)
			}
		}
	}
	b, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(b), "# mine\n[run]\nmax = 2\n") || !strings.Contains(string(b), "[pr]\n") {
		t.Fatalf("file %q", b)
	}
	// An empty text area turns marking off, and that too survives a load.
	if err := Set(path, map[string]string{"pr.auto_viewed": "\n \n"}); err != nil {
		t.Fatal(err)
	}
	if c, err = LoadFile(path); err != nil || len(c.PR.AutoViewed) != 0 {
		t.Fatalf("emptied: %v %v", err, c.PR.AutoViewed)
	}
}

func TestLines(t *testing.T) {
	if got := Lines(" a \r\n\n b\n"); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("%q", got)
	}
	if got := Lines(""); got == nil || len(got) != 0 {
		t.Fatalf("%#v", got)
	}
}
