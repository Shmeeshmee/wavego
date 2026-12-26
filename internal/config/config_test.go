package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestDefaults(t *testing.T) {
	t.Setenv("WAVEGO_HOME", "/tmp/wg-home")
	t.Setenv("WAVE_CLAUDE", "")
	c := Default()
	if c.Home != "/tmp/wg-home" || c.Claude != "claude" {
		t.Fatalf("home %q claude %q", c.Home, c.Claude)
	}
	if c.Memory.Reserve != 6<<30 || c.Memory.DefaultEstimate != 6<<30 || c.Memory.MaxSessions != 4 || !c.Memory.Cap {
		t.Fatalf("memory %+v", c.Memory)
	}
	if c.Run.Max != 3 || c.Run.Timeout != 4*time.Hour || c.Run.StallTimeout != 15*time.Minute || c.Run.IdleTimeout != 20*time.Minute ||
		c.Run.Model != "" || c.Run.Effort != "" {
		t.Fatalf("run %+v", c.Run)
	}
	if c.Serve.Addr != "127.0.0.1:7878" || c.Retention.ReadDays != 7 || c.Retention.UnreadDays != 30 {
		t.Fatalf("serve %+v retention %+v", c.Serve, c.Retention)
	}
	if c.MCP.AllowRepos == nil || len(c.MCP.AllowRepos) != 0 {
		t.Fatalf("mcp %+v", c.MCP)
	}
	if c.Run.MCP != "none" || c.Run.BriefWarn != 24*1024 {
		t.Fatalf("run mcp %q brief_warn %d", c.Run.MCP, c.Run.BriefWarn)
	}
	if c.Purge != (Purge{Transcripts: "finish", Plan: "finish", Branches: true, ClaudeTranscripts: true}) {
		t.Fatalf("purge %+v", c.Purge)
	}
}

func TestEnv(t *testing.T) {
	t.Setenv("WAVE_CLAUDE", "/x/fakeclaude")
	t.Setenv("WAVEGO_HOME", "")
	t.Setenv("HOME", "/home/someone")
	c := Default()
	if c.Claude != "/x/fakeclaude" {
		t.Fatalf("claude %q", c.Claude)
	}
	if c.Home != "/home/someone/.local/share/wavego" {
		t.Fatalf("home %q", c.Home)
	}
	t.Setenv("WAVEGO_CONFIG", "/x/c.toml")
	if Path() != "/x/c.toml" {
		t.Fatal(Path())
	}
}

func TestLoadFile(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	dir := t.TempDir()
	p := filepath.Join(dir, "config.toml")
	text := `
[memory]
reserve = "8G"
default_estimate = "1.5G"
max_sessions = 2
cap = false
[run]
max = 5
timeout = "2h"
idle_timeout = "15m"
model = "claude-sonnet-x"
effort = "high"
mcp = "inherit"
brief_warn = "32K"
[serve]
addr = "127.0.0.1:9000"
[retention]
read_days = 1
unread_days = 2
[mcp]
allow_repos = ["/a", "/b"]
[purge]
transcripts = "read"
plan = "keep"
branches = false
claude_transcripts = false
[limits]
backoff = "5m"
backoff_max = "2h"
`
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WAVEGO_CONFIG", p)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	want := Memory{Reserve: 8 << 30, DefaultEstimate: 3 << 29, MaxSessions: 2, Cap: false, Floor: 2 << 30, BareEstimate: 1 << 30} // floor, bare_estimate: the defaults
	if c.Memory != want {
		t.Fatalf("memory %+v", c.Memory)
	}
	if !reflect.DeepEqual(c.Run, Run{Max: 5, Timeout: 2 * time.Hour, StallTimeout: 15 * time.Minute, IdleTimeout: 15 * time.Minute, IdleToolLimit: 90 * time.Minute, Model: "claude-sonnet-x", Effort: "high",
		MCP: "inherit", BriefWarn: 32 << 10, InlineFile: 12 << 10, InlineTotal: 60 << 10, Path: []string{},
		TurnBudgetMargin: 1.5, TurnTooBig: 60, Cache: "5m"}) {
		t.Fatalf("run %+v", c.Run)
	}
	if c.Serve.Addr != "127.0.0.1:9000" || c.Retention != (Retention{ReadDays: 1, UnreadDays: 2, Plans: 720 * time.Hour, Questions: 336 * time.Hour}) || strings.Join(c.MCP.AllowRepos, ",") != "/a,/b" {
		t.Fatalf("%+v", c)
	}
	if c.Purge != (Purge{Transcripts: "read", Plan: "keep", Branches: false, ClaudeTranscripts: false}) {
		t.Fatalf("purge %+v", c.Purge)
	}
	if c.Limits != (Limits{Backoff: 5 * time.Minute, BackoffMax: 2 * time.Hour}) {
		t.Fatalf("limits %+v", c.Limits)
	}
}

func TestLoadPartialAndMissing(t *testing.T) {
	dir := t.TempDir()
	c, err := LoadFile(filepath.Join(dir, "none.toml"))
	if err != nil || c.Run.Max != 3 {
		t.Fatalf("missing file: %v %+v", err, c.Run)
	}
	p := filepath.Join(dir, "c.toml")
	os.WriteFile(p, []byte("[run]\nmax = 1\n"), 0o644)
	c, err = LoadFile(p)
	if err != nil || c.Run.Max != 1 || c.Run.Effort != "" || c.Memory.MaxSessions != 4 {
		t.Fatalf("partial: %v %+v", err, c)
	}
}

func TestBadValues(t *testing.T) {
	cases := map[string]string{
		"bad size":         "[memory]\nreserve = \"lots\"\n",
		"zero size":        "[memory]\ndefault_estimate = \"0G\"\n",
		"sessions":         "[memory]\nmax_sessions = 0\n",
		"max":              "[run]\nmax = 0\n",
		"duration":         "[run]\ntimeout = \"ninety\"\n",
		"negative":         "[run]\nidle_timeout = \"-5m\"\n",
		"effort":           "[run]\neffort = \"bogus\"\n",
		"model":            "[run]\nmodel = \"\"\n",
		"addr":             "[serve]\naddr = \"nowhere\"\n",
		"days":             "[retention]\nread_days = -1\n",
		"unknown key":      "[run]\nmaxx = 3\n",
		"unknown table":    "[other]\na = 1\n",
		"wrong type":       "[run]\nmax = \"3\"\n",
		"not toml":         "[run\n",
		"wrong type array": "[mcp]\nallow_repos = \"/a\"\n",
		"run mcp":          "[run]\nmcp = \"all\"\n",
		"brief_warn":       "[run]\nbrief_warn = \"big\"\n",
		"transcripts":      "[purge]\ntranscripts = \"never\"\n",
		"purge plan":       "[purge]\nplan = \"read\"\n",
		"purge branches":   "[purge]\nbranches = \"yes\"\n",
	}
	for name, text := range cases {
		t.Run(name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "c.toml")
			os.WriteFile(p, []byte(text), 0o644)
			if _, err := LoadFile(p); err == nil {
				t.Fatalf("no error for %q", text)
			} else if !strings.Contains(err.Error(), p) {
				t.Fatalf("error does not name the file: %v", err)
			}
		})
	}
}

func TestParseSize(t *testing.T) {
	good := map[string]int64{
		"6G": 6 << 30, "6g": 6 << 30, "6GB": 6 << 30, "6GiB": 6 << 30, "512M": 512 << 20, "1.5G": 3 << 29,
		"4096": 4096, "2K": 2048, "1T": 1 << 40, " 3G ": 3 << 30, "0": 0,
	}
	for s, want := range good {
		got, err := ParseSize(s)
		if err != nil || got != want {
			t.Errorf("ParseSize(%q) = %d, %v; want %d", s, got, err, want)
		}
	}
	for _, s := range []string{"", "G", "x", "-1G", "6Q", "NaN", "1e30T"} {
		if _, err := ParseSize(s); err == nil {
			t.Errorf("ParseSize(%q): no error", s)
		}
	}
	for n, want := range map[int64]string{6 << 30: "6G", 3 << 29: "1.5G", 512 << 20: "512M", 100: "100", 2048: "2K"} {
		if got := FormatSize(n); got != want {
			t.Errorf("FormatSize(%d) = %q; want %q", n, got, want)
		}
	}
}

func TestParseDuration(t *testing.T) {
	good := map[string]time.Duration{
		"90m": 90 * time.Minute, "2h": 2 * time.Hour, "1h30m": 90 * time.Minute, "1d": 24 * time.Hour, "45s": 45 * time.Second,
	}
	for s, want := range good {
		got, err := ParseDuration(s)
		if err != nil || got != want {
			t.Errorf("ParseDuration(%q) = %v, %v; want %v", s, got, err, want)
		}
	}
	for _, s := range []string{"", "90", "m", "-5m", "xd", "soon"} {
		if _, err := ParseDuration(s); err == nil {
			t.Errorf("ParseDuration(%q): no error", s)
		}
	}
}

func TestLimitsDefaultsAndBadValues(t *testing.T) {
	c := Default()
	if c.Limits != (Limits{Backoff: 15 * time.Minute, BackoffMax: time.Hour}) || !c.Purge.ClaudeTranscripts {
		t.Fatalf("limits %+v purge %+v", c.Limits, c.Purge)
	}
	for name, text := range map[string]string{
		"bad backoff":     "[limits]\nbackoff = \"soon\"\n",
		"zero backoff":    "[limits]\nbackoff = \"0m\"\n",
		"max below":       "[limits]\nbackoff = \"2h\"\n",
		"max type":        "[limits]\nbackoff_max = 3\n",
		"transcripts str": "[purge]\nclaude_transcripts = \"yes\"\n",
	} {
		c := Default()
		if err := Parse(&c, text); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	c = Default()
	if err := Parse(&c, "[limits]\nbackoff = \"1h\"\nbackoff_max = \"1h\"\n"); err != nil || c.Limits.Backoff != time.Hour {
		t.Fatalf("%v %+v", err, c.Limits)
	}
}

// TestV13Keys shows the defaults of the v1.3 keys and that each one parses.
func TestV13Keys(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	c := Default()
	if c.Memory.Floor != 2<<30 || c.Memory.RequireCap || !c.Notify.Desktop || c.Notify.Command != "" ||
		c.Run.Budget != 0 || c.MCP.AllowParents == nil || len(c.MCP.AllowParents) != 0 {
		t.Fatalf("defaults: memory %+v notify %+v run.budget %v mcp %+v", c.Memory, c.Notify, c.Run.Budget, c.MCP)
	}
	text := `
[memory]
floor = "3G"
require_cap = true
[run]
budget = 12.5
[mcp]
allow_parents = ["/home/user/code"]
[notify]
desktop = false
command = "notify-me --run"
`
	if err := Parse(&c, text); err != nil {
		t.Fatal(err)
	}
	if c.Memory.Floor != 3<<30 || !c.Memory.RequireCap || c.Notify.Desktop || c.Notify.Command != "notify-me --run" ||
		c.Run.Budget != 12.5 || strings.Join(c.MCP.AllowParents, ",") != "/home/user/code" {
		t.Fatalf("parsed: memory %+v notify %+v run.budget %v mcp %+v", c.Memory, c.Notify, c.Run.Budget, c.MCP)
	}
	if err := Parse(&c, "[run]\nbudget = 25\n"); err != nil || c.Run.Budget != 25 {
		t.Fatalf("integer budget: %v %v", err, c.Run.Budget)
	}
	for text, want := range map[string]string{
		"[run]\nbudget = -1\n":         "run.budget = -1",
		"[run]\nbudget = \"lots\"\n":   "line 2: run.budget takes a number, not a string",
		"[memory]\nfloor = \"none\"\n": "memory.floor",
		"[notify]\ndesktop = 1\n":      "line 2: notify.desktop takes a boolean",
		"[run]\nmax = 2.5\n":           "line 2: a float (2.5) is not supported for run.max",
	} {
		c := Default()
		if err := Parse(&c, text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v; want %q", text, err, want)
		}
	}
}
