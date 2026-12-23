package cli

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"sync"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/flow"
	"github.com/Shmeeshmee/wavego/internal/mcp"
	"github.com/Shmeeshmee/wavego/internal/web"
)

// The page's Flows (v2.14 SPEC F6): the same flow functions `wavego flow` calls, in the repositories the
// allow list names.

var _ web.Flows = runControl{}

// serveConfig reads the config again at each call, so the page sees `wavego allow` without a restart; tests
// replace it.
var serveConfig = config.Load

// FlowRepos are the allowed repositories: mcp.allow_repos, then the git repositories directly inside each
// mcp.allow_parents folder, each once, with its project.
func (c runControl) FlowRepos() ([]web.FlowRepo, error) {
	cfg, err := serveConfig()
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, r := range cfg.MCP.AllowRepos {
		if n := mcp.Norm(r); n != "" && mcp.Allowed(cfg.MCP, n) {
			paths = append(paths, n)
		}
	}
	for _, p := range cfg.MCP.AllowParents {
		paths = append(paths, mcp.ReposUnder(p)...)
	}
	seen := map[string]bool{}
	out := []web.FlowRepo{}
	for _, p := range paths {
		if seen[p] {
			continue
		}
		seen[p] = true
		project, err := projectOf(c.store, p)
		if err != nil || project == "" {
			project = filepath.Base(p)
		}
		out = append(out, web.FlowRepo{Repo: p, Project: project})
	}
	return out, nil
}

// ListFlows lists the flows of repo, newest first; "" every repository.
func (c runControl) ListFlows(repo string) ([]flow.State, error) {
	cfg, err := serveConfig()
	if err != nil {
		return nil, err
	}
	return flowFuncs.List(flow.Store{Home: cfg.Home}, repo)
}

// CreateFlow is flow.Create in the repository in.Repo (the page checked it is allowed).
func (c runControl) CreateFlow(ctx context.Context, in flow.CreateIn) (flow.CreateOut, error) {
	cfg, err := serveConfig()
	if err != nil {
		return flow.CreateOut{}, err
	}
	d, err := flowDepsOf(cfg, in.Repo, c.store, io.Discard)
	if err != nil {
		return flow.CreateOut{}, err
	}
	return flowFuncs.Create(ctx, d, in)
}

// serveFlow finds the flow id and opens the deps of its repository.
func (c runControl) serveFlow(id string) (flow.Deps, string, error) {
	cfg, err := serveConfig()
	if err != nil {
		return flow.Deps{}, "", err
	}
	fs := flow.Store{Home: cfg.Home}
	project, err := flowFuncs.Find(fs, id)
	if err != nil {
		return flow.Deps{}, "", err
	}
	st, err := flowFuncs.Open(fs, project, id)
	if err != nil {
		return flow.Deps{}, "", err
	}
	d, err := flowDepsOf(cfg, st.Repo, c.store, io.Discard)
	return d, project, err
}

// StopFlow is flow.Stop of the flow id.
func (c runControl) StopFlow(id string) (string, error) {
	d, project, err := c.serveFlow(id)
	if err != nil {
		return "", err
	}
	if err := flowFuncs.Stop(d, project, id); err != nil {
		return "", err
	}
	return fmt.Sprintf("flow %s stopping: no new run or land starts; those already going carry on", id), nil
}

// ResumeFlow is flow.Resume of the flow id.
func (c runControl) ResumeFlow(ctx context.Context, id string) (string, error) {
	d, project, err := c.serveFlow(id)
	if err != nil {
		return "", err
	}
	if err := flowFuncs.Resume(ctx, d, project, id); err != nil {
		return "", err
	}
	return fmt.Sprintf("flow %s resumed: its supervisor started again", id), nil
}

// The graph and Add plans of the page's Flows (v2.17 SPEC G2).
var (
	_ web.FlowLanes = runControl{}
	_ web.FlowAdder = runControl{}
)

// FlowLanes are the lanes of the flow id, from its flow.created and plan.added events.
func (c runControl) FlowLanes(id string) (flow.Lanes, error) {
	cfg, err := serveConfig()
	if err != nil {
		return flow.Lanes{}, err
	}
	fs := flow.Store{Home: cfg.Home}
	project, err := flowFuncs.Find(fs, id)
	if err != nil {
		return flow.Lanes{}, err
	}
	return fs.Lanes(project, id)
}

// AddFlow is flow.Add of plans to the flow id, in the deps of its repository; the page's project is only a
// hint, the flow's own is used.
func (c runControl) AddFlow(ctx context.Context, _, id string, plans []string, dryRun bool) (flow.CreateOut, error) {
	d, project, err := c.serveFlow(id)
	if err != nil {
		return flow.CreateOut{}, err
	}
	return flowFuncs.Add(ctx, d, project, id, flow.AddIn{Plans: plans, DryRun: dryRun})
}

var _ web.FlowLive = runControl{}

// serveFinishKeep is how long the page is given the same expected finish of a flow, so that its refresh does not
// lay the flow out each time.
const serveFinishKeep = 20 * time.Second

// serveFinishes are the last expected finishes, by the wavego home and the flow id. The lock is held while one is
// worked out, so two readers of the page share it.
var serveFinishes = struct {
	sync.Mutex
	m map[[2]string]serveFinish
}{m: map[[2]string]serveFinish{}}

type serveFinish struct {
	at     time.Time
	finish flow.LiveFinish
}

// serveNow and serveLive are the clock and flow.Live of FlowFinish; tests replace them.
var (
	serveNow  = time.Now
	serveLive = flow.Live
)

// FlowFinish is when the flow id will be done and what it will have cost, at most serveFinishKeep old. A failure
// is not kept.
func (c runControl) FlowFinish(id string) (flow.LiveFinish, error) {
	cfg, err := serveConfig()
	if err != nil {
		return flow.LiveFinish{}, err
	}
	key := [2]string{cfg.Home, id}
	serveFinishes.Lock()
	defer serveFinishes.Unlock()
	now := serveNow()
	for k, f := range serveFinishes.m {
		if now.Sub(f.at) >= serveFinishKeep {
			delete(serveFinishes.m, k)
		}
	}
	if f, ok := serveFinishes.m[key]; ok {
		return f.finish, nil
	}
	d, project, err := c.serveFlow(id)
	if err != nil {
		return flow.LiveFinish{}, err
	}
	st, err := flowFuncs.Open(d.Store, project, id)
	if err != nil {
		return flow.LiveFinish{}, err
	}
	ln, err := d.Store.Lanes(project, id)
	if err != nil {
		return flow.LiveFinish{}, err
	}
	l := serveLive(d, st, ln, now)
	serveFinishes.m[key] = serveFinish{at: now, finish: l}
	return l, nil
}
