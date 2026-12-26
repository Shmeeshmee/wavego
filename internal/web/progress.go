package web

import (
	"errors"
	"io/fs"
	"net/http"
	"net/url"

	"github.com/Shmeeshmee/wavego/internal/progress"
)

// ReportsPage is the data of GET /reports and GET /api/reports: the kept progress reports of every project,
// newest first (v2.28 SPEC S8).
type ReportsPage struct {
	Reports []ReportRow `json:"reports"`
}

// ReportRow is one kept report.
type ReportRow struct {
	Heading Heading `json:"heading"` // its project and range, linked to it
	ID      string  `json:"id"`
	Made    Ago     `json:"made"`
	Cost    string  `json:"cost"`
	Done    string  `json:"packages_done"`
	Story   string  `json:"story"` // "written" | "being written" | "none"
	Why     string  `json:"why,omitempty"`
}

func (p ReportsPage) head() (string, string, bool) {
	for _, r := range p.Reports {
		if r.Story == "being written" {
			return "Progress reports", "", true
		}
	}
	return "Progress reports", "", false
}

// reportStore is where the reports are kept; ok is false for a store that has no folder.
func (s *Server) reportStore() (st progress.Store, ok bool) {
	h, ok := s.st.(homed)
	if !ok {
		return st, false
	}
	return progress.Store{Home: h.Home()}, true
}

func (s *Server) reportsData(*http.Request) (any, error) {
	p := ReportsPage{Reports: []ReportRow{}}
	st, ok := s.reportStore()
	if !ok {
		return p, nil
	}
	list, err := st.List("")
	if err != nil {
		return nil, err
	}
	for _, r := range list {
		r = progress.Settled(r, s.clk.Now())
		d := r.Data
		row := ReportRow{ID: r.ID, Made: s.ago(d.Made), Story: "written", Heading: Heading{Project: d.Project, Title: d.Range(),
			URL: "/reports/" + url.PathEscape(d.Project) + "/" + r.ID}}
		for _, f := range d.Facts {
			switch f.Key {
			case "cost":
				row.Cost = f.Text
			case "done":
				row.Done = f.Text
			}
		}
		switch {
		case r.Story == nil:
			row.Story = "being written"
		case r.Story.Missing != "":
			row.Story, row.Why = "none", r.Story.Missing
		}
		p.Reports = append(p.Reports, row)
	}
	return p, nil
}

// reportPage is GET /reports/{project}/{id}: one report as its own page, with the headers of every page.
func (s *Server) reportPage(w http.ResponseWriter, r *http.Request) {
	project, id := r.PathValue("project"), r.PathValue("id")
	st, ok := s.reportStore()
	err := fs.ErrNotExist
	var rep progress.Report
	if ok {
		rep, err = st.Load(project, id)
	}
	switch {
	case errors.Is(err, fs.ErrNotExist) || errors.Is(err, progress.ErrName):
		s.fail(w, r, errNotFound("no report "+id+" of "+project+"; the last 20 of a project are kept"))
		return
	case err != nil:
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(progress.Page(progress.Settled(rep, s.clk.Now())))
}
