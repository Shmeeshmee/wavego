package web

import (
	"net/http"

	"github.com/Shmeeshmee/wavego/internal/progress"
)

// ReportsPage is the data of GET /reports and GET /api/reports: the kept progress reports (v2.28 SPEC S8).
// Package 1.9 fills it.
type ReportsPage struct {
	Reports []progress.Report `json:"reports"`
}

func (p ReportsPage) head() (string, string, bool) { return "Progress reports", "", false }

func (s *Server) reportsData(*http.Request) (any, error) {
	return ReportsPage{Reports: []progress.Report{}}, nil
}

// reportPage is GET /reports/{project}/{id}: one report as its own page. Package 1.9 fills it.
func (s *Server) reportPage(w http.ResponseWriter, r *http.Request) {
	s.fail(w, r, errNotFound("no report "+r.PathValue("id")+" of "+r.PathValue("project")))
}
