package web

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/Shmeeshmee/wavego/internal/hidden"
)

// Hidden is what the owner removed from the board (v2.28 SPEC S1); hidden.Store is one.
type Hidden interface {
	Load() (hidden.Set, error)
	Hide(now time.Time, by string, items ...hidden.Entry) error
	Restore(items ...hidden.Item) error
}

// hiddenSet is what is removed now; empty when nothing can be removed here, or when the file does not read,
// which is logged. The page that lists a kind still shows an active thing, whatever the set says.
func (s *Server) hiddenSet() hidden.Set {
	if s.hidden == nil {
		return hidden.Set{}
	}
	set, err := s.hidden.Load()
	if err != nil {
		slog.Warn("web: what was removed from the board cannot be read; everything is shown", "error", err)
		return hidden.Set{}
	}
	return set
}

// RemovedPage is the data of GET /removed and GET /api/removed. Package 1.7 fills it.
type RemovedPage struct {
	Entries []hidden.Entry `json:"entries"`
}

func (p RemovedPage) head() (string, string, bool) { return "Removed", "", false }

func (s *Server) removedData(*http.Request) (any, error) {
	return RemovedPage{Entries: append([]hidden.Entry{}, s.hiddenSet().List()...)}, nil
}

// hiddenPost is POST /api/hidden. Package 1.7 fills it.
func (s *Server) hiddenPost(w http.ResponseWriter, _ *http.Request) { notYet(w) }

// notYet answers a route that is registered before its work is there.
func notYet(w http.ResponseWriter) {
	writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Nothing was done: this is not available yet."})
}
