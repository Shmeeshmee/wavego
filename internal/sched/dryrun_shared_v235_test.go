package sched

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// composeDocker is a Docker with a compose file and a version.
type composeDocker struct {
	*fakeDocker
	version string
}

func (d composeDocker) ComposeVersion() (string, error) { return d.version, nil }
func (d composeDocker) ComposeConfig(string) ([]byte, error) {
	return []byte(`{"services":{"db":{"image":"postgres:16","ports":[{"target":5432}]},"web":{"image":"nginx","ports":[{"target":80}]}}}`), nil
}

// v2.35 SPEC H3, H5: what the dry run says about shared services, and where it says nothing.
func TestDryRunShared(t *testing.T) {
	const conf = "# shared: db\n# env: DB_ADDR=127.0.0.1:{port:db:5432}\n"
	const hint, shares, warning = "`wavego init --services`", "shared services: ", "warning: "
	for name, c := range map[string]struct {
		services   map[core.PackageID]string
		none       bool // no services setting in the plan
		conf       string
		version    string
		max        int
		session    bool
		has, hasNo []string
	}{
		"hint": {services: map[core.PackageID]string{"1.1": "db", "1.2": "all", "1.3": "db"}, max: 3,
			has: []string{"note: up to 3 packages at once start their own db; sharing would save up to 4G of memory. " + hint}, hasNo: []string{shares, warning}},
		"hint by lanes":      {services: map[core.PackageID]string{"1.1": "db", "1.2": "db", "1.3": "db"}, max: 2, has: []string{"up to 2 packages", "up to 2G"}},
		"one at a time":      {services: map[core.PackageID]string{"1.1": "db", "1.2": "db"}, max: 1, hasNo: []string{hint}},
		"one package":        {services: map[core.PackageID]string{"1.1": "db", "1.2": "web"}, max: 3, hasNo: []string{hint}},
		"none uses it":       {services: map[core.PackageID]string{}, max: 3, hasNo: []string{hint}},
		"no setting":         {none: true, max: 3, hasNo: []string{hint}},
		"session mode":       {services: map[core.PackageID]string{"1.1": "db", "1.2": "db"}, max: 3, session: true, hasNo: []string{hint}},
		"own without a file": {services: map[core.PackageID]string{"1.1": "own:db", "1.2": "own:db"}, max: 3, has: []string{"warning: own:db (package 1.1, package 1.2) changes nothing"}, hasNo: []string{hint}},
		"shared": {services: map[core.PackageID]string{"1.1": "db", "1.2": "own:db", "1.3": "db,web"}, conf: conf, version: "2.24.0", max: 3,
			has: []string{"shared services: db, one server for 2 package(s), memory estimate 2G (default)",
				"services db, class bare", "services own:db, class bare", "shared with the run's other packages: db",
				"class svc:db, memory", "class svc:web, memory"},
			hasNo: []string{hint, warning}},
		"old compose": {services: map[core.PackageID]string{"1.1": "db"}, conf: conf, version: "2.23.3", max: 3,
			has: []string{"warning: shared services need Docker Compose 2.24 or newer", "every package gets its own services", "class svc:db, memory"}, hasNo: []string{shares}},
		"bad file": {services: map[core.PackageID]string{"1.1": "db"}, conf: "# shared: db\n# colour: red\n", version: "2.24.0", max: 3,
			has: []string{"warning: .wavego/services.conf: line 2: unknown key"}, hasNo: []string{shares}},
		"file not used": {services: map[core.PackageID]string{"1.1": "web"}, conf: conf, max: 3, hasNo: []string{hint, shares, warning}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, "1.1 1.2 1.3")
			if !c.none {
				withServices(t, w, "none", c.services)
			}
			sharedQueue(t, w)
			w.dock.compose = []string{"db", "web"}
			tune := w.tune
			w.tune = func(d *Deps) {
				if tune != nil {
					tune(d)
				}
				d.Docker = composeDocker{w.dock, c.version}
				d.Cfg.Run.Model = "opus" // a pinned version has a warning of its own
				if c.session {
					d.Cfg.Containers.Mode = modeSession
				}
			}
			if c.conf != "" {
				writeFile(t, filepath.Join(w.root, ".wavego", "services.conf"), c.conf)
			}
			o := w.opts()
			o.DryRun, o.Max = true, c.max
			if _, err := Run(context.Background(), w.deps(), o); err != nil {
				t.Fatal(err)
			}
			out := w.out.String()
			for _, s := range c.has {
				if !strings.Contains(out, s) {
					t.Errorf("lacks %q:\n%s", s, out)
				}
			}
			for _, s := range c.hasNo {
				if strings.Contains(out, s) {
					t.Errorf("has %q:\n%s", s, out)
				}
			}
		})
	}
}
