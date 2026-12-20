package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestV214LandDefaults: keep going on, Copilot waited for 15m; on the page keep_going_billing is in the Land
// group in place of ci_blocked, which stays listed read only.
func TestV214LandDefaults(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	c := Default()
	if c.Land.KeepGoingBilling != nil || !c.Land.KeepGoing() || c.Land.CopilotWait != 15*time.Minute {
		t.Fatalf("land %+v, keep going %v", c.Land, c.Land.KeepGoing())
	}
	byKey := map[string]Setting{}
	for _, s := range Settings(c) {
		byKey[s.Key] = s
	}
	if s := byKey["land.keep_going_billing"]; s.Group != GroupLand || !s.Editable || s.Kind != "bool" || s.Default != "true" || s.Value != "true" ||
		!strings.HasPrefix(s.Meaning, "Keep going when GitHub billing is down") {
		t.Errorf("land.keep_going_billing: %+v", s)
	}
	if s := byKey["land.copilot_wait"]; s.Group != GroupLand || !s.Editable || s.Kind != "duration" || s.Default != "15m" || s.Min != "0s" || s.Max != "2h" {
		t.Errorf("land.copilot_wait: %+v", s)
	}
	if s := byKey["land.ci_blocked"]; s.Editable || s.Group != GroupReadOnly || s.Value != "local" {
		t.Errorf("land.ci_blocked: %+v", s)
	}
	if err := Validate("land.ci_blocked", "wait", 0); err == nil {
		t.Error("land.ci_blocked can still be changed on the page")
	}
	for key, ok := range map[string]string{"land.keep_going_billing": "false", "land.copilot_wait": "0s"} {
		if err := Validate(key, ok, 0); err != nil {
			t.Errorf("%s = %s: %v", key, ok, err)
		}
	}
	for key, bad := range map[string]string{"land.keep_going_billing": "maybe", "land.copilot_wait": "3h"} {
		if err := Validate(key, bad, 0); err == nil {
			t.Errorf("%s = %s accepted", key, bad)
		}
	}
}

// TestV214KeepGoingFromTheFile: ci_blocked = "wait" alone means off; keep_going_billing wins when both are set;
// the page's write of keep_going_billing loads back.
func TestV214KeepGoingFromTheFile(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	for text, want := range map[string]bool{
		"":                                     true,
		"[land]\nci_blocked = \"local\"\n":     true,
		"[land]\nci_blocked = \"wait\"\n":      false,
		"[land]\nkeep_going_billing = false\n": false,
		"[land]\nci_blocked = \"wait\"\nkeep_going_billing = true\n":   true,
		"[land]\nci_blocked = \"local\"\nkeep_going_billing = false\n": false,
	} {
		c := Default()
		if err := Parse(&c, text); err != nil {
			t.Fatalf("%q: %v", text, err)
		}
		if c.Land.KeepGoing() != want {
			t.Errorf("%q: keep going %v, want %v", text, c.Land.KeepGoing(), want)
		}
		var page string
		for _, s := range Settings(c) {
			if s.Key == "land.keep_going_billing" {
				page = s.Value
			}
		}
		if page != map[bool]string{true: "true", false: "false"}[want] {
			t.Errorf("%q: the page shows %q", text, page)
		}
	}

	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte("[land]\nci_blocked = \"wait\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Set(p, map[string]string{"land.keep_going_billing": "true", "land.copilot_wait": "5m"}); err != nil {
		t.Fatal(err)
	}
	c, err := LoadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !c.Land.KeepGoing() || c.Land.CIBlocked != "wait" || c.Land.CopilotWait != 5*time.Minute {
		t.Fatalf("after Set: %+v", c.Land)
	}
}

func TestV214CopilotWaitValues(t *testing.T) {
	for text, want := range map[string]time.Duration{"[land]\ncopilot_wait = \"0\"\n": 0, "[land]\ncopilot_wait = \"30m\"\n": 30 * time.Minute,
		"[land]\ncopilot_wait = \"2h\"\n": 2 * time.Hour} {
		c := Default()
		if err := Parse(&c, text); err != nil || c.Land.CopilotWait != want {
			t.Errorf("%q: %v %s", text, err, c.Land.CopilotWait)
		}
	}
	for _, text := range []string{"[land]\ncopilot_wait = \"3h\"\n", "[land]\ncopilot_wait = \"soon\"\n"} {
		c := Default()
		if err := Parse(&c, text); err == nil || !strings.Contains(err.Error(), "land.copilot_wait") {
			t.Errorf("%q: %v", text, err)
		}
	}
}
