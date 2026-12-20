package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIdleToolLimitDefault(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	c := Default()
	if c.Run.IdleToolLimit != 90*time.Minute {
		t.Fatalf("default %s, want 1h30m", c.Run.IdleToolLimit)
	}
	// v2.5: the key is an alias of run.stall_timeout and no longer a row of the Settings page.
	for _, x := range Settings(c) {
		if x.Key == "run.idle_tool_limit" {
			t.Fatalf("setting %+v", x)
		}
	}
}

func TestIdleToolLimitOverride(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	for _, v := range []string{"10m", "2h", "12h"} {
		c := Default()
		if err := Parse(&c, "[run]\nidle_tool_limit = \""+v+"\"\n"); err != nil {
			t.Fatalf("%s: %v", v, err)
		}
		want, _ := ParseDuration(v)
		if c.Run.IdleToolLimit != want {
			t.Fatalf("%s: got %s", v, c.Run.IdleToolLimit)
		}
	}
	// A file without the key keeps the default.
	p := filepath.Join(t.TempDir(), "config.toml")
	os.WriteFile(p, []byte("[run]\nidle_timeout = \"15m\"\n"), 0o644)
	c, err := LoadFile(p)
	if err != nil || c.Run.IdleToolLimit != 90*time.Minute {
		t.Fatalf("%s, %v", c.Run.IdleToolLimit, err)
	}
}

func TestIdleToolLimitBounds(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	for _, v := range []string{"9m", "13h", "-5m", "soon"} {
		c := Default()
		err := Parse(&c, "[run]\nidle_tool_limit = \""+v+"\"\n")
		if err == nil || !strings.Contains(err.Error(), "run.idle_tool_limit") {
			t.Fatalf("%s: error %v", v, err)
		}
		if c.Run.IdleToolLimit != 90*time.Minute {
			t.Fatalf("%s: value changed to %s", v, c.Run.IdleToolLimit)
		}
	}
	// v2.5: the Settings page refuses the old name and points to the new one.
	if err := Validate("run.idle_tool_limit", "2h", 0); err == nil || !strings.Contains(err.Error(), "run.stall_timeout") {
		t.Errorf("Validate: %v", err)
	}
}
