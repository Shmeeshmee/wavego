package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunCache(t *testing.T) {
	if c := Default(); c.Run.Cache != "5m" {
		t.Fatalf("default run.cache = %q", c.Run.Cache)
	}
	for _, v := range []string{"", "5m", "1h"} {
		c := Default()
		if err := Parse(&c, "[run]\ncache = \""+v+"\"\n"); err != nil || c.Run.Cache != v {
			t.Errorf("cache = %q: %q, %v", v, c.Run.Cache, err)
		}
		if err := Validate("run.cache", v, 0); err != nil {
			t.Errorf("Validate(%q): %v", v, err)
		}
	}
	c := Default()
	if err := Parse(&c, "[run]\ncache = \"2h\"\n"); err == nil || !strings.Contains(err.Error(), "run.cache") {
		t.Errorf("cache = 2h: %v", err)
	}
	if err := Validate("run.cache", "2h", 0); err == nil || !strings.Contains(err.Error(), "5m, 1h") {
		t.Errorf("Validate(2h): %v", err)
	}
	// Empty is a value of its own, "claude decides": Set writes it instead of taking the key out.
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := Set(p, map[string]string{"run.cache": ""}); err != nil {
		t.Fatal(err)
	}
	if got, err := LoadFile(p); err != nil || got.Run.Cache != "" {
		b, _ := os.ReadFile(p)
		t.Errorf("after Set: %q, %v\n%s", got.Run.Cache, err, b)
	}
}
