package progress

import (
	"context"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/flow"
)

// Make gathers a report's data and keeps the report, with no session. With story the report says that its story is
// still being written, which WriteStory then does; without, that the story is turned off.
func (s Store) Make(st core.Store, flows []flow.State, qs []core.Question, a Ask, now time.Time, story bool) (Report, error) {
	d, err := Gather(st, flows, qs, a, now)
	if err != nil {
		return Report{}, err
	}
	r := Report{ID: s.NewID(a.Project, now), Data: d}
	if !story {
		off := StoryOff()
		r.Story = &off
	}
	return r, s.Save(r)
}

// WriteStory has the story of a kept report written and keeps the report again with it, or with why there is none.
// A report that has its story is returned as it is, and no session starts.
func (s Store) WriteStory(ctx context.Context, d Deps, project, id string, pictures []string) (Report, error) {
	r, err := s.Load(project, id)
	if err != nil || r.Story != nil {
		return r, err
	}
	story := Write(ctx, d, r.Data, pictures)
	r.Story = &story
	return r, s.Save(r)
}
