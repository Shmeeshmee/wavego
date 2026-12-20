package budget

import "github.com/Shmeeshmee/wavego/internal/core"

// Estimate is the turn budget of pkg of plan p: its turns column, else the plan's "# turns:", else the median
// turns of the project's earlier packages of its type in history, scaled by briefBytes (SPEC B1).
//
// A stub of the contracts package: it returns the zero Budget until the estimate is written.
func Estimate(pkg core.Package, p *core.Plan, project string, briefBytes int, history []Sample) Budget {
	return Budget{}
}
