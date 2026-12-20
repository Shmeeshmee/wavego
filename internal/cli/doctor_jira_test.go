package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/jira"
)

// jiraDoctorEnv is okEnv with one Jira repository, its token file written with mode, and a fake Jira that
// accepts the token good, knows the project APP and fails every call when down is set.
func jiraDoctorEnv(t *testing.T, mode os.FileMode, token string, down bool) (doctorEnv, *int) {
	t.Helper()
	env, _ := okEnv(t)
	file := filepath.Join(t.TempDir(), "jira-token")
	if mode != 0 {
		if err := os.WriteFile(file, []byte(token), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(file, mode); err != nil {
			t.Fatal(err)
		}
	}
	env.Cfg.Tickets.Repos = []string{"/home/user/src/app", "/home/user/src/lib"}
	env.Cfg.Tickets.JiraProjects = map[string]string{"/home/user/src/app": "APP"}
	env.Cfg.Tickets.JiraSite, env.Cfg.Tickets.JiraEmail = "https://example.atlassian.net", "name@example.com"
	env.Cfg.Tickets.JiraTokenFile = file
	env.Getenv = func(string) string { return "" }
	calls := 0
	env.JiraCheck = func(_ context.Context, c jira.Config) (jira.CheckResult, error) {
		calls++
		switch {
		case down:
			return jira.CheckResult{}, errors.New("jira: GET /rest/api/3/myself: dial tcp: no such host")
		case c.Token != "good":
			return jira.CheckResult{}, errors.New("jira: GET /rest/api/3/myself: 401 Unauthorized")
		case c.Project != "" && c.Project != "APP":
			return jira.CheckResult{}, errors.New("jira: GET /rest/api/3/project/" + c.Project + ": 404 Not Found")
		}
		return jira.CheckResult{AccountID: "acc-1", Name: "Test User", ProjectName: "App"}, nil
	}
	return env, &calls
}

// TestDoctorJiraNone: no jira line, and nothing asked of Jira, when no repository uses Jira.
func TestDoctorJiraNone(t *testing.T) {
	env, calls := jiraDoctorEnv(t, 0o600, "good", false)
	env.Cfg.Tickets.JiraProjects = map[string]string{}
	for _, l := range doctor(env) {
		if l.Item == "jira" {
			t.Errorf("a jira line: %+v", l)
		}
	}
	if *calls != 0 {
		t.Errorf("Jira asked %d times", *calls)
	}
}

// TestDoctorJiraCases: the token file's mode, the token, the site and each project, each with what to do.
func TestDoctorJiraCases(t *testing.T) {
	cases := []struct {
		name    string
		mode    os.FileMode
		token   string
		env     string
		down    bool
		project string
		level   string
		want    []string
	}{
		{"ok", 0o600, "good", "", false, "APP", levelOK, []string{"has mode 0600",
			"https://example.atlassian.net answers and the token of name@example.com is valid (Test User)",
			"project APP of /home/user/src/app exists"}},
		{"loose file", 0o644, "good", "", false, "APP", levelFailed, []string{"may be read by others (mode 0644): run chmod 600 ",
			"the site and the projects are not checked without a token"}},
		{"loose file, token in the variable", 0o644, "good", "good", false, "APP", levelFailed, []string{"run chmod 600 ",
			"project APP of /home/user/src/app exists"}},
		{"no token", 0, "", "", false, "APP", levelFailed, []string{"does not exist; run wavego tickets jira login"}},
		{"variable only", 0, "", "good", false, "APP", levelWarning, []string{"the token comes from WAVEGO_JIRA_TOKEN only",
			"run `wavego tickets jira login`", "project APP of /home/user/src/app exists"}},
		{"bad token", 0o600, jiraSecret, "", false, "APP", levelFailed, []string{"or the token of name@example.com failed (jira: GET /rest/api/3/myself: 401 Unauthorized)",
			"run `wavego tickets jira login` with a new token"}},
		{"site down", 0o600, "good", "", true, "APP", levelFailed, []string{"the site https://example.atlassian.net", "no such host",
			"check tickets.jira_site"}},
		{"no project", 0o600, "good", "", false, "NOPE", levelFailed, []string{"project NOPE of /home/user/src/app failed (jira: GET /rest/api/3/project/NOPE: 404 Not Found)",
			"fix the key in tickets.jira_projects"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env, _ := jiraDoctorEnv(t, c.mode, c.token, c.down)
			v := c.env
			env.Getenv = func(k string) string {
				if k == jira.TokenEnv {
					return v
				}
				return ""
			}
			env.Cfg.Tickets.JiraProjects["/home/user/src/app"] = c.project
			l := lineOf(t, doctor(env), "jira")
			if l.Level != c.level {
				t.Errorf("level %s, want %s: %s", l.Level, c.level, l.Text)
			}
			for _, w := range c.want {
				if !strings.Contains(l.Text, w) {
					t.Errorf("no %q in %q", w, l.Text)
				}
			}
			if strings.Contains(l.Text, jiraSecret) {
				t.Errorf("the line holds the token: %s", l.Text)
			}
		})
	}
}
