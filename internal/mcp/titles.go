package mcp

import (
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/flow"
	"github.com/Shmeeshmee/wavego/internal/plan"
	"github.com/Shmeeshmee/wavego/internal/title"
)

// The titles of the answers (v2.28 SPEC S3): what a person would call a run, a plan or a flow. The project is
// not in them; a sentence writes "example-app: ..." with named.

// runTitle is the title of a run of the history.
func runTitle(r core.RunSummary) string { return title.Plan(r.Project, r.Plan, "") }

// titleOfRun is the title of the run id, "" when the history does not have it.
func (s *server) titleOfRun(id, repo string) string {
	runs, err := s.d.Store.Runs(core.RunFilter{Repo: repo})
	if err != nil {
		return ""
	}
	for _, r := range runs {
		if r.ID == id {
			return runTitle(r)
		}
	}
	return ""
}

// planTitle is the title of a stored plan; one that is gone or does not read is called by its name.
func (s *server) planTitle(project, name string) string {
	text := ""
	if s.d.Plans != nil {
		if src, _, err := s.d.Plans.Get(project, name); err == nil {
			if p, err := plan.Load(src); err == nil {
				text = p.Title
			}
		}
	}
	return title.Plan(project, name, text)
}

// flowTitle is the title of a flow: the name the owner gave it, else its plans' titles.
func (s *server) flowTitle(f flow.State) string {
	var plans []string
	for _, p := range f.Meta.Plans {
		plans = append(plans, s.planTitle(f.Project, p))
	}
	main, _ := title.Flow(f.ID, f.Name, plans)
	return main
}

// named is a title in a sentence, after its project.
func named(project, title string) string {
	switch {
	case project == "":
		return title
	case title == "":
		return project
	}
	return project + ": " + title
}
