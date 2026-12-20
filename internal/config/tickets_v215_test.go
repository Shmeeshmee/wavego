package config

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const jiraBase = `[mcp]
allow_repos = ["/home/user/src/app", "/home/user/src/web"]
[tickets]
repos = ["/home/user/src/app", "/home/user/src/web"]
jira_site = "https://example.atlassian.net"
jira_email = "name@example.com"
`

// TestJiraDefaults: no Jira key set gives no Jira repository, the token file in the config folder, and every
// repository on GitHub.
func TestJiraDefaults(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("WAVEGO_CONFIG", filepath.Join(dir, "config.toml"))
	c := Default()
	if err := Parse(&c, jiraBase); err != nil {
		t.Fatal(err)
	}
	tk := c.Tickets
	if tk.JiraProjects == nil || len(tk.JiraProjects) != 0 || tk.JiraTrusted == nil || len(tk.JiraTrusted) != 0 ||
		tk.JiraDone != "" || tk.JiraTokenFile != filepath.Join(dir, "jira-token") {
		t.Errorf("defaults %+v", tk)
	}
	if tk.JiraProject("/home/user/src/app") != "" {
		t.Error("a repository uses Jira by default")
	}
	d := Default().Tickets
	if d.JiraSite != "" || d.JiraEmail != "" {
		t.Errorf("default site/email %+v", d)
	}
}

// TestJiraParse: every Jira key is read; JiraProject answers per repository.
func TestJiraParse(t *testing.T) {
	c := Default()
	err := Parse(&c, jiraBase+`jira_projects = ["/home/user/src/app/=APP", " ", "/home/user/src/web = WEB_2"]
jira_token_file = "/home/user/secrets/jira"
jira_trusted = [" 5b10a2844c20165700ede21g ", ""]
jira_done = " Ship it "
`)
	if err != nil {
		t.Fatal(err)
	}
	tk := c.Tickets
	if len(tk.JiraProjects) != 2 || tk.JiraSite != "https://example.atlassian.net" || tk.JiraEmail != "name@example.com" ||
		tk.JiraTokenFile != "/home/user/secrets/jira" || !slices.Equal(tk.JiraTrusted, []string{"5b10a2844c20165700ede21g"}) ||
		tk.JiraDone != "Ship it" {
		t.Errorf("parsed %+v", tk)
	}
	for repo, want := range map[string]string{
		"/home/user/src/app": "APP", "/home/user/src/app/": "APP", " /home/user/src/web": "WEB_2",
		"/home/user/src/other": "", "": "",
	} {
		if got := tk.JiraProject(repo); got != want {
			t.Errorf("JiraProject(%q) = %q, want %q", repo, got, want)
		}
	}

	c = Default()
	if err := Parse(&c, jiraBase+"jira_site = \"x\"\n"); err == nil {
		t.Error("duplicate key accepted")
	}
	c = Default()
	if err := Parse(&c, strings.Replace(jiraBase, "https://example.atlassian.net", "https://example.atlassian.net/", 1)+"jira_done = \"off\"\n"); err != nil ||
		c.Tickets.JiraSite != "https://example.atlassian.net" || c.Tickets.JiraDone != JiraDoneOff {
		t.Errorf("site %q done %q: %v", c.Tickets.JiraSite, c.Tickets.JiraDone, err)
	}
	c = Default()
	if err := Parse(&c, jiraBase+"jira_done = \" OFF \"\n"); err != nil || c.Tickets.JiraDone != JiraDoneOff {
		t.Errorf("jira_done = \" OFF \": done %q, want %q: %v", c.Tickets.JiraDone, JiraDoneOff, err)
	}
	for _, site := range []string{"http://127.0.0.1:8080", "http://localhost:9000"} {
		c = Default()
		if err := Parse(&c, strings.Replace(jiraBase, "https://example.atlassian.net", site, 1)); err != nil || c.Tickets.JiraSite != site {
			t.Errorf("%s: %q %v", site, c.Tickets.JiraSite, err)
		}
	}
}

// TestJiraBadEntries: each bad value is an error that names it.
func TestJiraBadEntries(t *testing.T) {
	for _, tc := range []struct{ add, want string }{
		{`jira_projects = ["/home/user/src/app"]`, `"/home/user/src/app": write it like`},
		{`jira_projects = ["src/app=APP"]`, `"src/app=APP": the repository is not an absolute path`},
		{`jira_projects = ["=APP"]`, `"=APP": the repository is not an absolute path`},
		{`jira_projects = ["/home/user/src/app=app"]`, `"/home/user/src/app=app": "app" is not a Jira project key`},
		{`jira_projects = ["/home/user/src/app="]`, `"/home/user/src/app=": "" is not a Jira project key`},
		{`jira_projects = ["/home/user/src/app=1APP"]`, `"1APP" is not a Jira project key`},
		{`jira_projects = ["/home/user/src/app=AP-P"]`, `"AP-P" is not a Jira project key`},
		{`jira_projects = ["/home/user/src/other=APP"]`, `names /home/user/src/other, which is not in tickets.repos`},
		{`jira_projects = ["/home/user/src/app=APP", "/home/user/src/app/=WEB"]`, `lists /home/user/src/app a second time`},
		{`jira_token_file = "jira-token"`, `tickets.jira_token_file = "jira-token": write an absolute path`},
		{`jira_token_file = ""`, `tickets.jira_token_file = "": write an absolute path`},
		{`jira_trusted = "x"`, `tickets.jira_trusted`},
	} {
		c := Default()
		err := Parse(&c, jiraBase+tc.add+"\n")
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.add, err, tc.want)
		}
	}
	for _, site := range []string{"example.atlassian.net", "http://example.atlassian.net", "https://example.atlassian.net/jira",
		"https://user:pw@example.atlassian.net", "https://example.atlassian.net?x=1", "ftp://example.atlassian.net", "",
		"https://example.com", "https://example.atlassian.net.example.com", "https://evilatlassian.net"} {
		c := Default()
		err := Parse(&c, strings.Replace(jiraBase, "https://example.atlassian.net", site, 1))
		if err == nil || !strings.Contains(err.Error(), "tickets.jira_site: \""+site+"\"") {
			t.Errorf("site %q: %v", site, err)
		}
	}
	c := Default()
	err := Parse(&c, strings.Replace(jiraBase, `"name@example.com"`, `"name"`, 1))
	if err == nil || !strings.Contains(err.Error(), `tickets.jira_email = "name"`) {
		t.Errorf("email: %v", err)
	}
	c = Default()
	err = Parse(&c, "[mcp]\nallow_repos = [\"/home/user/src/app\"]\n[tickets]\nrepos = [\"/home/user/src/app\"]\njira_projects = [\"/home/user/src/app=APP\"]\n")
	if err == nil || !strings.Contains(err.Error(), "tickets.jira_site is not") || !strings.Contains(err.Error(), "tickets.jira_email is not") {
		t.Errorf("projects without site and e-mail: %v", err)
	}
}

// TestJiraSettings: the Settings page lists the Jira keys read only, with their defaults and values.
func TestJiraSettings(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("WAVEGO_CONFIG", filepath.Join(dir, "config.toml"))
	c := Default()
	if err := Parse(&c, jiraBase+`jira_projects = ["/home/user/src/web=WEB", "/home/user/src/app=APP"]
jira_trusted = ["a1", "b2"]
jira_done = "off"
`); err != nil {
		t.Fatal(err)
	}
	byKey := map[string]Setting{}
	for _, s := range Settings(c) {
		byKey[s.Key] = s
	}
	for k, want := range map[string][2]string{
		"tickets.jira_projects":   {"", "/home/user/src/app=APP, /home/user/src/web=WEB"},
		"tickets.jira_site":       {"", "https://example.atlassian.net"},
		"tickets.jira_email":      {"", "name@example.com"},
		"tickets.jira_token_file": {filepath.Join(dir, "jira-token"), filepath.Join(dir, "jira-token")},
		"tickets.jira_trusted":    {"", "a1, b2"},
		"tickets.jira_done":       {"", "off"},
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
	if err := Validate("tickets.jira_site", "https://other.atlassian.net", 0); err == nil || !strings.Contains(err.Error(), "cannot be changed") {
		t.Errorf("validate: %v", err)
	}
}
