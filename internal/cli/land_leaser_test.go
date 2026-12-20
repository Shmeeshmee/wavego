package cli

import (
	"testing"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/land"
	"github.com/Shmeeshmee/wavego/internal/queue"
	"github.com/Shmeeshmee/wavego/internal/sched"
)

type rootOnlyRepo struct {
	core.Repo
	root string
}

func (r rootOnlyRepo) Root() string { return r.root }

type noQueue struct{ core.Queue }

// TestLandLeaser: `wavego land` hands land a Leaser of kind "land" over the machine's queue, with the
// land's cap on sessions at once (--max, else run.max, else 3); without a queue it hands none.
func TestLandLeaser(t *testing.T) {
	repo := rootOnlyRepo{root: "/home/user/example-app"}
	if l := landLeaser(sched.Deps{Repo: repo}, land.Options{}); l != nil {
		t.Fatalf("a leaser without a queue: %#v", l)
	}
	cfg := config.Default()
	cfg.Run.Max = 5
	for _, c := range []struct {
		o    land.Options
		run  int
		want int
	}{{land.Options{Max: 2}, 5, 2}, {land.Options{}, 5, 5}, {land.Options{}, 0, landDefaultMax}} {
		cfg.Run.Max = c.run
		l, ok := landLeaser(sched.Deps{Cfg: cfg, Repo: repo, Queue: noQueue{}}, c.o).(*queue.Leaser)
		if !ok {
			t.Fatalf("not a *queue.Leaser")
		}
		if l.Project != "example-app" || l.RunMax != c.want || l.Q == nil {
			t.Errorf("%+v, run.max %d: project %q, max %d, want %d", c.o, c.run, l.Project, l.RunMax, c.want)
		}
	}
}
