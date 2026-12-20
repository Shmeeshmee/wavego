package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestTriageDefaultsAndFile: [triage] defaults to on, 10m and 25 turns, a config file overrides it, and bad
// values are refused without changing anything.
func TestTriageDefaultsAndFile(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	if c := Default().Triage; c != (Triage{Mode: "on", Timeout: 10 * time.Minute, MaxTurns: 25}) {
		t.Fatalf("defaults %+v", c)
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("[triage]\nmode = \"off\"\ntimeout = \"5m\"\nmax_turns = 40\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := LoadFile(path)
	if err != nil || c.Triage != (Triage{Mode: "off", Timeout: 5 * time.Minute, MaxTurns: 40}) {
		t.Fatalf("%v %+v", err, c.Triage)
	}
	for _, bad := range []string{`mode = "maybe"`, `timeout = "soon"`, `timeout = "0s"`, "max_turns = 0", "max_turns = 201", `max_turns = "5"`} {
		c := Default()
		err := Parse(&c, "[triage]\n"+bad+"\n")
		if err == nil || !strings.Contains(err.Error(), "triage.") {
			t.Errorf("%s: %v", bad, err)
		}
		if c.Triage != Default().Triage {
			t.Errorf("%s: changed to %+v", bad, c.Triage)
		}
	}
}

// TestTriageSettings: mode and timeout are editable in "Sessions and memory"; max_turns is shown read-only;
// Set writes the editable two.
func TestTriageSettings(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	c := Default()
	c.Triage.Mode = "off"
	byKey := map[string]Setting{}
	for _, s := range Settings(c) {
		byKey[s.Key] = s
	}
	if s := byKey["triage.mode"]; s.Group != GroupSessions || !s.Editable || s.Kind != "choice" || len(s.Choices) != 2 ||
		s.Default != "on" || s.Value != "off" {
		t.Errorf("mode %+v", s)
	}
	if s := byKey["triage.timeout"]; s.Group != GroupSessions || !s.Editable || s.Kind != "duration" || s.Default != "10m" || s.Value != "10m" {
		t.Errorf("timeout %+v", s)
	}
	if s := byKey["triage.max_turns"]; s.Group != GroupReadOnly || s.Editable || s.Default != "25" || !strings.Contains(s.How, "[triage]") {
		t.Errorf("max_turns %+v", s)
	}
	if err := Validate("triage.mode", "sometimes", 0); err == nil {
		t.Error("mode sometimes accepted")
	}
	if err := Validate("triage.timeout", "15m", 0); err != nil {
		t.Error(err)
	}
	if err := Validate("triage.max_turns", "30", 0); err == nil {
		t.Error("max_turns changed on the page")
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := Set(path, map[string]string{"triage.mode": "off", "triage.timeout": "20m"}); err != nil {
		t.Fatal(err)
	}
	got, err := LoadFile(path)
	if err != nil || got.Triage.Mode != "off" || got.Triage.Timeout != 20*time.Minute || got.Triage.MaxTurns != 25 {
		t.Fatalf("%v %+v", err, got.Triage)
	}
}
