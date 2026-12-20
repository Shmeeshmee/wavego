package prepare

import "github.com/Shmeeshmee/wavego/internal/core"

// Options are the choices of a prepare beyond Do's arguments (v1.9 INTERFACES §5).
type Options struct {
	// BranchOnly makes the run's branch from the plan's base, when it does not exist, and the run checkout, and
	// commits nothing: a stored plan has no folder to commit. The main checkout is not looked at (v2.11 SPEC R3).
	BranchOnly bool
	// Source is where the plan is read from; nil: the folder planDir of the checkout. A stored plan is given
	// here, and planDir is then not read.
	Source core.PlanSource
}
