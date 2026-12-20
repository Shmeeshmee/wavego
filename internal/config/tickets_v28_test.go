package config

import (
	"slices"
	"strings"
	"testing"
)

// TestTicketsDefaults: [tickets] absent gives the defaults of SPEC L1 and L5, with tickets off.
func TestTicketsDefaults(t *testing.T) {
	c := Default()
	if err := Parse(&c, ""); err != nil {
		t.Fatal(err)
	}
	tk := c.Tickets
	if len(tk.Repos) != 0 || len(tk.Trusted) != 0 || tk.Label != "wavego" || tk.MergeLabel != "wavego:merge" ||
		tk.MaxLines != 400 || tk.MaxRuns != 3 || tk.PlanModel != "" || tk.PlanEffort != "" {
		t.Errorf("defaults %+v", tk)
	}
	want := []string{"**/migrations/**", "**/*migration*", "**/*.sql", ".github/**", "**/auth/**", "**/*auth*.go",
		"**/*secret*", "**/.env*", "**/Dockerfile*", "**/docker-compose*", "go.mod", "go.sum", "package.json",
		"package-lock.json", "pubspec.yaml"}
	if !slices.Equal(tk.Sensitive, want) {
		t.Errorf("sensitive %q", tk.Sensitive)
	}
	tk.Sensitive[0] = "changed"
	if Default().Tickets.Sensitive[0] != "**/migrations/**" {
		t.Error("Default shares its sensitive list")
	}
}

// TestTicketsParse: every key is read; a repository not in mcp.allow_repos is an error naming it.
func TestTicketsParse(t *testing.T) {
	c := Default()
	err := Parse(&c, `[mcp]
allow_repos = ["/src/app"]
[tickets]
repos = ["/src/app/"]
label = "todo"
merge_label = "todo:merge"
trusted = ["@owner", "other"]
max_lines = 100
sensitive = ["db/**"]
plan_model = "some-model"
plan_effort = "high"
max_runs = 1
`)
	if err != nil {
		t.Fatal(err)
	}
	tk := c.Tickets
	if !slices.Equal(tk.Repos, []string{"/src/app"}) || tk.Label != "todo" || tk.MergeLabel != "todo:merge" ||
		!slices.Equal(tk.Trusted, []string{"owner", "other"}) || tk.MaxLines != 100 || !slices.Equal(tk.Sensitive, []string{"db/**"}) ||
		tk.PlanModel != "some-model" || tk.PlanEffort != "high" || tk.MaxRuns != 1 {
		t.Errorf("parsed %+v", tk)
	}

	c = Default()
	err = Parse(&c, "[mcp]\nallow_repos = [\"/src/app\"]\n[tickets]\nrepos = [\"/src/app\", \"/src/other\"]\n")
	if err == nil || !strings.Contains(err.Error(), "/src/other is not in mcp.allow_repos") || strings.Contains(err.Error(), "/src/app ") {
		t.Errorf("allow-list error: %v", err)
	}
	for text, want := range map[string]string{
		"[tickets]\nrepos = [\"rel\"]\n":        "not an absolute path",
		"[tickets]\nlabel = \"\"\n":             "tickets.label is empty",
		"[tickets]\nmerge_label = \"wavego\"\n": "different names",
		"[tickets]\nmax_lines = 0\n":            "tickets.max_lines = 0",
		"[tickets]\nmax_runs = -1\n":            "tickets.max_runs = -1",
		"[tickets]\nplan_effort = \"huge\"\n":   "tickets.plan_effort",
		"[tickets]\nplan_model = \" \"\n":       "tickets.plan_model is empty",
		"[tickets]\nunknown = 1\n":              "unknown key tickets.unknown",
	} {
		c := Default()
		if err := Parse(&c, text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", text, err, want)
		}
	}
}

// TestTicketsSettings: every tickets key is on the Settings page, read only.
func TestTicketsSettings(t *testing.T) {
	n := 0
	for _, s := range Settings(Default()) {
		if strings.HasPrefix(s.Key, "tickets.") {
			n++
			if s.Editable {
				t.Errorf("%s is editable", s.Key)
			}
		}
		if s.Key == "tickets.max_lines" && s.Value != "400" {
			t.Errorf("max_lines shows %q", s.Value)
		}
	}
	if n != 16 { // 10, and the 6 Jira keys of v2.15
		t.Errorf("%d tickets settings, want 16", n)
	}
}
