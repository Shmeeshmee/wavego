package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestV18LandDefaults(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	c := Default()
	if c.Land.CIBlocked != "local" || c.Land.LocalTimeout != 30*time.Minute {
		t.Fatalf("ci_blocked %q, local_timeout %s; want local, 30m", c.Land.CIBlocked, c.Land.LocalTimeout)
	}
	byKey := map[string]Setting{}
	for _, s := range Settings(c) {
		byKey[s.Key] = s
	}
	for key, want := range map[string]string{"land.local_timeout": FormatDuration(30 * time.Minute)} {
		s := byKey[key]
		if s.Group != GroupLand || !s.Editable || s.Default != want || s.Value != want {
			t.Errorf("%s: %+v; want an editable %q in %q", key, s, want, GroupLand)
		}
	}
	// v2.14: land.keep_going_billing replaces it on the page; it stays listed, read only.
	if s := byKey["land.ci_blocked"]; s.Kind != "choice" || strings.Join(s.Choices, ",") != "local,wait" || s.Editable || s.Value != "local" {
		t.Errorf("land.ci_blocked: %+v", s)
	}
}

func TestV18LandFileOverrides(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte("[land]\nci_blocked = \"wait\"\nlocal_timeout = \"2h\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := LoadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Land.CIBlocked != "wait" || c.Land.LocalTimeout != 2*time.Hour {
		t.Fatalf("ci_blocked %q, local_timeout %s; want wait, 2h", c.Land.CIBlocked, c.Land.LocalTimeout)
	}
	if c.Land.Merge != "squash" || c.Land.CITimeout != 30*time.Minute {
		t.Fatalf("the other keys lost their defaults: %+v", c.Land)
	}
}

func TestV18LandBadValues(t *testing.T) {
	for text, want := range map[string]string{
		"[land]\nci_blocked = \"skip\"\n":     "land.ci_blocked = \"skip\": use local, wait",
		"[land]\nlocal_timeout = \"30s\"\n":   "land.local_timeout = \"30s\": use a duration from 1m to 4h",
		"[land]\nlocal_timeout = \"5h\"\n":    "land.local_timeout = \"5h\": use a duration from 1m to 4h",
		"[land]\nlocal_timeout = \"later\"\n": "land.local_timeout = \"later\"",
	} {
		c := Default()
		if err := Parse(&c, text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v; want %q", text, err, want)
		}
	}
	for _, text := range []string{"[land]\nlocal_timeout = \"1m\"\n", "[land]\nlocal_timeout = \"4h\"\n", "[land]\nci_blocked = \"local\"\n"} {
		c := Default()
		if err := Parse(&c, text); err != nil {
			t.Errorf("%q: %v", text, err)
		}
	}
}

func TestV18LandValidate(t *testing.T) {
	// v2.14: land.ci_blocked is read only on the page; the config file still takes local and wait.
	if err := Validate("land.ci_blocked", "wait", 0); err == nil || !strings.Contains(err.Error(), "cannot be changed on this page") {
		t.Errorf("ci_blocked wait: %v", err)
	}
	for _, ok := range []string{"1m", "30m", "4h"} {
		if err := Validate("land.local_timeout", ok, 0); err != nil {
			t.Errorf("local_timeout %q: %v", ok, err)
		}
	}
	for _, bad := range []string{"59s", "4h1m", "1d", "soon"} {
		if err := Validate("land.local_timeout", bad, 0); err == nil {
			t.Errorf("local_timeout %q accepted", bad)
		}
	}
	// The other durations keep their bounds.
	if err := Validate("land.ci_timeout", "10h", 0); err != nil {
		t.Errorf("ci_timeout 10h: %v", err)
	}
}
