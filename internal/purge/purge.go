// Package purge removes what a finished run leaves behind: the plan folder on the feature branch (archived in
// the run folder), merged package branches and session files (docs/DESIGN.md, "Purge").
//
// Every git command goes through core.Runner. Branches are deleted with `branch -d` only, never `-D`, and only
// under wt/<prefix>/ and pr/<prefix>/; nothing here forces or resets.
package purge

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// Options are the purge settings of the config.
type Options struct {
	Transcripts string // config value: "finish" | "read" | "keep"
	Branches    bool
	// ClaudeTranscripts also removes the transcripts Claude Code itself kept for the run's sessions
	// (purge.claude_transcripts, INTERFACES v1.2 §6).
	ClaudeTranscripts bool
}

// Result is what a purge removed, and what it could not.
type Result struct {
	PlanCommit, PlanArchive string
	Branches                []string
	Files                   int
	Bytes                   int64
	Warnings                []string
	// Checkouts are the run checkouts removed (or, in a dry run, that would be); KeptCheckouts the ones of
	// finished runs kept for their uncommitted files (v2.11 SPEC R7).
	Checkouts, KeptCheckouts []string
}

// The values of purge.transcripts.
const (
	TranscriptsFinish = "finish"
	TranscriptsRead   = "read"
	TranscriptsKeep   = "keep"
)

// ArchiveName is the folder of the run folder that holds the archived plan folder.
const ArchiveName = "plan"

// sessionFiles are the files of a package or batch folder that a purge removes (SPEC §7 point 3). The logs of
// checks that passed are removed too; everything else stays.
var sessionFiles = []string{"stream.jsonl", "stderr.log", "brief.md", "prompt.txt", "mem.jsonl"}

// git runs git -C root args through r and returns its stdout; a non-zero exit is an error with git's message.
func git(r core.Runner, root string, args ...string) (string, error) {
	out, errOut, exit, err := r.Run(context.Background(), root, "git", append([]string{"-C", root}, args...)...)
	if err != nil {
		return out, fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	if exit != 0 {
		msg := strings.TrimSpace(errOut)
		if msg == "" {
			msg = strings.TrimSpace(out)
		}
		return out, fmt.Errorf("git %s: exit %d: %s", strings.Join(args, " "), exit, msg)
	}
	return out, nil
}

// gitOK runs git -C root args through r and reports whether it exited 0.
func gitOK(r core.Runner, root string, args ...string) bool {
	_, _, exit, err := r.Run(context.Background(), root, "git", append([]string{"-C", root}, args...)...)
	return err == nil && exit == 0
}

// PlanDocs archives the plan folder into <run dir>/plan and removes it from the feature branch in one commit.
// Called by the supervisor after the last integration and before the final push. It does nothing, and says why
// in a warning, when the folder has uncommitted changes or is not tracked.
func PlanDocs(r core.Runner, repo core.Repo, run core.Run, plan *core.Plan) (commit string, warning string, err error) {
	if plan == nil || strings.TrimSpace(plan.Dir) == "" {
		return "", "the run has no plan folder to remove", nil
	}
	dir := filepath.ToSlash(filepath.Clean(plan.Dir))
	if dir == "." || dir == ".." || strings.HasPrefix(dir, "../") || filepath.IsAbs(plan.Dir) {
		return "", fmt.Sprintf("the plan folder %s is not inside the repository; it stays", plan.Dir), nil
	}
	root := repo.Root()
	out, err := git(r, root, "ls-files", "-z", "--", dir)
	if err != nil {
		return "", "", err
	}
	var files []string
	for _, f := range strings.Split(out, "\x00") {
		if f != "" {
			files = append(files, f)
		}
	}
	if len(files) == 0 {
		return "", fmt.Sprintf("the plan folder %s is not tracked by git; it stays", dir), nil
	}
	status, err := git(r, root, "status", "--porcelain", "--untracked-files=all", "--", dir)
	if err != nil {
		return "", "", err
	}
	if strings.TrimSpace(status) != "" {
		return "", fmt.Sprintf("the plan folder %s has uncommitted changes; it stays: commit or remove them, then "+
			"remove the folder by hand", dir), nil
	}

	archive := filepath.Join(run.Dir(), ArchiveName)
	for _, f := range files {
		rel := strings.TrimPrefix(f, dir+"/")
		if err := copyFile(filepath.Join(root, filepath.FromSlash(f)), filepath.Join(archive, filepath.FromSlash(rel))); err != nil {
			return "", fmt.Sprintf("archiving the plan folder %s to %s failed: %v; the folder stays", dir, archive, err), nil
		}
	}

	if _, err := git(r, root, "rm", "-r", "-q", "--", dir); err != nil {
		return "", "", err
	}
	prefix := plan.Prefix
	if prefix == "" {
		prefix = "wave"
	}
	msg := fmt.Sprintf("%s(purge): remove %s", prefix, dir)
	if _, err := git(r, root, "commit", "-q", "-m", msg, "--", dir); err != nil {
		// Put the folder back so the feature branch is as it was; the archive stays in the run folder.
		if _, rerr := git(r, root, "checkout", "HEAD", "--", dir); rerr != nil {
			return "", "", fmt.Errorf("%w; restoring %s failed too: %v; run `git checkout HEAD -- %s`", err, dir, rerr, dir)
		}
		return "", "", fmt.Errorf("%w; the plan folder %s is back as it was", err, dir)
	}
	head, err := git(r, root, "rev-parse", "--short", "HEAD")
	if err != nil {
		return "", "", err
	}
	return strings.TrimSpace(head), "", nil
}

// copyFile copies the regular file src to dst, creating dst's folder.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	o, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(o, in); err != nil {
		_ = o.Close()
		return err
	}
	return o.Close()
}

// AfterRun removes merged package branches, session files and, with o.ClaudeTranscripts, Claude Code's own
// transcripts of the sessions of a run whose batches are all done (the
// supervisor calls it just before run.finished). For any other run it does nothing. It never returns an error
// for a single thing it could not remove; that is a warning in Result.
func AfterRun(r core.Runner, repo core.Repo, run core.Run, st core.RunState, o Options) (Result, error) {
	var res Result
	if !allDone(st) {
		return res, nil
	}
	if fi, err := os.Stat(filepath.Join(run.Dir(), ArchiveName)); err == nil && fi.IsDir() {
		res.PlanArchive = filepath.Join(run.Dir(), ArchiveName)
	}
	root := repo.Root()
	if o.Branches {
		for _, b := range mergedBranches(r, repo, st) {
			if _, err := git(r, root, "branch", "-d", b); err != nil {
				res.Warnings = append(res.Warnings, fmt.Sprintf("branch %s stays: %v", b, err))
				continue
			}
			res.Branches = append(res.Branches, b)
		}
		if _, err := git(r, root, "worktree", "prune"); err != nil {
			res.Warnings = append(res.Warnings, err.Error())
		}
	}
	if o.Transcripts == TranscriptsFinish || o.Transcripts == "" {
		n, b, err := Transcripts(run, st)
		res.Files, res.Bytes = n, b
		if err != nil {
			res.Warnings = append(res.Warnings, err.Error())
		}
	}
	if o.ClaudeTranscripts {
		dirs, ids := runSessions(repo, run, st)
		n, b, err := ClaudeTranscripts("", dirs, ids)
		res.Files += n
		res.Bytes += b
		if err != nil {
			res.Warnings = append(res.Warnings, "Claude Code transcripts: "+err.Error())
		}
	}
	return res, nil
}

// allDone reports whether the run has batches and every one of them is done.
func allDone(st core.RunState) bool {
	if len(st.Batches) == 0 {
		return false
	}
	for _, b := range st.Batches {
		if b.Status != core.BatchDone {
			return false
		}
	}
	return true
}

// mergedBranches returns the wt/<prefix>/<pkg> branches of the run that exist and that the feature branch
// contains, sorted.
func mergedBranches(r core.Runner, repo core.Repo, st core.RunState) []string {
	if st.Prefix == "" || st.Feature == "" {
		return nil
	}
	root := repo.Root()
	want := "wt/" + st.Prefix + "/"
	seen := map[string]bool{}
	var out []string
	for _, b := range st.Batches {
		for _, p := range b.Packages {
			br := repo.WorktreeBranch(st.Prefix, p.ID)
			if !strings.HasPrefix(br, want) || seen[br] {
				continue
			}
			seen[br] = true
			hash, err := git(r, root, "rev-parse", "--verify", "-q", "refs/heads/"+br)
			hash = strings.TrimSpace(hash)
			if err != nil || hash == "" {
				continue // gone already
			}
			if gitOK(r, root, "merge-base", "--is-ancestor", hash, "refs/heads/"+st.Feature) {
				out = append(out, br)
			}
		}
	}
	sort.Strings(out)
	return out
}

// live reports whether a session of the run may still be writing its files.
func live(st core.RunState) bool {
	for _, b := range st.Batches {
		for _, p := range b.Packages {
			if p.Status == core.PkgQueued || p.Status == core.PkgRunning {
				return true
			}
		}
	}
	return false
}

// Transcripts removes the session files of one ended run (used by AfterRun, by gc, and when a run is marked
// read with purge.transcripts = "read").
func Transcripts(run core.Run, st core.RunState) (files int, bytes int64, err error) {
	if live(st) {
		return 0, 0, fmt.Errorf("run %s still has a package queued or running; its session files stay", run.ID())
	}
	items, err := transcriptFiles(run)
	var errs []error
	if err != nil {
		errs = append(errs, err)
	}
	for _, it := range items {
		if rerr := os.Remove(it.path); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
			errs = append(errs, rerr)
			continue
		}
		files++
		bytes += it.size
	}
	return files, bytes, errors.Join(errs...)
}

// item is a file or folder a purge removes, with its size.
type item struct {
	path string
	size int64
}

// transcriptFiles lists the session files of a run's package and batch folders and the logs of its checks
// that passed (and never failed under the same name).
func transcriptFiles(run core.Run) ([]item, error) {
	status, err := checkStatus(run)
	var items []item
	for _, dir := range sessionDirs(run.Dir()) {
		for _, name := range sessionFiles {
			p := filepath.Join(dir, name)
			if fi, err := os.Lstat(p); err == nil && fi.Mode().IsRegular() {
				items = append(items, item{p, fi.Size()})
			}
		}
		entries, _ := os.ReadDir(filepath.Join(dir, "checks"))
		for _, e := range entries {
			if !strings.HasSuffix(e.Name(), ".log") {
				continue
			}
			p := filepath.Join(dir, "checks", e.Name())
			if passed, ok := status[logKey(p)]; !ok || !passed {
				continue
			}
			if fi, err := os.Lstat(p); err == nil && fi.Mode().IsRegular() {
				items = append(items, item{p, fi.Size()})
			}
		}
	}
	return items, err
}

// sessionDirs returns the run's packages/<pkg>, batches/<n> and batches/<n>/joins/<k> folders.
func sessionDirs(runDir string) []string {
	var out []string
	subs := []string{"packages", "batches"}
	joins, _ := filepath.Glob(filepath.Join(runDir, "batches", "*", "joins"))
	for _, j := range joins {
		if rel, err := filepath.Rel(runDir, j); err == nil {
			subs = append(subs, rel)
		}
	}
	for _, sub := range subs {
		entries, _ := os.ReadDir(filepath.Join(runDir, sub))
		for _, e := range entries {
			if e.IsDir() {
				out = append(out, filepath.Join(runDir, sub, e.Name()))
			}
		}
	}
	return out
}

// checkStatus maps each check log of the run (by logKey) to true when every check.finished naming it passed,
// false when one failed. Logs no event names are not in the map.
func checkStatus(run core.Run) (map[string]bool, error) {
	m := map[string]bool{}
	mark := func(base string, e core.Event) {
		var d core.CheckFinishedData
		if e.Type != core.EvCheckFinished || e.Decode(&d) != nil || d.Log == "" {
			return
		}
		k := logKey(resolveLog(base, d.Log))
		if !d.OK {
			m[k] = false
		} else if _, seen := m[k]; !seen {
			m[k] = true
		}
	}
	events, err := run.Events()
	st := core.Fold(events)
	for _, e := range events {
		base := filepath.Join(run.Dir(), "packages", string(e.Pkg))
		if e.Pkg == core.IntegrationPkg(e.Batch) {
			base = filepath.Join(run.Dir(), "batches", strconv.Itoa(e.Batch))
		} else if j := st.Join(e.Pkg); j != nil {
			base = core.JoinDir(run.Dir(), j.K)
		}
		mark(base, e)
	}
	// Check events a session wrote that were not copied into the run's events (yet).
	for _, dir := range sessionDirs(run.Dir()) {
		for _, name := range []string{"events.jsonl", "events.jsonl.copied"} {
			f, ferr := os.Open(filepath.Join(dir, "checks", name))
			if ferr != nil {
				continue
			}
			sc := bufio.NewScanner(f)
			sc.Buffer(make([]byte, 64<<10), 4<<20)
			for sc.Scan() {
				var e core.Event
				if json.Unmarshal(sc.Bytes(), &e) == nil {
					mark(dir, e)
				}
			}
			_ = f.Close()
		}
	}
	return m, err
}

// resolveLog makes a check log path absolute against the package or batch folder base.
func resolveLog(base, log string) string {
	if filepath.IsAbs(log) {
		return log
	}
	if !strings.ContainsRune(log, '/') {
		return filepath.Join(base, "checks", log)
	}
	return filepath.Join(base, log)
}

// logKey is the last four parts of a log path, such as packages/1.3/checks/2-go-test.log, so the same log
// matches whatever folder the run folder was reached through.
func logKey(p string) string {
	parts := strings.Split(filepath.ToSlash(filepath.Clean(p)), "/")
	if len(parts) > 4 {
		parts = parts[len(parts)-4:]
	}
	return strings.Join(parts, "/")
}

// Sweep is `wavego purge`: leftovers of every finished run of this repository (SPEC §7), and its run checkouts
// (Checkouts, v2.11 SPEC R7). With claude, it also removes Claude Code's own transcripts of the sessions of
// every finished run (ClaudeTranscripts).
func Sweep(r core.Runner, repo core.Repo, st core.Store, pub core.Publisher, dryRun, claude bool, out io.Writer) (Result, error) {
	var res Result
	root := repo.Root()
	sums, err := st.Runs(core.RunFilter{Repo: root})
	if err != nil {
		return res, err
	}
	verb := "removed"
	if dryRun {
		verb = "would remove"
	}
	warn := func(format string, a ...any) {
		w := fmt.Sprintf(format, a...)
		res.Warnings = append(res.Warnings, w)
		fmt.Fprintf(out, "warning: %s\n", w)
	}

	// A prefix with an unfinished run keeps its branches, worktrees and .git/wavego folder.
	busy := map[string]bool{}
	for _, s := range sums {
		if s.Status != core.RunFinished {
			busy[s.Prefix] = true
		}
	}
	// Oldest first, so the output reads in the order the runs happened.
	sort.SliceStable(sums, func(i, j int) bool { return sums[i].Started.Before(sums[j].Started) })

	doneBranches := map[string]bool{}
	finished := map[string]bool{}
	deleteBranch := func(b, why string) {
		if doneBranches[b] {
			return
		}
		doneBranches[b] = true
		if !dryRun {
			if _, err := git(r, root, "branch", "-d", b); err != nil {
				warn("branch %s stays: %v", b, err)
				return
			}
		}
		res.Branches = append(res.Branches, b)
		fmt.Fprintf(out, "%s branch %s (%s)\n", verb, b, why)
	}

	for _, s := range sums {
		if s.Status != core.RunFinished {
			fmt.Fprintf(out, "skipped run %s: %s, not finished\n", s.ID, s.Status)
			continue
		}
		run, err := st.OpenRun(s.ID)
		if err != nil {
			warn("run %s: %v", s.ID, err)
			continue
		}
		state, err := run.State()
		if err != nil {
			warn("run %s: %v", s.ID, err)
			continue
		}
		if state.Prefix == "" {
			state.Prefix = s.Prefix
		}
		if state.Feature == "" {
			state.Feature = s.Feature
		}
		prefix := state.Prefix

		if !busy[prefix] && prefix != "" {
			finished[prefix] = true
			for _, b := range mergedBranches(r, repo, state) {
				deleteBranch(b, "contained in "+state.Feature)
			}
			for _, b := range mergedPRBranches(r, root, run, prefix, pub, warn) {
				deleteBranch(b, "its pull request is merged")
			}
			for _, it := range staleWorktrees(repo, state) {
				if !dryRun {
					if err := os.RemoveAll(it.path); err != nil {
						warn("worktree folder %s stays: %v", it.path, err)
						continue
					}
				}
				res.Files++
				res.Bytes += it.size
				fmt.Fprintf(out, "%s worktree folder %s (%s)\n", verb, it.path, Size(it.size))
			}
		}

		items, err := transcriptFiles(run)
		if err != nil {
			warn("run %s: %v", s.ID, err)
		}
		for _, it := range items {
			if !dryRun {
				if err := os.Remove(it.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
					warn("%v", err)
					continue
				}
			}
			res.Files++
			res.Bytes += it.size
			fmt.Fprintf(out, "%s %s (%s)\n", verb, it.path, Size(it.size))
		}

		if claude {
			dirs, ids := runSessions(repo, run, state)
			for _, it := range claudeFiles("", dirs, ids) {
				if !dryRun {
					if err := os.Remove(it.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
						warn("Claude Code transcript %v", err)
						continue
					}
				}
				res.Files++
				res.Bytes += it.size
				fmt.Fprintf(out, "%s Claude Code transcript %s (%s)\n", verb, it.path, Size(it.size))
			}
		}
	}

	prefixes := make([]string, 0, len(finished))
	for p := range finished {
		prefixes = append(prefixes, p)
	}
	sort.Strings(prefixes)
	for _, p := range prefixes {
		dir := filepath.Join(repo.CommonDir(), "wavego", p)
		if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
			continue
		}
		if active, ok, err := st.Active(root, p); err != nil {
			continue // an unreadable active file: leave the folder to the owner
		} else if ok {
			if as, err := active.State(); err != nil || as.Status != core.RunFinished {
				continue
			}
		}
		size := dirSize(dir)
		if !dryRun {
			if err := os.RemoveAll(dir); err != nil {
				warn("%s stays: %v", dir, err)
				continue
			}
		}
		res.Files++
		res.Bytes += size
		fmt.Fprintf(out, "%s %s (%s)\n", verb, dir, Size(size))
	}

	co, err := Checkouts(r, st, root, dryRun, out)
	if err != nil {
		warn("run checkouts: %v", err)
	}
	res.Checkouts, res.KeptCheckouts = co.Checkouts, co.KeptCheckouts
	res.Files += co.Files
	res.Bytes += co.Bytes
	res.Warnings = append(res.Warnings, co.Warnings...)

	if !dryRun {
		if _, err := git(r, root, "worktree", "prune"); err != nil {
			warn("%v", err)
		}
	}
	if len(res.Branches) == 0 && res.Files == 0 {
		fmt.Fprintln(out, "nothing to remove")
	} else {
		fmt.Fprintf(out, "%s %d branch(es) and %d file(s) or folder(s), %s\n", verb, len(res.Branches), res.Files, Size(res.Bytes))
	}
	return res, nil
}

// mergedPRBranches returns the pr/<prefix>/ branches the run opened pull requests from that exist locally and
// whose pull request is merged.
func mergedPRBranches(r core.Runner, root string, run core.Run, prefix string, pub core.Publisher, warn func(string, ...any)) []string {
	if pub == nil {
		return nil
	}
	events, err := run.Events()
	if err != nil {
		warn("run %s: %v", run.ID(), err)
	}
	want := "pr/" + prefix + "/"
	seen := map[string]bool{}
	var out []string
	for _, e := range events {
		var d core.PROpenedData
		if e.Type != core.EvPROpened || e.Decode(&d) != nil || d.URL == "" || !strings.HasPrefix(d.Head, want) || seen[d.Head] {
			continue
		}
		seen[d.Head] = true
		if !gitOK(r, root, "rev-parse", "--verify", "-q", "refs/heads/"+d.Head) {
			continue
		}
		merged, err := pub.Merged(d.URL)
		if err != nil {
			warn("branch %s stays: could not tell whether %s is merged: %v", d.Head, d.URL, err)
			continue
		}
		if merged {
			out = append(out, d.Head)
		}
	}
	return out
}

// staleWorktrees returns the worktree folders of the run's packages that are still on disk but that git no
// longer knows as worktrees. Only folders whose .git is a file (a linked worktree's marker) are listed.
func staleWorktrees(repo core.Repo, st core.RunState) []item {
	var out []item
	seen := map[string]bool{}
	for _, b := range st.Batches {
		for _, p := range b.Packages {
			path := repo.WorktreePath(st.Prefix, p.ID)
			if seen[path] {
				continue
			}
			seen[path] = true
			fi, err := os.Lstat(path)
			if err != nil || !fi.IsDir() {
				continue
			}
			g, err := os.Lstat(filepath.Join(path, ".git"))
			if err != nil || !g.Mode().IsRegular() || repo.IsWorktree(path) {
				continue
			}
			out = append(out, item{path, dirSize(path)})
		}
	}
	return out
}

// dirSize returns the bytes of every regular file under dir.
func dirSize(dir string) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}

// Size formats bytes for people: 512 B, 1.5 KiB, 3.0 MiB, 2.1 GiB.
func Size(n int64) string {
	const k = 1024
	switch {
	case n < k:
		return fmt.Sprintf("%d B", n)
	case n < k*k:
		return fmt.Sprintf("%.1f KiB", float64(n)/k)
	case n < k*k*k:
		return fmt.Sprintf("%.1f MiB", float64(n)/(k*k))
	default:
		return fmt.Sprintf("%.1f GiB", float64(n)/(k*k*k))
	}
}
