package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestStallDefaults: run.stall_timeout is 15m and run.timeout 4h by default, both on the Settings page with
// their bounds (v2.5 SPEC §2).
func TestStallDefaults(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	c := Default()
	if c.Run.StallTimeout != 15*time.Minute || c.Run.Timeout != 4*time.Hour || len(c.Warnings) != 0 {
		t.Fatalf("defaults %s %s %v", c.Run.StallTimeout, c.Run.Timeout, c.Warnings)
	}
	want := map[string]Setting{
		"run.stall_timeout": {Group: GroupTimeouts, Default: "15m", Min: "1m", Max: "2h"},
		"run.timeout":       {Group: GroupTimeouts, Default: "4h", Min: "10m", Max: "24h"},
	}
	for _, s := range Settings(c) {
		w, ok := want[s.Key]
		if !ok {
			continue
		}
		delete(want, s.Key)
		if s.Group != w.Group || s.Default != w.Default || s.Value != w.Default || s.Min != w.Min || s.Max != w.Max ||
			s.Kind != "duration" || !s.Editable {
			t.Errorf("%s: %+v", s.Key, s)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing %v", want)
	}
	for _, k := range StallAliases {
		for _, s := range Settings(c) {
			if s.Key == k {
				t.Errorf("%s is still a setting", k)
			}
		}
	}
}

// TestStallBounds: the Settings page takes run.stall_timeout from 1m to 2h and run.timeout from 10m to 24h.
func TestStallBounds(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	cases := []struct {
		key, v string
		ok     bool
	}{
		{"run.stall_timeout", "1m", true}, {"run.stall_timeout", "2h", true}, {"run.stall_timeout", "15m", true},
		{"run.stall_timeout", "59s", false}, {"run.stall_timeout", "2h1m", false}, {"run.stall_timeout", "soon", false},
		{"run.timeout", "10m", true}, {"run.timeout", "24h", true}, {"run.timeout", "4h", true},
		{"run.timeout", "9m", false}, {"run.timeout", "25h", false},
		{"run.idle_timeout", "20m", false}, {"run.idle_tool_limit", "90m", false},
	}
	for _, c := range cases {
		if err := Validate(c.key, c.v, 0); (err == nil) != c.ok {
			t.Errorf("Validate %s = %s: %v", c.key, c.v, err)
		}
	}
	if err := Validate("run.stall_timeout", "3h", 0); err == nil || !strings.Contains(err.Error(), "from 1m to 2h") {
		t.Errorf("3h: %v", err)
	}
	if err := Validate("run.timeout", "5m", 0); err == nil || !strings.Contains(err.Error(), "from 10m to 24h") {
		t.Errorf("5m: %v", err)
	}
	// The config file takes any duration above 0, so that a test can make them short.
	c := Default()
	if err := Parse(&c, "[run]\nstall_timeout = \"5s\"\ntimeout = \"30s\"\n"); err != nil ||
		c.Run.StallTimeout != 5*time.Second || c.Run.Timeout != 30*time.Second {
		t.Fatalf("%v %s %s", err, c.Run.StallTimeout, c.Run.Timeout)
	}
	for _, v := range []string{"0s", "-1m", "soon"} {
		c := Default()
		if err := Parse(&c, "[run]\nstall_timeout = \""+v+"\"\n"); err == nil || !strings.Contains(err.Error(), "run.stall_timeout") {
			t.Errorf("%s: %v", v, err)
		}
		if c.Run.StallTimeout != 15*time.Minute {
			t.Errorf("%s: changed to %s", v, c.Run.StallTimeout)
		}
	}
}

// TestStallAliases: run.idle_timeout and run.idle_tool_limit are read as run.stall_timeout, each with one
// warning; run.stall_timeout wins over both, and idle_timeout over idle_tool_limit.
func TestStallAliases(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	cases := []struct {
		name, text string
		stall      time.Duration
		warned     []string // the keys warned about, in order
		taken      string   // the alias whose value was taken; "" for none
	}{
		{"idle_timeout", "[run]\nidle_timeout = \"25m\"\n", 25 * time.Minute, []string{"run.idle_timeout"}, "run.idle_timeout"},
		{"idle_tool_limit", "[run]\nidle_tool_limit = \"2h\"\n", 2 * time.Hour, []string{"run.idle_tool_limit"}, "run.idle_tool_limit"},
		{"both", "[run]\nidle_tool_limit = \"2h\"\nidle_timeout = \"25m\"\n", 25 * time.Minute,
			[]string{"run.idle_timeout", "run.idle_tool_limit"}, "run.idle_timeout"},
		{"new wins", "[run]\nstall_timeout = \"10m\"\nidle_timeout = \"25m\"\nidle_tool_limit = \"2h\"\n", 10 * time.Minute,
			[]string{"run.idle_timeout", "run.idle_tool_limit"}, ""},
		{"none", "[run]\nstall_timeout = \"10m\"\n", 10 * time.Minute, nil, ""},
	}
	for _, tc := range cases {
		c := Default()
		if err := Parse(&c, tc.text); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if c.Run.StallTimeout != tc.stall {
			t.Errorf("%s: stall %s, want %s", tc.name, c.Run.StallTimeout, tc.stall)
		}
		if len(c.Warnings) != len(tc.warned) {
			t.Fatalf("%s: warnings %q", tc.name, c.Warnings)
		}
		for i, k := range tc.warned {
			w := c.Warnings[i]
			if !strings.HasPrefix(w, k+" ") || !strings.Contains(w, "stall_timeout") {
				t.Errorf("%s: warning %q", tc.name, w)
			}
			if taken := strings.Contains(w, "read as run.stall_timeout"); taken != (k == tc.taken) {
				t.Errorf("%s: warning %q, taken %v", tc.name, w, taken)
			}
		}
	}
	// The old fields keep their values, as v2.4 read them.
	c := Default()
	if err := Parse(&c, "[run]\nidle_timeout = \"25m\"\nidle_tool_limit = \"2h\"\n"); err != nil ||
		c.Run.IdleTimeout != 25*time.Minute || c.Run.IdleToolLimit != 2*time.Hour {
		t.Fatalf("%v %s %s", err, c.Run.IdleTimeout, c.Run.IdleToolLimit)
	}
	// A bad alias is one error under its own name, and changes nothing.
	c = Default()
	err := Parse(&c, "[run]\nidle_timeout = \"soon\"\n")
	if err == nil || strings.Count(err.Error(), "run.idle_timeout") != 1 || c.Run.StallTimeout != 15*time.Minute {
		t.Fatalf("%v %s", err, c.Run.StallTimeout)
	}
	// Through a file, as wavego loads it.
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte("[run]\nidle_timeout = \"10s\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err = LoadFile(p)
	if err != nil || c.Run.StallTimeout != 10*time.Second || len(c.Warnings) != 1 {
		t.Fatalf("%v %s %q", err, c.Run.StallTimeout, c.Warnings)
	}
}
