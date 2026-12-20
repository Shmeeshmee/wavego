package sched

import (
	"fmt"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// The run.json options of a run on a given base (v2.14 SPEC R1); a run without --base and --from records
// neither, as before.
const (
	optBase = "base"
	optFrom = "from"
)

// withBase makes --base the plan's base for this run: the base of its pull requests and of its packages.
// Without --base the plan keeps its own `# base:`.
func withBase(p *core.Plan, o Options) {
	if p != nil && o.Base != "" {
		p.Base = o.Base
	}
}

// cutFrom is the commit a missing feature branch is cut from: --from, else the run's base.
func cutFrom(o Options, base string) string {
	if o.From != "" {
		return o.From
	}
	return base
}

// checkBaseFrom refuses --base and --from with --after (the waiting run's branch is the earlier run's), and a
// --from that does not resolve to a commit. It changes nothing.
func checkBaseFrom(d Deps, o Options) error {
	if o.After != "" && (o.Base != "" || o.From != "") {
		return core.UsageErr(fmt.Errorf("--base and --from cannot be given with --after: a waiting run carries on from the run it waits for"))
	}
	if o.From != "" {
		if _, err := d.Repo.Head(o.From); err != nil {
			return core.UsageErr(fmt.Errorf("--from %s does not resolve to a commit: %v", o.From, err))
		}
	}
	return nil
}
