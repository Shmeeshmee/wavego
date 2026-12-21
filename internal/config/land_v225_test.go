package config

import (
	"testing"
	"time"
)

// TestV225LandDefaults: a re-run once, the base waited for 2h and read every 5m; all three on the page in
// the Land group with their bounds.
func TestV225LandDefaults(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	c := Default()
	if c.Land.RerunFailed != 1 || c.Land.BaseWait != 2*time.Hour || c.Land.BasePoll != 5*time.Minute {
		t.Fatalf("land %+v", c.Land)
	}
	byKey := map[string]Setting{}
	for _, s := range Settings(c) {
		byKey[s.Key] = s
	}
	for key, want := range map[string][4]string{
		"land.rerun_failed": {"int", "1", "0", "3"},
		"land.base_wait":    {"duration", "2h", "0s", "24h"},
		"land.base_poll":    {"duration", "5m", "1m", "1h"},
	} {
		s := byKey[key]
		if s.Group != GroupLand || !s.Editable || s.Kind != want[0] || s.Default != want[1] || s.Value != want[1] ||
			s.Min != want[2] || s.Max != want[3] || s.Meaning == "" {
			t.Errorf("%s: %+v", key, s)
		}
	}
}

// TestV225LandValidate: the page takes the bounds and refuses what is outside them.
func TestV225LandValidate(t *testing.T) {
	for _, kv := range [][2]string{
		{"land.rerun_failed", "0"}, {"land.rerun_failed", "3"},
		{"land.base_wait", "0s"}, {"land.base_wait", "24h"}, {"land.base_wait", "30m"},
		{"land.base_poll", "1m"}, {"land.base_poll", "1h"},
	} {
		if err := Validate(kv[0], kv[1], 0); err != nil {
			t.Errorf("%s = %s: %v", kv[0], kv[1], err)
		}
	}
	for _, kv := range [][2]string{
		{"land.rerun_failed", "-1"}, {"land.rerun_failed", "4"}, {"land.rerun_failed", "x"},
		{"land.base_wait", "25h"}, {"land.base_wait", "soon"},
		{"land.base_poll", "30s"}, {"land.base_poll", "2h"}, {"land.base_poll", "0s"},
	} {
		if err := Validate(kv[0], kv[1], 0); err == nil {
			t.Errorf("%s = %s accepted", kv[0], kv[1])
		}
	}
}

// TestV225LandFromTheFile: the file's values load; a value out of bounds is an error naming the key.
func TestV225LandFromTheFile(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	c := Default()
	if err := Parse(&c, "[land]\nrerun_failed = 0\nbase_wait = \"0s\"\nbase_poll = \"10m\"\n"); err != nil {
		t.Fatal(err)
	}
	if c.Land.RerunFailed != 0 || c.Land.BaseWait != 0 || c.Land.BasePoll != 10*time.Minute {
		t.Fatalf("land %+v", c.Land)
	}
	for _, text := range []string{
		"[land]\nrerun_failed = 4\n",
		"[land]\nbase_wait = \"25h\"\n",
		"[land]\nbase_poll = \"30s\"\n",
		"[land]\nbase_poll = \"2h\"\n",
	} {
		c := Default()
		if err := Parse(&c, text); err == nil {
			t.Errorf("%q accepted", text)
		}
	}
}
