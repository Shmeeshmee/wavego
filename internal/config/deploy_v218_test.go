package config

import (
	"strings"
	"testing"
	"time"
)

const deployAllow = "[mcp]\nallow_repos = [\"/home/user/src/app\", \"/home/user/src/web\"]\n[deploy]\n"

// TestDeployDefaults: with no [deploy] table nothing deploys, deploy.timeout is 30m and deploy.rounds 2.
func TestDeployDefaults(t *testing.T) {
	t.Setenv("WAVEGO_CONFIG", t.TempDir()+"/config.toml")
	c := Default()
	if err := Parse(&c, ""); err != nil {
		t.Fatal(err)
	}
	d := c.Deploy
	if d.Targets == nil || len(d.Targets) != 0 || d.Timeout != 30*time.Minute || d.Rounds != 2 {
		t.Fatalf("defaults %+v", d)
	}
	if _, ok := d.TargetOf("/home/user/src/app"); ok {
		t.Error("a repository deploys with no deploy.targets")
	}
}

// TestDeployTargets: entries are read with their environment, staging by default; TargetOf cleans the path.
func TestDeployTargets(t *testing.T) {
	c := Default()
	err := Parse(&c, deployAllow+`targets = ["/home/user/src/app=deploy-staging.yml", " /home/user/src/web/ = deploy.yaml@preview ", ""]
timeout = "45m"
rounds = 0
`)
	if err != nil {
		t.Fatal(err)
	}
	d := c.Deploy
	if d.Timeout != 45*time.Minute || d.Rounds != 0 || len(d.Targets) != 2 {
		t.Fatalf("%+v", d)
	}
	for repo, want := range map[string]Target{
		"/home/user/src/app":      {Workflow: "deploy-staging.yml", Environment: "staging"},
		"/home/user/src/app/":     {Workflow: "deploy-staging.yml", Environment: "staging"},
		" /home/user/src/web ":    {Workflow: "deploy.yaml", Environment: "preview"},
		"/home/user/src/x/../web": {Workflow: "deploy.yaml", Environment: "preview"},
	} {
		if got, ok := d.TargetOf(repo); !ok || got != want {
			t.Errorf("TargetOf(%q) = %+v %v, want %+v", repo, got, ok, want)
		}
	}
	for _, repo := range []string{"", "/home/user/src/other", "src/app"} {
		if got, ok := d.TargetOf(repo); ok {
			t.Errorf("TargetOf(%q) = %+v", repo, got)
		}
	}
}

// TestDeployBadEntries: every bad entry and value is refused, naming the key and the entry.
func TestDeployBadEntries(t *testing.T) {
	for _, tc := range []struct{ text, want string }{
		{`targets = ["src/app=deploy.yml"]`, `the repository is not an absolute path`},
		{`targets = ["/home/user/src/app"]`, `"/home/user/src/app": no =`},
		{`targets = ["/home/user/src/app="]`, `is not a workflow file name ending .yml or .yaml`},
		{`targets = ["/home/user/src/app=deploy.json"]`, `"deploy.json" is not a workflow file name ending .yml or .yaml`},
		{`targets = ["/home/user/src/app=.yml"]`, `".yml" is not a workflow file name`},
		{`targets = ["/home/user/src/app=.github/workflows/deploy.yml"]`, `is not a workflow file name`},
		{`targets = ["/home/user/src/app=deploy.yml@"]`, `"" is not an environment name`},
		{`targets = ["/home/user/src/app=deploy.yml@stag ing"]`, `"stag ing" is not an environment name`},
		{`targets = ["/home/user/src/other=deploy.yml"]`, `deploy.targets: /home/user/src/other is not in mcp.allow_repos; run wavego allow /home/user/src/other`},
		{`targets = ["/home/user/src/app=a.yml", "/home/user/src/app/=b.yml"]`, `lists /home/user/src/app a second time`},
		{`targets = "x"`, `deploy.targets`},
		{`timeout = "0s"`, `deploy.timeout = "0s": must be more than 0`},
		{`timeout = "soon"`, `deploy.timeout = "soon"`},
		{`rounds = -1`, `deploy.rounds = -1: must be from 0 to 10`},
		{`rounds = 11`, `deploy.rounds = 11: must be from 0 to 10`},
		{`branch = "main"`, `unknown key deploy.branch`},
	} {
		c := Default()
		err := Parse(&c, deployAllow+tc.text+"\n")
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.text, err, tc.want)
		}
		if strings.Contains(tc.text, "targets = [") && !strings.Contains(err.Error(), "deploy.targets: ") {
			t.Errorf("%s: %v does not name deploy.targets", tc.text, err)
		}
	}
}

// TestDeploySettings: the three keys are on the Settings page, read only, with their defaults.
func TestDeploySettings(t *testing.T) {
	t.Setenv("WAVEGO_CONFIG", t.TempDir()+"/config.toml")
	c := Default()
	if err := Parse(&c, deployAllow+`targets = ["/home/user/src/web=w.yml@preview", "/home/user/src/app=deploy.yml"]
rounds = 3
`); err != nil {
		t.Fatal(err)
	}
	byKey := map[string]Setting{}
	for _, s := range Settings(c) {
		byKey[s.Key] = s
	}
	for k, want := range map[string][2]string{
		"deploy.targets": {"", "/home/user/src/app=deploy.yml@staging, /home/user/src/web=w.yml@preview"},
		"deploy.timeout": {"30m", "30m"},
		"deploy.rounds":  {"2", "3"},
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
	if err := Validate("deploy.rounds", "3", 0); err == nil || !strings.Contains(err.Error(), "cannot be changed") {
		t.Errorf("validate: %v", err)
	}
}
