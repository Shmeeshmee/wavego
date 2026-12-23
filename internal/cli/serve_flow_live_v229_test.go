package cli

import (
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/flow"
)

// TestServeFlowFinish: the page's FlowFinish gives flow.Live of the flow's state and lanes, the same answer for
// 20 seconds, each flow its own, and does not keep a failure.
func TestServeFlowFinish(t *testing.T) {
	home := t.TempDir()
	t.Setenv("WAVEGO_HOME", home)
	oldCfg, oldNow, oldLive := serveConfig, serveNow, serveLive
	t.Cleanup(func() { serveConfig, serveNow, serveLive = oldCfg, oldNow, oldLive })
	serveConfig = func() (config.Config, error) { return config.Config{Home: home}, nil }
	now := time.Date(2026, 12, 20, 20, 0, 0, 0, time.UTC)
	serveNow = func() time.Time { return now }
	calls := 0
	serveLive = func(d flow.Deps, st flow.State, ln flow.Lanes, at time.Time) flow.LiveFinish {
		calls++
		if d.Store.Home != home || len(st.Plans) != 2 || len(ln.Deps["b"]) != 1 || !at.Equal(now) {
			t.Errorf("flow.Live got home %q, plans %+v, lanes %+v at %v", d.Store.Home, st.Plans, ln, at)
		}
		return flow.LiveFinish{None: st.ID}
	}
	c := runControl{}
	ask := func(id string, want int) {
		t.Helper()
		if l, err := c.FlowFinish(id); err != nil || l.None != id || calls != want {
			t.Errorf("FlowFinish(%s) = %+v, %v after %d calls, want %d", id, l, err, calls, want)
		}
	}
	if _, err := c.FlowFinish("f1"); err == nil {
		t.Error("a flow that does not exist has a finish")
	}
	for _, id := range []string{"f1", "f2"} {
		if err := (flow.Store{Home: home}).Create(flow.Meta{ID: id, Name: id, Project: "example-app", Plans: []string{"a", "b"}, Created: now}); err != nil {
			t.Fatal(err)
		}
	}
	ask("f1", 1) // the failure above was not kept
	now = now.Add(19 * time.Second)
	ask("f1", 1)
	ask("f2", 2)
	now = now.Add(time.Second)
	ask("f1", 3)
	ask("f2", 3)
}
