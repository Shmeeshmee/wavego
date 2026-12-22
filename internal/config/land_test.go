package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestV14Defaults(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	c := Default()
	want := Land{Reviewers: []string{}, Merge: "squash", DeleteBranch: true, CITimeout: 30 * time.Minute, Rounds: 2, BotComments: true,
		CIBlocked: "local", LocalTimeout: 30 * time.Minute, CopilotWait: 15 * time.Minute, RerunFailed: 1, BaseWait: 2 * time.Hour, BasePoll: 5 * time.Minute, MergeByRepo: map[string]string{}}
	if !reflect.DeepEqual(c.Land, want) {
		t.Fatalf("land %+v", c.Land)
	}
	if c.Memory.BareEstimate != 2<<30 {
		t.Fatalf("memory.bare_estimate %d", c.Memory.BareEstimate)
	}
}

func TestV14FileOverrides(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	p := filepath.Join(t.TempDir(), "config.toml")
	text := `
[memory]
bare_estimate = "1.5G"
[land]
reviewers = ["octo-user", "@second-user", " "]
merge = "rebase"
delete_branch = false
ci_timeout = "1h"
rounds = 3
bot_comments = false
`
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := LoadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	want := Land{Reviewers: []string{"octo-user", "second-user"}, Merge: "rebase", DeleteBranch: false, CITimeout: time.Hour, Rounds: 3, BotComments: false,
		CIBlocked: "local", LocalTimeout: 30 * time.Minute, CopilotWait: 15 * time.Minute, RerunFailed: 1, BaseWait: 2 * time.Hour, BasePoll: 5 * time.Minute, MergeByRepo: map[string]string{}}
	if !reflect.DeepEqual(c.Land, want) {
		t.Fatalf("land %+v", c.Land)
	}
	if c.Memory.BareEstimate != 3<<29 {
		t.Fatalf("memory.bare_estimate %d", c.Memory.BareEstimate)
	}
	// A partial table keeps the other defaults.
	c = Default()
	if err := Parse(&c, "[land]\nmerge = \"merge\"\n"); err != nil || c.Land.Merge != "merge" || c.Land.Rounds != 2 || !c.Land.DeleteBranch {
		t.Fatalf("partial: %v %+v", err, c.Land)
	}
}

func TestV14BadValues(t *testing.T) {
	for text, want := range map[string]string{
		"[land]\nmerge = \"force\"\n":         "land.merge = \"force\": use squash, merge, rebase",
		"[land]\nrounds = 0\n":                "land.rounds = 0: must be at least 1",
		"[land]\nci_timeout = \"soon\"\n":     "land.ci_timeout",
		"[land]\nreviewers = \"octo-user\"\n": "line 2: land.reviewers takes",
		"[land]\nauto = true\n":               "unknown key land.auto",
		"[memory]\nbare_estimate = \"0\"\n":   "memory.bare_estimate",
	} {
		c := Default()
		if err := Parse(&c, text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v; want %q", text, err, want)
		}
	}
}
