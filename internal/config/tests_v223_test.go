package config

import (
	"strings"
	"testing"
	"time"
)

// TestTestsDefaults: with no [tests] table a session may take 30m, no ticket label, 10 findings filed per run.
func TestTestsDefaults(t *testing.T) {
	t.Setenv("WAVEGO_CONFIG", t.TempDir()+"/config.toml")
	c := Default()
	if err := Parse(&c, ""); err != nil {
		t.Fatal(err)
	}
	if want := (Tests{Timeout: 30 * time.Minute, MaxFindings: 10}); c.Tests != want {
		t.Fatalf("defaults %+v, want %+v", c.Tests, want)
	}
}

// TestTestsValues: the three keys are read.
func TestTestsValues(t *testing.T) {
	c := Default()
	if err := Parse(&c, "[tests]\ntimeout = \"45m\"\ntickets = true\nmax_findings = 0\n"); err != nil {
		t.Fatal(err)
	}
	if want := (Tests{Timeout: 45 * time.Minute, Tickets: true, MaxFindings: 0}); c.Tests != want {
		t.Fatalf("%+v, want %+v", c.Tests, want)
	}
}

// TestTestsBadValues: a bad value is refused with its key named, and leaves the default.
func TestTestsBadValues(t *testing.T) {
	for text, want := range map[string]string{
		"timeout = \"soon\"":  "tests.timeout",
		"timeout = \"10s\"":   "tests.timeout",
		"timeout = \"48h\"":   "tests.timeout",
		"max_findings = -1":   "tests.max_findings",
		"max_findings = 101":  "tests.max_findings",
		"tickets = \"maybe\"": "tests.tickets",
		"retries = 2":         "tests.retries",
	} {
		c := Default()
		err := Parse(&c, "[tests]\n"+text+"\n")
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want an error naming %s", text, err, want)
		}
		if c.Tests.Timeout != 30*time.Minute || c.Tests.MaxFindings != 10 {
			t.Errorf("%s: %+v", text, c.Tests)
		}
	}
}

// TestTestsSettings: the keys are listed read only, with their defaults and values.
func TestTestsSettings(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	c := Default()
	if err := Parse(&c, "[tests]\ntimeout = \"1h\"\ntickets = true\nmax_findings = 3\n"); err != nil {
		t.Fatal(err)
	}
	byKey := map[string]Setting{}
	for _, s := range Settings(c) {
		byKey[s.Key] = s
	}
	for k, want := range map[string][2]string{
		"tests.timeout":      {"30m", "1h"},
		"tests.tickets":      {"false", "true"},
		"tests.max_findings": {"10", "3"},
	} {
		s, ok := byKey[k]
		if !ok {
			t.Errorf("%s not listed", k)
			continue
		}
		if s.Default != want[0] || s.Value != want[1] || s.Editable || s.Group != GroupReadOnly || s.How == "" {
			t.Errorf("%s: %+v, want default %q value %q", k, s, want[0], want[1])
		}
	}
	if err := Validate("tests.max_findings", "3", 0); err == nil || !strings.Contains(err.Error(), "cannot be changed") {
		t.Errorf("validate: %v", err)
	}
}
