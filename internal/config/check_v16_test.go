package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestCheckDefaultsAndFile: the [check] table defaults to 2, 10 and 0, a config file overrides it, and values
// out of range are refused.
func TestCheckDefaultsAndFile(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	if c := Default().Check; c != (Check{Max: 2, Nice: 10, Procs: 0, Memory: DefaultCheckMemory}) {
		t.Fatalf("defaults %+v", c)
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("[check]\nmax = 4\nnice = 5\nprocs = 8\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := LoadFile(path)
	if err != nil || c.Check != (Check{Max: 4, Nice: 5, Procs: 8, Memory: DefaultCheckMemory}) {
		t.Fatalf("%v %+v", err, c.Check)
	}
	for _, bad := range []string{"max = 0", "max = 17", "nice = 20", "nice = -1", "procs = 65", "procs = \"4\""} {
		c := Default()
		err := Parse(&c, "[check]\n"+bad+"\n")
		if err == nil || !strings.Contains(err.Error(), "check.") {
			t.Errorf("%s: %v", bad, err)
		}
		if c.Check != Default().Check {
			t.Errorf("%s: changed to %+v", bad, c.Check)
		}
	}
}

// TestCheckSettings: the three keys are editable in the group "Checks" with their bounds, Validate refuses
// values outside them, and Set writes them to the file.
func TestCheckSettings(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	c := Default()
	c.Check.Nice = 5
	want := map[string][4]string{ // min, max, default, value
		"check.max":   {"1", "16", "2", "2"},
		"check.nice":  {"0", "19", "10", "5"},
		"check.procs": {"0", "64", "0", "0"},
	}
	seen := 0
	for _, s := range Settings(c) {
		w, ok := want[s.Key]
		if !ok {
			continue
		}
		seen++
		if s.Group != GroupChecks || !s.Editable || s.Kind != "int" || [4]string{s.Min, s.Max, s.Default, s.Value} != w {
			t.Errorf("%+v", s)
		}
	}
	if seen != 3 {
		t.Fatalf("%d of the check keys listed", seen)
	}
	for key, vals := range map[string][2][]string{
		"check.max":   {{"1", "16", " 4 "}, {"0", "17", "-1", "two", ""}},
		"check.nice":  {{"0", "19", "10"}, {"-1", "20"}},
		"check.procs": {{"0", "64", "8"}, {"-1", "65", "1.5"}},
	} {
		for _, v := range vals[0] {
			if err := Validate(key, v, 0); err != nil {
				t.Errorf("%s = %q: %v", key, v, err)
			}
		}
		for _, v := range vals[1] {
			if err := Validate(key, v, 0); err == nil || !strings.Contains(err.Error(), key) {
				t.Errorf("%s = %q: %v", key, v, err)
			}
		}
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := Set(path, map[string]string{"check.max": "3", "check.nice": "0", "check.procs": "4"}); err != nil {
		t.Fatal(err)
	}
	if got, err := LoadFile(path); err != nil || got.Check != (Check{Max: 3, Nice: 0, Procs: 4, Memory: DefaultCheckMemory}) {
		t.Fatalf("%v %+v", err, got.Check)
	}
}
