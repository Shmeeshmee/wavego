package flow

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

func TestCreateRefusals(t *testing.T) {
	h := newHarness(t)
	h.plan("one", "p1", "x/")
	h.plan("two", "p1", "y/") // the same prefix as one
	h.plan("busy", "pb", "z/")
	h.runs.add("pb-20261220-110000", "pb", core.RunRunning)
	// a plan that does not load: no rows
	bad := filepath.Join(h.home, "plans", "bad")
	_ = os.MkdirAll(bad, 0o755)
	_ = os.WriteFile(filepath.Join(bad, "RUN.tsv"), []byte("no header\n"), 0o644)
	// a plan folder in the repository
	_ = os.MkdirAll(filepath.Join(h.root, "localplan"), 0o755)
	_ = os.WriteFile(filepath.Join(h.root, "localplan", "RUN.tsv"), []byte("# prefix: lp\n"), 0o644)
	// another flow of the repository not ended
	other := Meta{ID: "flow-20261219-100000", Name: "old", Project: h.project(), Repo: h.root, Plans: []string{"one"}}
	if err := h.fs.Create(other); err != nil {
		t.Fatal(err)
	}
	// gh not signed in
	h.forge.Errs["Me"] = errors.New("gh auth: not logged in")
	// the flow branch exists
	h.runner.On("git rev-parse --verify --quiet refs/heads/flow/night", core.Response{Exit: 0})

	d := h.deps()
	out, err := Create(context.Background(), d, CreateIn{Repo: h.root, Name: "night", Branch: true,
		Plans: []string{"one", "two", "busy", "bad", "missing", "localplan", "docs/p"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"plans one and two have the same prefix p1",
		"plan busy has an unfinished run pb-20261220-110000 (running)",
		"plan bad does not load",
		"plan missing is not a stored plan",
		"plan localplan is a plan folder in the repository, not a stored plan: store it with wave_plan put",
		"plan docs/p is a plan folder in the repository",
		"gh is not signed in (gh auth: not logged in)",
		"flow flow-20261219-100000 of this repository has not ended",
		"the branch flow/night exists already",
	}
	all := strings.Join(out.Problems, "\n")
	for _, w := range want {
		if !strings.Contains(all, w) {
			t.Errorf("no refusal %q in:\n%s", w, all)
		}
	}
	assertNothingWritten(t, h, other.ID)

	// No remote.
	d.Repo = fakeRepo{root: h.root, remote: false}
	h.forge.Errs = map[string]error{}
	out, err = Create(context.Background(), d, CreateIn{Repo: h.root, Plans: []string{"one"}})
	if err != nil {
		t.Fatal(err)
	}
	if all := strings.Join(out.Problems, "\n"); !strings.Contains(all, "has no remote") {
		t.Errorf("no refusal for the missing remote: %s", all)
	}
	// A plan named twice; an empty list.
	out, _ = Create(context.Background(), h.deps(), CreateIn{Repo: h.root, Plans: []string{"one", "one"}})
	if all := strings.Join(out.Problems, "\n"); !strings.Contains(all, "plan one is named twice") {
		t.Errorf("twice: %s", all)
	}
	out, _ = Create(context.Background(), h.deps(), CreateIn{Repo: h.root})
	if len(out.Problems) == 0 {
		t.Error("an empty flow was not refused")
	}
	// The branch exists on the remote only.
	h2 := newHarness(t)
	h2.plan("one", "p1", "x/")
	h2.runner.On("git ls-remote", core.Response{Stdout: "abc\trefs/heads/flow/night\n"})
	out, _ = Create(context.Background(), h2.deps(), CreateIn{Repo: h2.root, Plans: []string{"one"}, Name: "night", Branch: true})
	if all := strings.Join(out.Problems, "\n"); !strings.Contains(all, "the branch flow/night exists already") {
		t.Errorf("remote branch: %s", all)
	}
	assertNothingWritten(t, h2, "")
}

// assertNothingWritten: no flow but keep, no push, no supervisor started.
func assertNothingWritten(t *testing.T, h *harness, keep string) {
	t.Helper()
	dirs, _ := filepath.Glob(filepath.Join(h.home, "flows", "*", "*"))
	for _, d := range dirs {
		if filepath.Base(d) != keep {
			t.Errorf("a flow was written: %s", d)
		}
	}
	if len(h.detach) != 0 {
		t.Errorf("a supervisor was started: %+v", h.detach)
	}
	for _, c := range h.runner.Calls() {
		if c.Name == "git" && (c.Args[0] == "push" || c.Args[0] == "fetch") {
			t.Errorf("git %v on a refused flow", c.Args)
		}
	}
}

func TestCreateDryRunWritesNothing(t *testing.T) {
	h := newHarness(t)
	h.plan("a", "pa", "internal/a/")
	h.plan("b", "pb", "internal/b/")
	h.plan("c", "pc", "internal/a/")
	out, err := Create(context.Background(), h.deps(), CreateIn{Repo: h.root, Plans: []string{"a", "b", "store:c"}, DryRun: true, Branch: true, Name: "x"})
	if err != nil || len(out.Problems) > 0 {
		t.Fatal(err, out.Problems)
	}
	if out.ID != "flow-20261220-120000" || out.Target != "flow/x" {
		t.Errorf("id %s target %s", out.ID, out.Target)
	}
	if got := out.Lanes.Deps["c"]; len(got) != 1 || got[0] != "a" {
		t.Errorf("lanes %+v", out.Lanes)
	}
	assertNothingWritten(t, h, "")
}

func TestCreateStoresAndStartsSupervisor(t *testing.T) {
	h := newHarness(t)
	h.plan("a", "pa", "internal/a/")
	h.plan("c", "pc", "internal/a/")
	out, err := Create(context.Background(), h.deps(), CreateIn{Repo: h.root, Plans: []string{"a", "c"}})
	if err != nil || len(out.Problems) > 0 {
		t.Fatal(err, out.Problems)
	}
	st := h.state(out.ID)
	m := st.meta
	if m.Name != "20261220-120000" || m.Target != "main" || m.Default != "main" || m.Branch || m.Repo != h.root ||
		strings.Join(m.Plans, ",") != "a,c" || !m.Created.Equal(st0) {
		t.Errorf("meta %+v", m)
	}
	if !st.hasDep || len(st.deps["c"]) != 1 || len(st.deps["a"]) != 0 {
		t.Errorf("deps in flow.created: %+v", st.deps)
	}
	if len(h.detach) != 1 {
		t.Fatalf("detach calls %d", len(h.detach))
	}
	o := h.detach[0]
	dir := h.fs.Dir(h.project(), out.ID)
	if o.Unit != "wavego-flow-"+out.ID || strings.Join(o.Argv, " ") != "/bin/wavego --_flow "+out.ID ||
		o.LogPath != filepath.Join(dir, "supervisor.log") || o.Dir != h.root {
		t.Errorf("detach %+v", o)
	}
	// No flow branch: nothing pushed.
	for _, c := range h.runner.Calls() {
		if c.Name == "git" && c.Args[0] == "push" {
			t.Errorf("push without the flow branch: %v", c.Args)
		}
	}
	// A second flow of the repository is refused while this one has not ended.
	h.clock.Advance(1e9)
	out2, err := Create(context.Background(), h.deps(), CreateIn{Repo: h.root, Plans: []string{"a"}})
	if err != nil || len(out2.Problems) != 1 || !strings.Contains(out2.Problems[0], out.ID) {
		t.Errorf("second flow: %v %v", err, out2.Problems)
	}
}

func TestCreateFlowBranch(t *testing.T) {
	h := newHarness(t)
	h.runner.On("git symbolic-ref", core.Response{Stdout: "origin/trunk\n"})
	h.plan("a", "pa", "x/")
	out, err := Create(context.Background(), h.deps(), CreateIn{Repo: h.root, Plans: []string{"a"}, Name: "night", Branch: true})
	if err != nil || len(out.Problems) > 0 {
		t.Fatal(err, out.Problems)
	}
	if m := h.state(out.ID).meta; m.Target != "flow/night" || m.Default != "trunk" || !m.Branch {
		t.Errorf("meta %+v", m)
	}
	var lines []string
	for _, l := range h.runner.Lines() {
		if strings.HasPrefix(l, "git fetch") || strings.HasPrefix(l, "git push") {
			lines = append(lines, l)
		}
	}
	want := []string{
		"git fetch --quiet origin trunk",
		"git push --quiet origin refs/remotes/origin/trunk:refs/heads/flow/night",
		"git fetch --quiet origin flow/night",
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Errorf("git calls:\n%s\nwant:\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
	assertGitFetchOnly(t, h)

	// A refused push stops the flow before it is stored.
	h2 := newHarness(t)
	h2.plan("a", "pa", "x/")
	h2.runner.On("git push", core.Response{Exit: 1, Stderr: "rejected"})
	if _, err := Create(context.Background(), h2.deps(), CreateIn{Repo: h2.root, Plans: []string{"a"}, Name: "n", Branch: true}); err == nil ||
		!strings.Contains(err.Error(), "rejected") {
		t.Errorf("push refused: %v", err)
	}
	if dirs, _ := filepath.Glob(filepath.Join(h2.home, "flows", "*", "*")); len(dirs) != 0 {
		t.Errorf("stored after a refused push: %v", dirs)
	}
}
