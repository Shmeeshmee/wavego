package cli

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/flow"
	"github.com/Shmeeshmee/wavego/internal/mcp"
)

// TestServeFlows: the page's Flows list the allowed repositories once each, and stop and resume reach the
// flow functions with the flow's project.
func TestServeFlows(t *testing.T) {
	base := t.TempDir()
	t.Setenv("WAVEGO_HOME", filepath.Join(base, "home"))
	mk := func(p string, repo bool) string {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		if repo {
			if err := os.Mkdir(filepath.Join(p, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		return p
	}
	one := mk(filepath.Join(base, "one"), true)
	parent := mk(filepath.Join(base, "src"), false)
	two := mk(filepath.Join(parent, "two"), true)
	mk(filepath.Join(parent, "plain"), false)
	home := filepath.Join(base, "home")
	oldCfg, oldFuncs := serveConfig, flowFuncs
	t.Cleanup(func() { serveConfig, flowFuncs = oldCfg, oldFuncs })
	serveConfig = func() (config.Config, error) {
		return config.Config{Home: home, MCP: config.MCP{AllowRepos: []string{one, one}, AllowParents: []string{parent}}}, nil
	}
	c := runControl{}
	repos, err := c.FlowRepos()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range repos {
		got = append(got, r.Repo+"="+r.Project)
	}
	want := []string{mcp.Norm(one) + "=one", mcp.Norm(two) + "=two"}
	if !slices.Equal(got, want) {
		t.Errorf("repos %q, want %q", got, want)
	}

	var calls []string
	flowFuncs = mcp.FlowFuncs{
		Find: func(st flow.Store, id string) (string, error) { return "proj", nil },
		Open: func(st flow.Store, project, id string) (flow.State, error) {
			return flow.State{Meta: flow.Meta{ID: id, Project: project}}, nil
		},
		Stop: func(d flow.Deps, project, id string) error {
			calls = append(calls, "stop "+project+"/"+id+" "+d.Store.Home)
			return nil
		},
		Resume: func(_ context.Context, d flow.Deps, project, id string) error {
			calls = append(calls, "resume "+project+"/"+id)
			return nil
		},
		Add: func(_ context.Context, d flow.Deps, project, id string, in flow.AddIn) (flow.CreateOut, error) {
			calls = append(calls, "add "+project+"/"+id+" "+strings.Join(in.Plans, ",")+" "+strconv.FormatBool(in.DryRun))
			return flow.CreateOut{ID: id}, nil
		},
	}
	if s, err := c.StopFlow("f1"); err != nil || !strings.Contains(s, "f1 stopping") {
		t.Errorf("stop %q %v", s, err)
	}
	if s, err := c.ResumeFlow(context.Background(), "f1"); err != nil || !strings.Contains(s, "resumed") {
		t.Errorf("resume %q %v", s, err)
	}
	if out, err := c.AddFlow(context.Background(), "other", "f1", []string{"x", "y"}, true); err != nil || out.ID != "f1" {
		t.Errorf("add %+v %v", out, err)
	}
	if want := []string{"stop proj/f1 " + home, "resume proj/f1", "add proj/f1 x,y true"}; !slices.Equal(calls, want) {
		t.Errorf("calls %q, want %q", calls, want)
	}
}
