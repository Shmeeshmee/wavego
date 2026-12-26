package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// The keys of SPEC §6, by group; the rest of the config file is read only too.
var specGroups = map[string][]string{
	GroupSessions: {"memory.max_sessions", "run.max", "memory.reserve", "memory.default_estimate", "memory.bare_estimate", "memory.floor", "run.inline_file", "run.inline_total", "memory.require_cap"},
	GroupModels:   {"run.model", "run.effort", "models.by_repo"},
	GroupTimeouts: {"run.timeout", "run.stall_timeout"},
	GroupBudget:   {"run.budget", "run.turn_budget_margin", "run.turn_too_big"},
	GroupNotify:   {"notify.desktop", "notify.questions"},
	GroupPage:     {"serve.refresh_live", "serve.refresh_idle"},
	GroupLand:     {"land.merge", "land.rounds", "land.ci_timeout", "land.keep_going_billing", "land.copilot_wait", "land.local_timeout", "land.delete_branch"},
	GroupChecks:   {"check.max", "check.nice", "check.procs", "containers.mode", "containers.max", "containers.wait", "containers.idle", "containers.start"},
	GroupReadOnly: {"mcp.allow_repos", "mcp.allow_parents", "notify.command", "purge.transcripts", "purge.plan", "purge.branches",
		"purge.claude_transcripts", "land.reviewers", "run.path", "serve.addr", "land.ci_blocked"},
}

func TestSettingsListsEveryKeyInItsGroup(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	c := Default()
	c.Memory.MaxSessions = 7
	c.Run.Timeout = 2 * time.Hour
	c.MCP.AllowRepos = []string{"/home/user/example-app", "/home/user/other-app"}
	list := Settings(c)
	byKey := map[string]Setting{}
	lastGroup := -1
	for _, s := range list {
		if _, dup := byKey[s.Key]; dup {
			t.Fatalf("%s listed twice", s.Key)
		}
		byKey[s.Key] = s
		g := -1
		for i, name := range Groups {
			if name == s.Group {
				g = i
			}
		}
		if g < lastGroup || g < 0 {
			t.Fatalf("%s in group %q out of order", s.Key, s.Group)
		}
		lastGroup = g
		if s.Meaning == "" || !strings.HasSuffix(s.Meaning, ".") {
			t.Errorf("%s: meaning %q", s.Key, s.Meaning)
		}
		if s.Editable == (s.Group == GroupReadOnly) {
			t.Errorf("%s: editable %v in %q", s.Key, s.Editable, s.Group)
		}
		if !s.Editable && s.How == "" {
			t.Errorf("%s: read only without a way to change it", s.Key)
		}
	}
	for group, keys := range specGroups {
		for _, k := range keys {
			if s, ok := byKey[k]; !ok || s.Group != group {
				t.Errorf("%s: group %q, want %q", k, s.Group, group)
			}
		}
	}
	// Every key of the config file is listed, but the old names of run.stall_timeout (v2.5).
	var f file
	for k := range f.fields() {
		if _, ok := byKey[k]; !ok && !slices.Contains(StallAliases, k) {
			t.Errorf("%s is not listed", k)
		}
	}
	for k, want := range map[string][2]string{
		"memory.max_sessions": {"4", "7"},
		"run.timeout":         {"4h", "2h"},
		"memory.reserve":      {"6G", "6G"},
		"serve.refresh_live":  {"3s", "3s"},
		"run.budget":          {"0", "0"},
		"land.merge":          {"squash", "squash"},
		"mcp.allow_repos":     {"", "/home/user/example-app, /home/user/other-app"},
	} {
		if s := byKey[k]; s.Default != want[0] || s.Value != want[1] {
			t.Errorf("%s: default %q value %q, want %q", k, s.Default, s.Value, want)
		}
	}
	if s := byKey["memory.max_sessions"]; s.Kind != "int" || s.Min != "1" || s.Max != "64" {
		t.Errorf("max_sessions %+v", s)
	}
	if s := byKey["land.merge"]; s.Kind != "choice" || len(s.Choices) != 3 {
		t.Errorf("land.merge %+v", s)
	}
	if !strings.Contains(byKey["mcp.allow_repos"].How, "wavego allow") || !strings.Contains(byKey["serve.addr"].How, "--addr") {
		t.Error("read-only settings do not say how to change them")
	}
}

func TestValidateBounds(t *testing.T) {
	const total = 32 << 30
	for _, c := range []struct {
		key, value string
		ok         bool
		says       string
	}{
		{"memory.max_sessions", "1", true, ""},
		{"memory.max_sessions", "64", true, ""},
		{"memory.max_sessions", "0", false, "from 1 to 64"},
		{"memory.max_sessions", "65", false, "from 1 to 64"},
		{"memory.max_sessions", "two", false, "whole number"},
		{"run.max", "64", true, ""},
		{"run.max", "65", false, "from 1 to 64"},
		{"land.rounds", "11", false, "from 1 to 10"},
		{"memory.reserve", "256M", true, ""},
		{"memory.reserve", "255M", false, "at least 256M"},
		{"memory.reserve", "32G", true, ""},
		{"memory.reserve", "33G", false, "memory of this machine"},
		{"memory.floor", "lots", false, "such as 6G"},
		{"run.timeout", "10m", true, ""},
		{"run.timeout", "24h", true, ""},
		{"run.timeout", "1d", true, ""},
		{"run.timeout", "9m", false, "from 10m to 24h"},
		{"run.timeout", "25h", false, "from 10m to 24h"},
		{"triage.timeout", "1s", true, ""},
		{"triage.timeout", "500ms", false, "from 1s to 24h"},
		{"serve.refresh_idle", "soon", false, "such as 90m"},
		{"run.budget", "0", true, ""},
		{"run.budget", "12.50", true, ""},
		{"run.budget", "10000", true, ""},
		{"run.budget", "-1", false, "dollars from 0"},
		{"run.budget", "10001", false, "dollars from 0"},
		{"run.budget", "NaN", false, "dollars from 0"},
		{"notify.desktop", "true", true, ""},
		{"notify.desktop", "false", true, ""},
		{"notify.desktop", "yes", false, "true or false"},
		{"land.merge", "rebase", true, ""},
		{"land.merge", "octopus", false, "squash, merge, rebase"},
		{"run.model", "opus", true, ""},
		{"run.model", "", true, ""},
		{"run.model", "opus or sonnet", false, "without spaces"},
		{"run.effort", "high", true, ""},
		{"run.effort", "", true, ""},
		{"run.effort", "huge", false, "takes one of low, medium"},
		{"mcp.allow_repos", "/home/user/example-app", false, "wavego allow"},
		{"purge.plan", "keep", false, "under [purge]"},
		{"memory.nonsense", "1", false, "not a setting"},
	} {
		err := Validate(c.key, c.value, total)
		if (err == nil) != c.ok {
			t.Errorf("%s = %q: %v", c.key, c.value, err)
			continue
		}
		if err != nil && (!strings.Contains(err.Error(), c.says) || !strings.HasSuffix(err.Error(), ".")) {
			t.Errorf("%s = %q: %q does not say %q in a sentence", c.key, c.value, err, c.says)
		}
	}
	if err := Validate("memory.reserve", "1T", 0); err != nil {
		t.Errorf("without the machine's memory there is no upper bound: %v", err)
	}
}

const settingsFile = "# wavego config\n\n[memory]\nmax_sessions = 4 # four at once\nreserve = \"6G\"\n\n# the run\n[run]\ntimeout = \"60m\"\r\n\n[mcp]\nallow_repos = [\n  \"/home/user/example-app\", # mine\n]\n# end"

func TestSetChangesOnlyTheKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(settingsFile), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Set(path, map[string]string{"memory.max_sessions": "2"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	want := strings.Replace(settingsFile, "max_sessions = 4 # four", "max_sessions = 2 # four", 1)
	if string(b) != want {
		t.Fatalf("file:\n%q\nwant\n%q", b, want)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
	// A missing key goes after its table's last key; a missing table goes at the end.
	if err := Set(path, map[string]string{"run.stall_timeout": "30m", "land.merge": "rebase", "land.rounds": "3", "notify.desktop": "false", "run.budget": "12.5"}); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(path)
	want = strings.Replace(want, "timeout = \"60m\"\r\n", "timeout = \"60m\"\r\nbudget = 12.5\nstall_timeout = \"30m\"\n", 1) +
		"\n\n[land]\nmerge = \"rebase\"\nrounds = 3\n\n[notify]\ndesktop = false\n"
	if string(b) != want {
		t.Fatalf("file:\n%q\nwant\n%q", b, want)
	}
	c, err := LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.Memory.MaxSessions != 2 || c.Run.StallTimeout != 30*time.Minute || c.Land.Merge != "rebase" || c.Land.Rounds != 3 ||
		c.Notify.Desktop || c.Run.Budget != 12.5 || len(c.MCP.AllowRepos) != 1 {
		t.Fatalf("loaded %+v", c)
	}
}

func TestSetCreatesAMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wavego", "config.toml")
	if err := Set(path, map[string]string{"serve.refresh_live": "5s"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if string(b) != "[serve]\nrefresh_live = \"5s\"\n" {
		t.Fatalf("file %q", b)
	}
}

func TestSetRefusesAResultThatDoesNotLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(settingsFile), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, v := range []map[string]string{
		{"memory.max_sessions": "0"},            // loads only with 1 or more
		{"limits.backoff": "2h"},                // above backoff_max
		{"memory.max_sessions": "many"},         // not a number
		{"run.nonsense": "1"},                   // not a key
		{"mcp.allow_repos": "/home/user/other"}, // a list
	} {
		err := Set(path, v)
		if err == nil {
			t.Errorf("%v was written", v)
		}
		if b, _ := os.ReadFile(path); string(b) != settingsFile {
			t.Fatalf("%v changed the file:\n%s", v, b)
		}
	}
	if err := Set(path, map[string]string{"memory.max_sessions": "0"}); !errors.Is(err, ErrWouldNotLoad) {
		t.Errorf("err %v", err)
	}
	// A file that does not read is left alone too.
	bad := "[run\nmax = 2\n"
	_ = os.WriteFile(path, []byte(bad), 0o644)
	if err := Set(path, map[string]string{"run.max": "3"}); err == nil {
		t.Error("a broken file was rewritten")
	}
	if b, _ := os.ReadFile(path); string(b) != bad {
		t.Fatalf("file %q", b)
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Errorf("left %d files in the folder", len(entries))
	}
}

func TestSetTwoWritersAtOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(settingsFile), 0o644); err != nil {
		t.Fatal(err)
	}
	keys := []string{"run.max", "land.rounds", "memory.max_sessions", "land.merge", "run.timeout", "notify.desktop"}
	vals := []string{"5", "4", "3", "merge", "2h", "false"}
	for round := 0; round < 5; round++ {
		var wg sync.WaitGroup
		errs := make(chan error, len(keys))
		for i := range keys {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				errs <- Set(path, map[string]string{keys[i]: vals[i]})
			}(i)
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	c, err := LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := fmt.Sprintln(c.Run.Max, c.Land.Rounds, c.Memory.MaxSessions, c.Land.Merge, c.Run.Timeout, c.Notify.Desktop)
	if got != "5 4 3 merge 2h0m0s false\n" {
		t.Fatalf("got %s", got)
	}
	b, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(b), "# wavego config\n") || strings.Count(string(b), "[run]") != 1 || !strings.Contains(string(b), "# four at once") {
		t.Fatalf("file:\n%s", b)
	}
}

func TestFormatDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{90 * time.Minute: "1h30m", 2 * time.Hour: "2h", 3 * time.Second: "3s", 20 * time.Minute: "20m", 24 * time.Hour: "24h"} {
		if got := FormatDuration(d); got != want {
			t.Errorf("%v: %q", d, got)
		}
		if back, err := ParseDuration(FormatDuration(d)); err != nil || back != d {
			t.Errorf("%v: read back %v %v", d, back, err)
		}
	}
}
