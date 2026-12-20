package store

import (
	"fmt"
	"strings"
)

// FindRun finds a run by id across every project of the store (v2.3 SPEC §2): the repository and project of
// its run.json, or, once gc removed its folder, of its history line. ok is false for an id no project has.
// Whether the repository is allowed is the caller's question.
func (s *Store) FindRun(id string) (repo, project string, ok bool, err error) {
	id = strings.TrimSpace(id)
	if id == "" || strings.ContainsAny(id, `/\*?[`) {
		return "", "", false, nil
	}
	if dir, proj := s.findRun(id); dir != "" {
		rf, err := readRunFile(dir)
		if err != nil {
			return "", "", false, fmt.Errorf("run %s: %w", id, err)
		}
		if rf.Project != "" {
			proj = rf.Project
		}
		if rf.Repo == "" {
			r, err := s.openRun(id)
			if err != nil {
				return "", "", false, err
			}
			st, err := r.State()
			if err != nil {
				return "", "", false, err
			}
			rf.Repo = st.Repo
		}
		return rf.Repo, proj, true, nil
	}
	h, err := s.readHistory()
	if err != nil {
		return "", "", false, err
	}
	if l, found := h.byID[id]; found {
		return l.Repo, l.Project, true, nil
	}
	return "", "", false, nil
}

// FindRun is Store.FindRun.
func (q query) FindRun(id string) (repo, project string, ok bool, err error) { return q.s.FindRun(id) }
