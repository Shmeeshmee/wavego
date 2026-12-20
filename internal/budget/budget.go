// Package budget gives each package of a run a turn budget, says when a session is past it, and finds the
// inlined reads of a brief that a session never used (v2.20 SPEC B1, B2, U1).
package budget

import (
	"encoding/json"
	"time"
)

// The sources of a turn budget, in the order they are tried.
const (
	SourceColumn   = "column"   // the package's turns column in RUN.tsv
	SourceHeader   = "header"   // the plan's "# turns:" header
	SourceEstimate = "estimate" // the median turns of earlier packages of the same project and type
	SourceDefault  = "default"  // too few earlier packages: the default, scaled by brief size
)

// Budget is a package's turn budget and where it came from.
type Budget struct {
	Turns  int
	Source string // SourceColumn, SourceHeader, SourceEstimate or SourceDefault
	Basis  int    // how many earlier packages the estimate rests on
}

// Sample is one earlier package the estimate learns from: its project and type, the main-thread turns of its
// sessions, the size of its brief with the inlined reads, and when it ended.
type Sample struct {
	Project, Type     string
	Turns, BriefBytes int
	At                time.Time
}

// WrapUpPrompt is the prompt of the session resumed after it passed its turn budget (SPEC B2).
const WrapUpPrompt = "You are past this package's turn budget. Wrap up now: commit what is done and sound, write the report with STATUS: stopped if the Done when does not hold yet, and list what is left as integration: notes, one per line. Do not start new work."

// Over reports whether turns are past the budget times margin, when the session must wrap up. A margin of 0
// turns the wrap-up off, and a budget of no turns is never passed.
func Over(turns int, b Budget, margin float64) bool {
	if margin <= 0 || b.Turns <= 0 {
		return false
	}
	return float64(turns) > float64(b.Turns)*margin
}

// Use is which of a brief's inlined reads a package's sessions referred to and which they never used, as
// repository-relative paths.
type Use struct{ Used, Unused []string }

// ToolInput is one tool call of a session: the tool's name and its input as the stream gave it.
type ToolInput struct {
	Name  string
	Input json.RawMessage
}
