package mcp

import (
	"fmt"
	"strings"
)

// findRun finds a run by id in the allowed repositories alone (v2.3 SPEC §2): the store looks in every
// project, and a run whose repository is not allowed is refused as an id found nowhere. It returns the
// normalized repository.
func (s *server) findRun(id string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return "", fmt.Errorf("give run, a run id; wave_status lists the active ones")
	}
	repo, _, ok, err := s.d.Store.Query().FindRun(id)
	if err != nil {
		return "", err
	}
	if n := normRepo(repo); ok && n != "" && s.ok(n) {
		return n, nil
	}
	return "", fmt.Errorf("run %s is in no allowed repository; wave_status lists the runs of the allowed ones", id)
}
