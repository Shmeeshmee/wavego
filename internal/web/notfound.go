package web

import (
	"net/http"
	"strings"
)

// pageList is every page of the page, in the order the not-found page names them (v2.24 X1). A test compares
// it with the registered page routes, so a new page cannot be left out of the not-found answer.
var pageList = []string{"/", "/overview", "/compare", "/flows", "/questions", "/tickets", "/tests", "/reports", "/removed", "/settings", "/runs/<id>"}

// pagesText is pageList as a sentence: "/, /overview, ... and /runs/<id>".
func pagesText() string {
	n := len(pageList)
	if n == 1 {
		return pageList[0]
	}
	return strings.Join(pageList[:n-1], ", ") + " and " + pageList[n-1]
}

// routeMux is the page's mux that also keeps the patterns registered on it, for the page-list test.
type routeMux struct {
	*http.ServeMux
	patterns []string
}

func newRouteMux() *routeMux { return &routeMux{ServeMux: http.NewServeMux()} }

func (m *routeMux) Handle(pattern string, h http.Handler) {
	m.patterns = append(m.patterns, pattern)
	m.ServeMux.Handle(pattern, h)
}

func (m *routeMux) HandleFunc(pattern string, h func(http.ResponseWriter, *http.Request)) {
	m.Handle(pattern, http.HandlerFunc(h))
}

// probeMethods are the methods tried to tell a wrong method on a known API path from an unknown path.
var probeMethods = []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}

// notFound answers a request that no route matches: under /api/, JSON 405 when the path is known with another
// method and JSON 404 otherwise; elsewhere the not-found page with the list of pages.
func (s *Server) notFound(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.URL.Path, "/api/") {
		s.fail(w, r, errNotFound("no page at "+r.URL.Path+"; the pages are "+pagesText()))
		return
	}
	if allow := s.allowedMethods(r); len(allow) > 0 {
		list := strings.Join(allow, ", ")
		w.Header().Set("Allow", list)
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{
			"error": r.Method + " is not answered at " + r.URL.Path + "; it answers " + list,
		})
		return
	}
	writeJSON(w, http.StatusNotFound, map[string]string{
		"error": "no API route " + r.Method + " " + r.URL.Path + "; the API routes are listed in docs/PAGE.md",
	})
}

// allowedMethods are the methods a route other than the catch-all answers at r's path.
func (s *Server) allowedMethods(r *http.Request) []string {
	var allow []string
	for _, m := range probeMethods {
		if m == r.Method {
			continue
		}
		p := r.Clone(r.Context())
		p.Method = m
		if _, pattern := s.mux.Handler(p); pattern != "" && pattern != "/" {
			allow = append(allow, m)
		}
	}
	return allow
}
