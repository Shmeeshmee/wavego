package land

import (
	"fmt"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// What is under a pull request whose base branch is not the default branch and not the head of an open
// pull request of this land (v1.7 SPEC §6).
const (
	belowNothing = ""       // nothing to do: the default branch, an open pull request, or nothing to ask
	belowMerged  = "merged" // the base's pull request was merged before this land: re-point
	belowClosed  = "closed" // closed without a merge: skip
	belowNone    = "none"   // no pull request has the base as its head: leave it, with a warning
	belowError   = "error"  // the forge could not say: leave it, with a warning
)

// below is the pull request under p, found by its base branch.
type below struct {
	kind  string
	lower core.PullRequest
	into  string // where lower was merged
	err   error
}

// defaulter is a forge that can say the repository's default branch (the gh forge can).
type defaulter interface {
	DefaultBranch() (string, error)
}

// defaultBranch returns the repository's default branch, asked once: from the forge, else from the remote's
// HEAD in the main checkout; "" when neither says.
func (r *runner) defaultBranch() string {
	r.defOnce.Do(func() {
		if d, ok := r.d.Forge.(defaulter); ok {
			if b, err := d.DefaultBranch(); err == nil && b != "" {
				r.defBranch = b
				return
			}
		}
		var out string
		_ = r.inMain(func() (err error) {
			out, err = r.gitIn(r.root, "symbolic-ref", "--quiet", "--short", "refs/remotes/"+r.remote+"/HEAD")
			return err
		})
		r.defBranch = strings.TrimPrefix(strings.TrimSpace(out), r.remote+"/")
	})
	return r.defBranch
}

// findBelow asks the forge for the pull request of p's base branch. Only the newest pull request of that
// branch counts; a base that is the default branch is never asked about.
func (r *runner) findBelow(p core.PullRequest) below {
	if p.Base == "" || p.FromFork {
		return below{}
	}
	def := r.defaultBranch()
	if p.Base == def {
		return below{}
	}
	lower, found, err := r.d.Forge.ByHead(p.Base)
	switch {
	case err != nil:
		return below{kind: belowError, err: err}
	case !found:
		if def == "" { // the default branch is not known: the base may well be it
			return below{}
		}
		return below{kind: belowNone}
	case lower.Number == p.Number:
		return below{}
	}
	switch lower.State {
	case core.PRStateMerged:
		into := lower.MergedInto
		if into == "" {
			into = lower.Base
		}
		if into == "" || into == p.Base {
			return below{}
		}
		return below{kind: belowMerged, lower: lower, into: into}
	case core.PRStateClosed:
		return below{kind: belowClosed, lower: lower}
	}
	return below{} // open: stacked on a pull request this land does not have, as before
}

// earlier deals with the pull request under x that is not part of this land: merged at any time before, x is
// re-pointed to where it went; closed without a merge, x is skipped with the reason; with no pull request
// at all, the base is left alone with a warning. It reports whether x was re-pointed; stop set: x ends with it.
func (x *pr) earlier() (retargeted bool, stop *result) {
	r := x.r
	b := r.findBelow(x.p)
	switch b.kind {
	case belowMerged:
		return x.repoint(b.lower.Number, b.into)
	case belowClosed:
		return false, &result{verdict: core.VerdictSkipped, reason: fmt.Sprintf(
			"stacked on #%d (%s), which was closed without being merged; re-point this pull request or reopen #%d, then land again",
			b.lower.Number, x.p.Base, b.lower.Number)}
	case belowNone:
		r.warn(x.id, fmt.Sprintf("#%d: its base %s is not the default branch %s and no pull request has it as its head; the base is left as it is",
			x.p.Number, x.p.Base, r.defaultBranch()))
	case belowError:
		r.warn(x.id, fmt.Sprintf("#%d: finding the pull request of its base %s failed: %v; the base is left as it is", x.p.Number, x.p.Base, b.err))
	}
	return false, nil
}

// repoint re-points x from its base to into, where the pull request dep under it was merged, and records it.
func (x *pr) repoint(dep int, into string) (retargeted bool, stop *result) {
	r := x.r
	from := x.p.Base
	if err := r.d.Forge.SetBase(x.p.Number, into); err != nil {
		return false, &result{verdict: core.VerdictLeft, stage: core.StagePR, commit: x.head,
			reason: fmt.Sprintf("#%d was merged, but re-pointing this pull request from %s to %s failed: %v", dep, from, into, err)}
	}
	x.p.Base = into
	x.ev(core.EvLandRetargeted, core.LandRetargetedData{PR: x.p.Number, From: from, To: into})
	r.say("#%d: re-pointed from %s to %s, where #%d was merged", x.p.Number, from, into, dep)
	return true, nil
}

// dryBelow says in the dry run what would be done about the pull request under p, or "".
func (r *runner) dryBelow(p core.PullRequest) string {
	b := r.findBelow(p)
	switch b.kind {
	case belowMerged:
		return fmt.Sprintf("stacked on #%d, merged into %s before this land: would be re-pointed from %s to %s, "+
			"brought up to date and CI awaited again", b.lower.Number, b.into, p.Base, b.into)
	case belowClosed:
		return fmt.Sprintf("stacked on #%d, which was closed without being merged: would be skipped", b.lower.Number)
	case belowNone:
		return fmt.Sprintf("its base %s is not the default branch and no pull request has it as its head: the base is left as it is", p.Base)
	case belowError:
		return fmt.Sprintf("finding the pull request of its base %s failed: %v", p.Base, b.err)
	}
	return ""
}

// inMain runs fn, which runs git in the main checkout, behind the one lock: two git commands there at once
// can race on .git/config (a worktree add with -b and a push both write the upstream) and on the worktree list.
func (r *runner) inMain(fn func() error) error {
	r.mainMu.Lock()
	defer r.mainMu.Unlock()
	return fn()
}
