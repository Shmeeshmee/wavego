package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// flow.shared_ok: documents and skills by default, read like pr.auto_viewed, an empty list kept empty.
func TestFlowSharedOK(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	c := Default()
	if !slices.Equal(c.Flow.SharedOK, []string{"docs/**", "*.md", "skills/**"}) {
		t.Fatalf("default %v", c.Flow.SharedOK)
	}
	c.Flow.SharedOK[0] = "changed"
	if DefaultSharedOK[0] != "docs/**" {
		t.Fatal("the default list is shared with a config")
	}
	c = Default()
	if err := Parse(&c, "[flow]\nshared_ok = [\" *.md \", \"\", \"notes/**\"]\n"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(c.Flow.SharedOK, []string{"*.md", "notes/**"}) {
		t.Fatalf("parsed %v", c.Flow.SharedOK)
	}
	c = Default()
	if err := Parse(&c, "[flow]\nshared_ok = []\n"); err != nil || c.Flow.SharedOK == nil || len(c.Flow.SharedOK) != 0 {
		t.Fatalf("empty list: %v %#v", err, c.Flow.SharedOK)
	}
	for text, want := range map[string]string{
		"[flow]\nshared_ok = [\"/abs/**\"]\n": "flow.shared_ok: \"/abs/**\" cannot be used: it starts with /",
		"[flow]\nshared_ok = [\"a/[b\"]\n":    "malformed",
		"[flow]\nshared_ok = \"*.md\"\n":      "flow.shared_ok takes",
	} {
		c = Default()
		if err := Parse(&c, text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", text, err, want)
		}
	}
}

// The setting is on the Settings page under Flows, a text area, and round-trips through the file.
func TestFlowSharedOKSetting(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	var s Setting
	for _, x := range Settings(Default()) {
		if x.Key == "flow.shared_ok" {
			s = x
		}
	}
	if s.Group != GroupFlows || !s.Editable || s.Kind != "lines" || s.Default != "docs/**\n*.md\nskills/**" || s.Value != s.Default {
		t.Fatalf("flow.shared_ok %+v", s)
	}
	if i, j := slices.Index(Groups, GroupFlows), slices.Index(Groups, GroupReadOnly); i < 0 || i != j-1 {
		t.Errorf("groups %v", Groups)
	}
	if err := Validate("flow.shared_ok", "docs/**\n\n*.md", 0); err != nil {
		t.Error(err)
	}
	if err := Validate("flow.shared_ok", "a/[b", 0); err == nil {
		t.Error("a malformed glob taken")
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := Set(path, map[string]string{"flow.shared_ok": "docs/**\r\n\nREADME.md \n"}); err != nil {
		t.Fatal(err)
	}
	c, err := LoadFile(path)
	if err != nil || !slices.Equal(c.Flow.SharedOK, []string{"docs/**", "README.md"}) {
		t.Fatalf("loaded %v %v", err, c.Flow.SharedOK)
	}
	if err := Set(path, map[string]string{"flow.shared_ok": "\n"}); err != nil {
		t.Fatal(err)
	}
	if c, err = LoadFile(path); err != nil || len(c.Flow.SharedOK) != 0 {
		t.Fatalf("emptied: %v %v", err, c.Flow.SharedOK)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "[flow]\n") {
		t.Errorf("file %q", b)
	}
}
