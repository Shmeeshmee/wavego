package web

import (
	"cmp"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/hidden"
)

// runView is what the run page and the package page draw besides their JSON (v2.28 SPEC S3, S4): the times as a
// person says them, the Remove button and the forecast. The zero runView draws none of it.
type runView struct {
	started, ended Ago
	remove         *Removable
	removed        bool // the run was taken off the board
	forecast       func() *ForecastView
	graph          *RunGraph // the run page: the graph of a run whose packages wait on each other (rungraph.go)
	pkgTitle       string    // the package page: the package's title in its plan
	run            RunRow    // the package page: the run it is of
}

// runView gathers the view of a run for its page.
func (s *Server) runView(row RunRow, sum core.RunSummary) runView {
	v := runView{run: row, started: s.ago(sum.Started), ended: s.ago(sum.Ended), removed: s.hiddenSet().HidesRun(row.ID, row.Status)}
	if !hidden.RunActive(row.Status) && !v.removed {
		v.remove = s.removable(hidden.Run, row.Project, row.ID, row.Title)
	}
	if active(row.Status) {
		v.forecast = func() *ForecastView {
			fc, err := s.st.Query().Forecast(row.ID)
			return forecastView(fc, err, s.clk.Now(), s.loc)
		}
	}
	return v
}

// pkgView is the view of a package's page; dir is the run's folder.
func (s *Server) pkgView(st core.RunState, pkg core.PackageID, dir string) runView {
	sum := s.summary(st)
	v := s.runView(s.runRow(sum), sum)
	v.pkgTitle = pkgTitle(pkg, dir)
	return v
}

// pkgTitle is a package's title in the plan its run keeps, "integration" for a batch's, or "".
func pkgTitle(pkg core.PackageID, dir string) string {
	if core.IntegrationBatch(pkg) > 0 {
		return "integration"
	}
	if plan := planOfRun(dir); plan != nil {
		for _, p := range plan.Packages {
			if p.ID == pkg {
				return p.Title
			}
		}
	}
	return ""
}

// Heading is the run's: its project, its title and its id as the small print.
func (p RunPage) Heading() Heading {
	return Heading{Project: p.Run.Project, Title: p.Run.Title, Sub: p.Run.ID}
}

// Progress counts the run's packages, or a land's pull requests.
func (p RunPage) Progress() Progress {
	pr := Progress{Total: p.Run.Packages, Done: p.Run.Done, Failed: p.Run.Failed}
	if p.Live {
		for _, b := range p.Batches {
			for _, k := range b.Packages {
				if k.Status == core.PkgRunning {
					pr.Running++
				}
			}
		}
	}
	return pr
}

// Started, Ended, Remove and Removed are the run's times and whether it can be, or was, taken off the board.
func (p RunPage) Started() Ago       { return p.view.started }
func (p RunPage) Ended() Ago         { return p.view.ended }
func (p RunPage) Remove() *Removable { return p.view.remove }
func (p RunPage) Removed() bool      { return p.view.removed }

// Forecast is the expected finish and cost of an active run; nil when it has none, which the timeline explains.
func (p RunPage) Forecast() *ForecastView {
	if p.view.forecast == nil {
		return nil
	}
	if f := p.view.forecast(); f.Reason == "" {
		return f
	}
	return nil
}

// Heading is the package's: its run's project, its id and title, and its run as the small print.
func (p PkgPage) Heading() Heading {
	h := Heading{Project: cmp.Or(p.Project, p.view.run.Project), Title: p.Pkg.ID, Sub: p.RunID}
	if p.Pkg.Label != "" {
		h.Title = p.Pkg.Label
	} else if p.view.pkgTitle != "" {
		h.Title += " " + p.view.pkgTitle
	}
	return h
}

// RunTitle is the title of the package's run, for the link back to it.
func (p PkgPage) RunTitle() string {
	return cmp.Or(p.view.run.Title, p.RunID)
}
