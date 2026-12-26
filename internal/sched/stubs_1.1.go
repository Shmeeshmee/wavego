package sched

import "github.com/Shmeeshmee/wavego/internal/core"

// Stand-ins for join.go, so that this package compiles alone. The integration deletes this file.

const stubNoMerging = "this build cannot merge the packages of a graph run"

type merger struct{ groups chan []core.PackageID }

func (r *runner) newMerger([]string) *merger { return &merger{groups: make(chan []core.PackageID)} }

func (m *merger) done(core.PackageID)             {}
func (m *merger) merged() <-chan []core.PackageID { return m.groups }
func (m *merger) failed() (string, bool, bool)    { return stubNoMerging, false, true }
func (m *merger) needNotes([]core.PackageID) bool { return false }
func (m *merger) close()                          { close(m.groups) }

func (r *runner) finishGraph([]string, []string) (ok, interrupted bool, reason string) {
	return false, false, stubNoMerging
}
