package config

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestContainersDefaultsAndFile(t *testing.T) {
	want := Containers{Mode: "check", Max: 0, Wait: 4 * time.Minute, Idle: 3 * time.Minute, Start: 2 * time.Minute}
	c := Default()
	if c.Containers != want {
		t.Fatalf("defaults %+v", c.Containers)
	}
	if c.Memory.BareEstimate != 1<<30 {
		t.Fatalf("memory.bare_estimate %d", c.Memory.BareEstimate)
	}
	text := "[containers]\nmode = \"session\"\nmax = 3\nwait = \"90s\"\nidle = \"5m\"\nstart = \"4m\"\n"
	if err := Parse(&c, text); err != nil {
		t.Fatal(err)
	}
	if got := (Containers{Mode: "session", Max: 3, Wait: 90 * time.Second, Idle: 5 * time.Minute, Start: 4 * time.Minute}); c.Containers != got {
		t.Fatalf("file %+v", c.Containers)
	}
}

// TestContainersBounds: the page and the file take the same values of each setting.
func TestContainersBounds(t *testing.T) {
	for _, b := range []struct {
		key     string
		ok, bad []string
		says    string
	}{
		{"containers.mode", []string{"check", "session"}, []string{"", "plan"}, "check, session"},
		{"containers.max", []string{"0", "1", "16"}, []string{"-1", "17"}, "from 0 to 16"},
		{"containers.wait", []string{"30s", "4m", "9m"}, []string{"0", "29s", "541s"}, "from 30s to 9m"},
		{"containers.idle", []string{"10s", "3m", "30m"}, []string{"0", "9s", "31m"}, "from 10s to 30m"},
		{"containers.start", []string{"10s", "2m", "30m"}, []string{"0", "9s", "31m"}, "from 10s to 30m"},
	} {
		parse := func(v string) error {
			if b.key != "containers.max" {
				v = `"` + v + `"`
			}
			c := Default()
			return Parse(&c, "[containers]\n"+strings.TrimPrefix(b.key, "containers.")+" = "+v+"\n")
		}
		for _, v := range b.ok {
			if err := Validate(b.key, v, 0); err != nil {
				t.Errorf("Validate(%s, %q): %v", b.key, v, err)
			}
			if err := parse(v); err != nil {
				t.Errorf("file %s = %q: %v", b.key, v, err)
			}
			p := filepath.Join(t.TempDir(), "config.toml")
			if err := Set(p, map[string]string{b.key: v}); err != nil {
				t.Errorf("Set(%s, %q): %v", b.key, v, err)
			}
		}
		for _, v := range b.bad {
			if err := Validate(b.key, v, 0); err == nil || !strings.Contains(err.Error(), b.says) {
				t.Errorf("Validate(%s, %q) = %v, want %q", b.key, v, err, b.says)
			}
			if err := parse(v); err == nil || !strings.Contains(err.Error(), b.key) || !strings.Contains(err.Error(), b.says) {
				t.Errorf("file %s = %q: %v, want %q", b.key, v, err, b.says)
			}
		}
	}
	for _, s := range Settings(Default()) {
		if strings.HasPrefix(s.Key, "containers.") && (!s.Editable || s.Group != GroupChecks) {
			t.Errorf("%s: editable %v in %q", s.Key, s.Editable, s.Group)
		}
	}
}
