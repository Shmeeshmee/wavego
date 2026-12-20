package cli

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/deploy"
	"github.com/Shmeeshmee/wavego/internal/forge"
)

type doctorActions struct {
	push, dispatch    bool
	infoErr, runsErr  error
	infoArgs, runArgs []string
}

func (a *doctorActions) WorkflowRuns(file, branch, sha string) ([]forge.WorkflowRun, error) {
	a.runArgs = append(a.runArgs, file+" "+branch)
	return nil, a.runsErr
}
func (a *doctorActions) DispatchWorkflow(file, ref string) error {
	return errors.New("doctor must not dispatch")
}
func (a *doctorActions) WorkflowInfo(file, ref string) (bool, bool, error) {
	a.infoArgs = append(a.infoArgs, file+" "+ref)
	return a.push, a.dispatch, a.infoErr
}
func (a *doctorActions) FailedJobLogs(int64, int) (map[string]string, error) { return nil, nil }

// TestDoctorDeploy: a deploy line per repository of deploy.targets, ok when the workflow is on the default
// branch with a push trigger or workflow_dispatch and gh reads its runs; failed or a warning otherwise; no
// line without deploy.targets.
func TestDoctorDeploy(t *testing.T) {
	env, _ := okEnv(t)
	for _, l := range doctor(env) {
		if l.Item == "deploy" {
			t.Fatalf("a deploy line without deploy.targets: %+v", l)
		}
	}
	for _, c := range []struct {
		name   string
		acts   *doctorActions
		noRef  bool
		noRepo bool
		level  string
		want   string
	}{
		{"push", &doctorActions{push: true}, false, false, levelOK, "a merge into main deploys to staging through deploy-staging.yml (a push trigger on main); gh reads its runs"},
		{"dispatch", &doctorActions{dispatch: true}, false, false, levelOK, "(workflow_dispatch)"},
		{"both", &doctorActions{push: true, dispatch: true}, false, false, levelOK, "(a push trigger on main and workflow_dispatch)"},
		{"neither", &doctorActions{}, false, false, levelFailed, "neither a push trigger on main nor workflow_dispatch"},
		{"missing", &doctorActions{infoErr: errors.New("HTTP 404")}, false, false, levelFailed, "cannot read the workflow deploy-staging.yml on main (HTTP 404); add .github/workflows/deploy-staging.yml"},
		{"runs", &doctorActions{push: true, runsErr: errors.New("HTTP 403")}, false, false, levelFailed, "gh cannot read the runs of deploy-staging.yml (HTTP 403)"},
		{"no actions", nil, false, false, levelFailed, "cannot read GitHub Actions"},
		{"no default branch", &doctorActions{push: true}, true, false, levelWarning, "cannot tell its default branch; run `git remote set-head origin --auto`"},
		{"no folder", &doctorActions{push: true}, false, true, levelFailed, "is not a folder"},
	} {
		env, r := okEnv(t)
		r.On("git remote", core.Response{Stdout: "origin\n"})
		if c.noRef {
			r.On("git symbolic-ref", core.Response{Exit: 128, Stderr: "fatal: not a symbolic ref"})
		} else {
			r.On("git symbolic-ref", core.Response{Stdout: "origin/main\n"})
		}
		repo := t.TempDir()
		if c.noRepo {
			repo = filepath.Join(repo, "gone")
		}
		env.Cfg.Deploy = config.Default().Deploy
		env.Cfg.Deploy.Targets = map[string]config.Target{repo: {Workflow: "deploy-staging.yml", Environment: "staging"}}
		var asked []string
		if c.acts != nil {
			env.DeployActions = func(r string) deploy.Actions { asked = append(asked, r); return c.acts }
		}
		l := lineOf(t, doctor(env), "deploy")
		if l.Level != c.level || !strings.Contains(l.Text, c.want) || !strings.HasPrefix(l.Text, repo) {
			t.Errorf("%s: %+v, want %s %q", c.name, l, c.level, c.want)
		}
		if c.level == levelOK && (len(asked) != 1 || asked[0] != repo || c.acts.infoArgs[0] != "deploy-staging.yml main" ||
			c.acts.runArgs[0] != "deploy-staging.yml main") {
			t.Errorf("%s: asked %v info %v runs %v", c.name, asked, c.acts.infoArgs, c.acts.runArgs)
		}
	}
}
