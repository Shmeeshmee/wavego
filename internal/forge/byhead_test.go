package forge

import (
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// stateOf returns prJSON as gh gives it for a pull request in state (OPEN, MERGED, CLOSED) on base.
func stateOf(state, base string) string {
	return strings.NewReplacer(`"state":"OPEN"`, `"state":"`+state+`"`, `"baseRefName":"main"`, `"baseRefName":"`+base+`"`).Replace(prJSON)
}

// TestGetStates: Get reads open, merged (with the base it went into) and closed, and asks gh for the state.
func TestGetStates(t *testing.T) {
	for _, c := range []struct {
		state, base, want, into string
	}{
		{"OPEN", "main", core.PRStateOpen, ""},
		{"MERGED", "release", core.PRStateMerged, "release"},
		{"CLOSED", "feat/lower", core.PRStateClosed, ""},
	} {
		r, f := fake()
		r.On("gh pr view 12", ok(stateOf(c.state, c.base)))
		p, err := f.Get(12)
		if err != nil {
			t.Fatal(err)
		}
		if p.State != c.want || p.MergedInto != c.into || p.Base != c.base {
			t.Errorf("%s: State %q MergedInto %q Base %q", c.state, p.State, p.MergedInto, p.Base)
		}
		args := argsOf(t, r, "gh pr view")
		if got := strings.Join(args[:3], " "); got != "pr view 12" {
			t.Errorf("args %q", args)
		}
		fields := args[len(args)-1]
		if args[len(args)-2] != "--json" || !strings.Contains(","+fields+",", ",state,") || !strings.Contains(fields, "baseRefName") {
			t.Errorf("fields %q", fields)
		}
		noForce(t, r)
	}
}

// TestByHead: the newest pull request of a branch in any state, with the gh command that finds it.
func TestByHead(t *testing.T) {
	for _, c := range []struct {
		state, want, into string
	}{
		{"OPEN", core.PRStateOpen, ""},
		{"MERGED", core.PRStateMerged, "main"},
		{"CLOSED", core.PRStateClosed, ""},
	} {
		r, f := fake()
		r.On("gh pr list", ok("["+stateOf(c.state, "main")+"]\n"))
		p, found, err := f.ByHead("feat/demo")
		if err != nil || !found {
			t.Fatalf("%s: found %v err %v", c.state, found, err)
		}
		if p.Number != 12 || p.Head != "feat/demo" || p.State != c.want || p.MergedInto != c.into {
			t.Errorf("%s: %+v", c.state, p)
		}
		args := argsOf(t, r, "gh pr list")
		if got := strings.Join(args[:9], " "); got != "pr list --head feat/demo --state all --limit 1 --json" {
			t.Errorf("args %q", args)
		}
		noForce(t, r)
	}
}

// TestByHeadNoneAndErrors: no pull request is not found and no error; a gh failure is an error.
func TestByHeadNoneAndErrors(t *testing.T) {
	r, f := fake()
	r.On("gh pr list", ok("[]\n"))
	if _, found, err := f.ByHead("feat/none"); found || err != nil {
		t.Fatalf("found %v err %v", found, err)
	}
	r.On("gh pr list", core.Response{Stderr: "HTTP 502\n", Exit: 1})
	if _, found, err := f.ByHead("feat/none"); found || err == nil || !strings.Contains(err.Error(), "502") {
		t.Fatalf("found %v err %v", found, err)
	}
	if _, _, err := f.ByHead(""); err == nil {
		t.Fatal("an empty branch was asked for")
	}
}

// TestDefaultBranch: read once from gh repo view.
func TestDefaultBranch(t *testing.T) {
	r, f := fake()
	r.On("gh repo view", ok(`{"defaultBranchRef":{"name":"trunk"}}`))
	d := f.(interface{ DefaultBranch() (string, error) })
	for i := 0; i < 2; i++ {
		if b, err := d.DefaultBranch(); err != nil || b != "trunk" {
			t.Fatalf("DefaultBranch = %q, %v", b, err)
		}
	}
	if got := strings.Join(argsOf(t, r, "gh repo view"), " "); got != "repo view --json defaultBranchRef" {
		t.Errorf("args %q", got)
	}
	r2, f2 := fake()
	r2.On("gh repo view", ok(`{"defaultBranchRef":{"name":""}}`))
	if _, err := f2.(interface{ DefaultBranch() (string, error) }).DefaultBranch(); err == nil {
		t.Fatal("no name gave no error")
	}
}
