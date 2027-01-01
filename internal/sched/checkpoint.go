package sched

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/brief"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/gitx"
)

// CheckpointFunc commits every change of a worktree that .gitignore does not exclude (gitx.Checkpoint).
type CheckpointFunc func(dir, message string) (commit string, made bool, err error)

// savedNote starts the part of a checkpointed package's reason that says where its work is and how to go on.
const savedNote = "; the work is saved in the checkpoint "

// checkpointStage is the stage of a session end whose work is checkpointed (v2.5 SPEC §3): stalled, ceiling,
// oom or stopped (by the owner), and session for a capped session killed by nobody knows what; "" for any other end.
func checkpointStage(end sessionEnd) string {
	switch {
	case end.startErr != "":
		return ""
	case end.stopped:
		return core.StageStopped
	case end.pressure, end.res.OOM, end.res.KillCause == core.KillMachine, end.res.KillCause == core.KillOomd:
		return core.StageOOM
	case end.res.KillCause != "" && end.capped:
		return core.StageSession
	}
	switch end.res.Timeout {
	case "stall", "idle":
		return core.StageStalled
	case "ceiling", "total":
		return core.StageCeiling
	}
	return ""
}

// endStopped finalizes a package whose session was stopped or failed. When the end is one SPEC §3
// checkpoints and the worktree holds changes, they are committed first, before the containers are stopped,
// and the package is left at the checkpoint's stage; otherwise it gets verdict, stage and reason.
func (r *runner) endStopped(ev evFn, n int, id core.PackageID, wt, branch, cpStage, verdict, stage, reason string) {
	if c := r.checkpoint(ev, n, id, wt, cpStage, reason); c != "" {
		r.finalize(ev, n, id, wt, core.VerdictLeft, cpStage, fmt.Sprintf("%s%s%s on %s; continue it with wave_resume (`wavego resume %s`)",
			reason, savedNote, c, branch, r.id), c)
		return
	}
	commit, _ := r.d.Repo.Head(branch)
	r.finalize(ev, n, id, wt, verdict, stage, reason, commit)
}

// checkpoint commits the changes of the worktree wt after its session ended for stage and emits
// pkg.checkpoint; it returns the commit, "" when stage is not a checkpoint's or there was nothing to commit.
// It never pushes.
func (r *runner) checkpoint(ev evFn, n int, id core.PackageID, wt, stage, reason string) string {
	if stage == "" || wt == "" || r.d.Checkpoint == nil {
		return ""
	}
	tracked, untracked, err := r.d.Repo.Dirty(wt)
	if err != nil {
		r.warn(n, id, fmt.Sprintf("the work of %s could not be checkpointed: %v", id, err))
		return ""
	}
	files := append(append([]string{}, tracked...), untracked...)
	if len(files) == 0 {
		return ""
	}
	sort.Strings(files)
	msg := fmt.Sprintf("%s(%s): %s%s)\n\n%s\n", r.plan.Prefix, id, gitx.CheckpointMarker, stage, oneLine(reason))
	c, made, err := r.d.Checkpoint(wt, msg)
	if err != nil {
		r.warn(n, id, fmt.Sprintf("the work of %s could not be checkpointed: %v", id, err))
		return ""
	}
	if !made || c == "" {
		return ""
	}
	ev(core.EvPkgCheckpoint, core.PkgCheckpointData{Pkg: id, Commit: c, Reason: stage, Files: files})
	r.say("%s: its work is saved in the checkpoint %s (%d files)", id, c, len(files))
	return c
}

// lastIsCheckpoint reports whether commit, the head of the package's branch, is a checkpoint: the run's
// last pkg.checkpoint of the package, or a commit whose subject has the checkpoint marker.
func (r *runner) lastIsCheckpoint(id core.PackageID, commit, baseHead string) bool {
	if commit == "" {
		return false
	}
	st := r.state()
	if p := st.Pkg(id); p != nil && p.Checkpoint != "" && p.Checkpoint == commit {
		return true
	}
	lines, err := r.d.Repo.Log(baseHead, commit)
	return err == nil && len(lines) > 0 && strings.Contains(lines[0], gitx.CheckpointMarker)
}

// continueInfo is what the brief of a left package continued from its branch says (v2.5 SPEC §3).
func (r *runner) continueInfo(run core.Run, p *core.PkgState, id core.PackageID, baseHead string) *brief.ContinueInfo {
	reason, _, _ := strings.Cut(p.Reason, savedNote)
	switch {
	case p.Stage != "" && reason != "":
		reason = p.Stage + ": " + reason
	case p.Stage != "":
		reason = p.Stage
	}
	branch := r.d.Repo.WorktreeBranch(r.plan.Prefix, id)
	c := &brief.ContinueInfo{Reason: reason}
	c.Log, _ = r.d.Repo.Log(baseHead, branch)
	if out, _, code, err := r.d.Runner.Run(context.Background(), r.root, "git", "diff", "--name-only", baseHead, branch); err == nil && code == 0 {
		for _, l := range strings.Split(out, "\n") {
			if l = strings.TrimSpace(l); l != "" {
				c.Files = append(c.Files, l)
			}
		}
	}
	if b, err := os.ReadFile(filepath.Join(run.Dir(), "packages", string(id), "report.md")); err == nil {
		c.PrevReport = string(b)
	}
	return c
}
