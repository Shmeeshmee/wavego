package forge

import (
	"errors"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// errNotYet is what the v2.25 forge calls return until they are built.
var errNotYet = errors.New("forge: not built yet")

// RerunFailed re-runs the failed jobs of each workflow run (v2.25 SPEC L2). A stub until it is built.
func (g *gh) RerunFailed(runIDs []string) error {
	return errNotYet
}

// BaseChecks returns the checks of a commit, the latest run per check name (v2.25 SPEC L3). A stub until it
// is built.
func (g *gh) BaseChecks(sha string) ([]core.Check, error) {
	return nil, errNotYet
}

// Behind reports whether a pull request is behind its base, with the base's head (v2.25 SPEC L1). A stub
// until it is built.
func (g *gh) Behind(number int) (bool, string, error) {
	return false, "", errNotYet
}
