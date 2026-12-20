package config

import (
	"reflect"
	"strings"
	"testing"
)

// TestInlineAndPathDefaults: without a file the inline sizes are 12K and 60K and the session path is empty.
func TestInlineAndPathDefaults(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	c := Default()
	if c.Run.InlineFile != 12<<10 || c.Run.InlineTotal != 60<<10 || c.Run.Path == nil || len(c.Run.Path) != 0 {
		t.Fatalf("run %+v", c.Run)
	}
}

// TestInlineAndPathFromFile: a file sets all three keys; 0 turns inlining off; a relative folder is refused.
func TestInlineAndPathFromFile(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	c := Default()
	err := Parse(&c, "[run]\ninline_file = \"0\"\ninline_total = \"100K\"\npath = [\"/home/user/bin\", \"/opt/tools/bin/\"]\n")
	if err != nil {
		t.Fatal(err)
	}
	if c.Run.InlineFile != 0 || c.Run.InlineTotal != 100<<10 ||
		!reflect.DeepEqual(c.Run.Path, []string{"/home/user/bin", "/opt/tools/bin"}) {
		t.Fatalf("run %+v", c.Run)
	}
	c = Default()
	err = Parse(&c, "[run]\npath = [\"bin\"]\ninline_file = \"lots\"\n")
	if err == nil || !strings.Contains(err.Error(), "run.path") || !strings.Contains(err.Error(), "run.inline_file") {
		t.Fatalf("want errors for run.path and run.inline_file, got %v", err)
	}
}
