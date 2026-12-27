package sched

import (
	"os"
	"path/filepath"

	"github.com/Shmeeshmee/wavego/internal/budget"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/session"
)

// inlinedUse is which of the package's inlined reads (those of its last pkg.queued, or of the brief built again in the worktree) its sessions referred to,
// in a tool call of the stream file every session and resume of it appends to or in its report, and which
// they never used (v2.20 SPEC U1). A package whose brief inlined nothing, or that never started a session,
// has the zero Use: nothing is counted.
func (r *runner) inlinedUse(id core.PackageID, wt string) budget.Use {
	var inlined []string
	if evs, err := r.run.Events(); err == nil {
		for _, e := range evs {
			var d core.PkgQueuedData
			if e.Pkg == id && e.Type == core.EvPkgQueued && e.Decode(&d) == nil && d.Inlined != nil {
				inlined = d.Inlined
			}
			var w core.PkgWorktreeData
			if e.Pkg == id && e.Type == core.EvPkgWorktree && e.Decode(&w) == nil && w.Brief != nil {
				inlined = w.Brief.Inlined
			}
		}
	}
	if len(inlined) == 0 {
		return budget.Use{}
	}
	dir := r.run.PkgDir(id)
	stream := filepath.Join(dir, "stream.jsonl")
	if _, err := os.Stat(stream); err != nil {
		return budget.Use{}
	}
	calls, err := session.ToolCalls(stream)
	if err != nil {
		r.log.Warn("read the tool calls of a package failed", "pkg", id, "err", err)
	}
	tools := make([]budget.ToolInput, len(calls))
	for i, c := range calls {
		tools[i] = budget.ToolInput(c)
	}
	if wt == "" {
		wt = r.d.Repo.WorktreePath(r.plan.Prefix, id)
	}
	report, _ := os.ReadFile(filepath.Join(dir, "report.md"))
	return budget.Used(inlined, wt, r.root, tools, string(report))
}
