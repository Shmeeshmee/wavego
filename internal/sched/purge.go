package sched

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/Shmeeshmee/wavego/internal/brief"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/purge"
)

// Purger is what the supervisor needs of the purge package (docs/DESIGN.md, "Purge"); tests replace it.
type Purger interface {
	PlanDocs(r core.Runner, repo core.Repo, run core.Run, plan *core.Plan) (commit, warning string, err error)
	AfterRun(r core.Runner, repo core.Repo, run core.Run, st core.RunState, o purge.Options) (purge.Result, error)
}

// purgePkg is the Purger of the purge package.
type purgePkg struct{}

func (purgePkg) PlanDocs(r core.Runner, repo core.Repo, run core.Run, p *core.Plan) (string, string, error) {
	return purge.PlanDocs(r, repo, run, p)
}

func (purgePkg) AfterRun(r core.Runner, repo core.Repo, run core.Run, st core.RunState, o purge.Options) (purge.Result, error) {
	return purge.AfterRun(r, repo, run, st, o)
}

// purgeErr turns an error of the purge into the text of a warning; "not implemented" says so plainly.
func purgeErr(what string, err error) string {
	if errors.Is(err, core.ErrNotImplemented) {
		return what + " is not implemented in this build of wavego; nothing was removed"
	}
	return fmt.Sprintf("%s failed: %v", what, err)
}

// keepPlan reports whether the plan folder stays on the feature branch: the plan's "# purge: keep" or the
// config's purge.plan = "keep" (INTERFACES §8).
func (r *runner) keepPlan() bool {
	return r.plan.Purge == "keep" || r.d.Cfg.Purge.Plan == "keep"
}

// purgePlan archives the plan folder and removes it from the feature branch in one commit (SPEC §7 point 1).
// It runs after the last integration and before the final push, and commits in the run checkout, on the feature
// branch (v2.11 SPEC R4); anything that goes wrong is a warning.
func (r *runner) purgePlan() {
	// A stored plan was never put on the branch, so there is nothing to remove (v1.9 SPEC §4).
	if r.keepPlan() || r.stored() {
		return
	}
	commit, warning, err := r.d.Purge.PlanDocs(r.d.Runner, r.workRepo(), r.run, r.plan)
	if err != nil {
		r.purgeWarn = append(r.purgeWarn, purgeErr("removing the plan folder "+r.plan.Dir, err))
		r.warn(0, "", r.purgeWarn[len(r.purgeWarn)-1])
		return
	}
	if warning != "" {
		r.purgeWarn = append(r.purgeWarn, warning)
		r.warn(0, "", warning)
	}
	if commit == "" {
		return
	}
	r.planCommit, r.planArchive = commit, filepath.Join(r.run.Dir(), "plan")
	r.say("the plan folder %s is archived in %s and removed from %s in %s", r.plan.Dir, r.planArchive, r.feature, commit)
}

// purgeAfter removes the merged package branches and the session files of the finished run and writes
// purge.done (SPEC §7 points 2 to 4). Its git work happens in the run checkout, whose HEAD is the feature
// branch the package branches were merged into. A purge never fails the run: what goes wrong is a warning.
func (r *runner) purgeAfter() {
	res, err := r.d.Purge.AfterRun(r.d.Runner, r.workRepo(), r.run, r.state(),
		purge.Options{Transcripts: r.d.Cfg.Purge.Transcripts, Branches: r.d.Cfg.Purge.Branches,
			ClaudeTranscripts: r.d.Cfg.Purge.ClaudeTranscripts})
	warnings := append([]string{}, r.purgeWarn...)
	if err != nil {
		w := purgeErr("the purge after the run", err)
		r.warn(0, "", w)
		warnings = append(warnings, w)
	}
	for _, w := range res.Warnings {
		r.warn(0, "", w)
	}
	warnings = append(warnings, res.Warnings...)
	if res.PlanCommit == "" {
		res.PlanCommit = r.planCommit
	}
	if res.PlanArchive == "" {
		res.PlanArchive = r.planArchive
	}
	if res.Branches == nil {
		res.Branches = []string{}
	}
	r.emitData(core.EvPurgeDone, 0, "", core.PurgeDoneData{PlanCommit: res.PlanCommit, PlanArchive: res.PlanArchive,
		Branches: res.Branches, Files: res.Files, Bytes: res.Bytes, Warnings: warnings})
	if res.Files > 0 || len(res.Branches) > 0 {
		r.say("purged %d file(s) (%d bytes) and %d branch(es)", res.Files, res.Bytes, len(res.Branches))
	}
}

// strictMCP resolves the MCP setting: the plan's "# mcp:", else the config's run.mcp; "none" starts sessions
// without the user's MCP servers (INTERFACES §8).
func (r *runner) strictMCP() bool {
	v := r.plan.MCP
	if v == "" {
		v = r.d.Cfg.Run.MCP
	}
	return v == "none"
}

// briefSize returns the size of a package brief and the name of its largest part; tests replace it.
var briefSize = func(out brief.Output) (bytes int, biggest string) { return out.Bytes, out.Biggest }

// checkBrief warns once when the brief of package id is above run.brief_warn.
func (r *runner) checkBrief(n int, id core.PackageID, out brief.Output) {
	limit := r.d.Cfg.Run.BriefWarn
	size, biggest := briefSize(out)
	if limit <= 0 || int64(size) <= limit {
		return
	}
	text := fmt.Sprintf("the brief of %s is %d bytes, above run.brief_warn (%d)", id, size, limit)
	if biggest != "" {
		text += fmt.Sprintf("; its biggest part is %q", biggest)
	}
	text += "; shorten the package's section or what it reads"
	if out.BytesWithInlined > out.Bytes {
		text += fmt.Sprintf("\nwith the files of its Reads line put in, the brief is %d bytes", out.BytesWithInlined)
	}
	r.warn(n, id, text)
}
