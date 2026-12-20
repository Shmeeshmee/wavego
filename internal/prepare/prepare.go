// Package prepare makes a run's branch and run checkout and commits its plan folder there, so a plan that was
// only written into a repository can start with no terminal (v1.4 SPEC §7, v2.11 SPEC R3).
package prepare

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/plan"
)

// Result is what Do did, or would do with dryRun.
type Result struct {
	Branch, From, Commit string   // From: the base the branch is made from, "" when it existed; Commit "" when nothing was committed
	Created              bool     // the branch is new
	Plan                 []string // the paths committed
	BranchOnly           bool     // Options.BranchOnly: nothing is ever committed
	Main                 string   // the main checkout, never changed unless Shared
	Checkout             string   // the run checkout the plan is committed in
	CheckoutCreated      bool     // the run checkout is new
	Shared               bool     // the branch is checked out in the clean main checkout, which is the run checkout
}

// Line is the first line of the output of a prepared run: the branch, the checkout, the commit, and that the
// main checkout is unchanged. A Result without Checkout or Main leaves those parts out.
func (r Result) Line(dryRun bool) string {
	what := "on " + r.Branch
	if r.Created {
		what = fmt.Sprintf("created %s from %s", r.Branch, r.From)
	}
	switch {
	case r.Shared:
		what += fmt.Sprintf(", which is checked out in your folder %s, where the run works", r.Main)
	case r.Checkout == "":
	case r.CheckoutCreated:
		what += " in the new run checkout " + r.Checkout
	default:
		what += " in the run checkout " + r.Checkout
	}
	commit := "nothing to commit"
	switch {
	case r.BranchOnly:
		commit = "the plan is kept outside the repository, so nothing is committed"
	case dryRun && len(r.Plan) > 0:
		commit = fmt.Sprintf("would commit %d plan files", len(r.Plan))
	case r.Commit != "":
		commit = fmt.Sprintf("committed %d plan files as %s", len(r.Plan), r.Commit)
	}
	prefix := "prepare: "
	if dryRun {
		prefix = "prepare (dry run): "
	}
	line := prefix + what + "; " + commit
	if !r.Shared && r.Main != "" {
		line += fmt.Sprintf("; your folder %s is unchanged", r.Main)
	}
	return line
}

// Do prepares the run of the plan folder planDir of repo's main checkout (SPEC R3). dryRun reports what it
// would do. Every refusal is a core.UsageErr that names what is in the way.
//
// The plan folder is read from the main checkout's working tree, committed or not, and copied into the run
// checkout (made with EnsureRunCheckout, so the run reuses it), where it is committed alone. The main checkout
// is only read, whatever branch it is on and whatever else it holds. Git runs through r and never with stash,
// reset, clean, checkout --, push, merge or rebase; every check is made before anything changes, so a refusal
// leaves every checkout as it was.
func Do(r core.Runner, repo core.Repo, st core.Store, planDir string, dryRun bool) (Result, error) {
	return DoWith(r, repo, st, planDir, dryRun, Options{})
}

// DoWith is Do with opts (v1.9). With opts.BranchOnly it makes the branch from the plan's base and the run
// checkout, and nothing else.
func DoWith(r core.Runner, repo core.Repo, st core.Store, planDir string, dryRun bool, opts Options) (Result, error) {
	main := repo.MainCheckout()
	g := gitIn{r: r, dir: main}

	// The plan folder and its RUN.tsv, or the plan source given.
	src := opts.Source
	if src == nil {
		rel, err := relPlan(main, planDir)
		if err != nil {
			return Result{}, core.UsageErr(err)
		}
		src = plan.RepoDir(main, rel)
	}
	p, err := plan.Load(src)
	if err != nil {
		return Result{}, core.UsageErr(fmt.Errorf("prepare: %w", err))
	}
	dir := p.Dir
	inRepo := !opts.BranchOnly && src.Kind() == core.PlanRepo
	res := Result{Branch: "feat/" + p.Prefix, BranchOnly: opts.BranchOnly, Main: main}

	// Nothing in the way.
	if st != nil {
		if run, ok, err := st.Active(main, p.Prefix); err != nil {
			return Result{}, core.UsageErr(fmt.Errorf("prepare: %w", err))
		} else if ok {
			if s, err := run.State(); err != nil || (s.Status != core.RunFinished && s.Status != core.RunCancelled) {
				return Result{}, core.UsageErr(fmt.Errorf("prepare: run %s of %s did not finish; continue it with `wavego resume %s` instead",
					run.ID(), p.Prefix, dir))
			}
		}
	}

	// The branch: kept when it exists, else made from the plan's base.
	tip, _ := g.out("rev-parse", "--verify", "--quiet", "refs/heads/"+res.Branch+"^{commit}")
	if tip == "" {
		res.Created = true
		res.From = p.Base
		if c, _ := g.out("rev-parse", "--verify", "--quiet", p.Base+"^{commit}"); c == "" {
			return Result{}, core.UsageErr(fmt.Errorf("prepare: the plan %s starts from its base branch %s, which is not a commit in %s; name an existing branch in its `# base:` line, then run again",
				dir, p.Base, main))
		}
	}

	// The checkout: the run checkout, or the main checkout when the branch is checked out there and it is clean.
	rcPath := repo.RunCheckoutPath(p.Prefix)
	at, err := repo.CheckedOutAt(res.Branch)
	if err != nil {
		return Result{}, err
	}
	switch {
	case at != "" && same(at, main):
		tracked, untracked, err := repo.At(main).Dirty("")
		if err != nil {
			return Result{}, err
		}
		if outside := outsidePlan(append(tracked, untracked...), dir, inRepo); len(outside) > 0 {
			return Result{}, core.UsageErr(fmt.Errorf("prepare: %s is checked out in your folder %s, which has %d uncommitted or untracked paths: %s; switch that folder to another branch, then start again",
				res.Branch, main, len(outside), strings.Join(outside, ", ")))
		}
		res.Shared, res.Checkout = true, main
	case at != "" && !same(at, rcPath):
		return Result{}, core.UsageErr(fmt.Errorf("prepare: %s is checked out in %s; switch that folder to another branch, then start again", res.Branch, at))
	default:
		res.Checkout = rcPath
		if _, err := os.Lstat(rcPath); err != nil {
			res.CheckoutCreated = true
			break
		}
		if at == "" || !repo.IsWorktree(rcPath) {
			return Result{}, core.UsageErr(fmt.Errorf("prepare: %s exists and is not a worktree of %s on %s; move or remove that folder, then run again", rcPath, main, res.Branch))
		}
		rc := repo.At(rcPath)
		if rc.MergeInProgress() {
			return Result{}, core.UsageErr(fmt.Errorf("prepare: a merge is in progress in the run checkout %s; finish or abort it, then run again", rcPath))
		}
		tracked, untracked, err := rc.Dirty("")
		if err != nil {
			return Result{}, err
		}
		if outside := outsidePlan(append(tracked, untracked...), dir, inRepo); len(outside) > 0 {
			return Result{}, core.UsageErr(fmt.Errorf("prepare: the run checkout %s has %d uncommitted or untracked paths: %s; commit or remove them there, then run again",
				rcPath, len(outside), strings.Join(outside, ", ")))
		}
	}

	// What the plan commit holds: the plan files of the main checkout that differ from the branch.
	var files, changed []string
	if inRepo {
		ref := res.Branch
		if res.Created {
			ref = p.Base
		}
		if files, err = planFiles(g, dir); err != nil {
			return res, err
		}
		if changed, err = planDiff(g, ref, dir, files); err != nil {
			return res, err
		}
	}
	if dryRun {
		res.Plan = changed
		return res, nil
	}

	if !res.Shared {
		from := ""
		if res.Created {
			from = p.Base
		}
		path, created, err := repo.EnsureRunCheckout(p.Prefix, res.Branch, from)
		if err != nil {
			return res, core.UsageErr(fmt.Errorf("prepare: %w", err))
		}
		res.Checkout, res.CheckoutCreated = path, created
	}
	if !inRepo || len(changed) == 0 {
		return res, nil
	}

	// Copy the plan folder into the run checkout and commit it alone.
	if !res.Shared {
		if err := copyPlan(main, res.Checkout, dir, files); err != nil {
			return res, err
		}
	}
	rg := gitIn{r: r, dir: res.Checkout}
	if _, err := rg.out("add", "--all", "--", dir); err != nil {
		return res, err
	}
	names, err := rg.out("diff", "--cached", "--name-only", "--no-renames", "--", dir)
	if err != nil {
		return res, err
	}
	for _, l := range strings.Split(names, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			res.Plan = append(res.Plan, l)
		}
	}
	sort.Strings(res.Plan)
	if len(res.Plan) == 0 {
		return res, nil
	}
	title := p.Title
	if title == "" {
		title = dir
	}
	if _, err := rg.out("commit", "--quiet", "--no-verify", "-m", p.Prefix+"(plan): "+title, "--", dir); err != nil {
		return res, err
	}
	c, err := rg.out("rev-parse", "--short", "HEAD")
	if err != nil {
		return res, err
	}
	res.Commit = c
	return res, nil
}

// outsidePlan returns the sorted paths that are not in the plan folder dir (every path when inRepo is false).
func outsidePlan(paths []string, dir string, inRepo bool) []string {
	var out []string
	for _, path := range paths {
		path = strings.TrimSuffix(path, "/")
		if inRepo && (path == dir || strings.HasPrefix(path, dir+"/")) {
			continue
		}
		out = append(out, path)
	}
	sort.Strings(out)
	return out
}

// planFiles lists the regular files of the plan folder dir in the main checkout's working tree, tracked or
// untracked, ignored ones left out.
func planFiles(g gitIn, dir string) ([]string, error) {
	out, err := g.raw("ls-files", "-z", "--cached", "--others", "--exclude-standard", "--", dir)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var files []string
	for _, f := range strings.Split(out, "\x00") {
		if f == "" || seen[f] {
			continue
		}
		seen[f] = true
		if st, err := os.Lstat(filepath.Join(g.dir, filepath.FromSlash(f))); err == nil && st.Mode().IsRegular() {
			files = append(files, f)
		}
	}
	sort.Strings(files)
	return files, nil
}

// planDiff returns the sorted paths of the plan folder dir whose content or mode in files (of the main
// checkout's working tree) differs from ref, and the paths of ref that files no longer has.
func planDiff(g gitIn, ref, dir string, files []string) ([]string, error) {
	type entry struct{ mode, hash string }
	inRef := map[string]entry{}
	out, err := g.raw("ls-tree", "-r", "-z", ref, "--", dir)
	if err != nil {
		return nil, err
	}
	for _, l := range strings.Split(out, "\x00") {
		meta, path, ok := strings.Cut(l, "\t")
		if !ok {
			continue
		}
		if f := strings.Fields(meta); len(f) == 3 {
			inRef[path] = entry{mode: f[0], hash: f[2]}
		}
	}
	var hashes []string
	if len(files) > 0 {
		out, err := g.out(append([]string{"hash-object", "--"}, files...)...)
		if err != nil {
			return nil, err
		}
		hashes = strings.Split(out, "\n")
		if len(hashes) != len(files) {
			return nil, fmt.Errorf("prepare: git hash-object gave %d hashes for %d plan files in %s; check that git works in that folder", len(hashes), len(files), g.dir)
		}
	}
	var changed []string
	have := map[string]bool{}
	for i, f := range files {
		have[f] = true
		mode := "100644"
		if st, err := os.Stat(filepath.Join(g.dir, filepath.FromSlash(f))); err == nil && st.Mode()&0o111 != 0 {
			mode = "100755"
		}
		if e, ok := inRef[f]; !ok || e.hash != strings.TrimSpace(hashes[i]) || e.mode != mode {
			changed = append(changed, f)
		}
	}
	for path := range inRef {
		if !have[path] {
			changed = append(changed, path)
		}
	}
	sort.Strings(changed)
	return changed, nil
}

// copyPlan makes the plan folder dir of the checkout to hold exactly files, copied from the main checkout.
func copyPlan(main, checkout, dir string, files []string) error {
	dst := filepath.Join(checkout, filepath.FromSlash(dir))
	if err := os.RemoveAll(dst); err != nil {
		return fmt.Errorf("prepare: clear the plan folder %s: %w; check its permissions, then run again", dst, err)
	}
	for _, f := range files {
		if err := copyFile(filepath.Join(main, filepath.FromSlash(f)), filepath.Join(checkout, filepath.FromSlash(f))); err != nil {
			return fmt.Errorf("prepare: copy the plan file %s into %s: %w; check the permissions of both folders, then run again", f, checkout, err)
		}
	}
	return nil
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, st.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// relPlan returns planDir relative to the main checkout, refusing a folder outside it.
func relPlan(main, planDir string) (string, error) {
	if planDir == "" {
		return "", fmt.Errorf("prepare: no plan folder given")
	}
	if !filepath.IsAbs(planDir) {
		return filepath.ToSlash(filepath.Clean(planDir)), nil
	}
	rel, err := filepath.Rel(resolve(main), resolve(planDir))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("prepare: the plan folder %s is not inside the checkout %s", planDir, main)
	}
	return filepath.ToSlash(rel), nil
}

func same(a, b string) bool { return resolve(a) == resolve(b) }

func resolve(p string) string {
	p = filepath.Clean(p)
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

// gitIn runs git in one folder.
type gitIn struct {
	r   core.Runner
	dir string
}

// out runs git and returns its trimmed stdout; a non-zero exit is an error naming the command and stderr.
func (g gitIn) out(args ...string) (string, error) {
	s, err := g.raw(args...)
	return strings.TrimSpace(s), err
}

// raw is out without the trimming.
func (g gitIn) raw(args ...string) (string, error) {
	stdout, stderr, code, err := g.r.Run(context.Background(), g.dir, "git", args...)
	if err != nil {
		return "", fmt.Errorf("prepare: run git %s: %w; check that git is installed and on PATH", strings.Join(args, " "), err)
	}
	if code != 0 {
		return stdout, fmt.Errorf("prepare: git %s in %s exited %d: %s", strings.Join(args, " "), g.dir, code, strings.TrimSpace(stderr))
	}
	return stdout, nil
}
