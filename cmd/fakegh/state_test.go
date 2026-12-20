package main

import (
	"encoding/json"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/forge"
)

// TestForgeStatesByHeadAndDefaultBranch: through fakegh, Get and ByHead give open, merged (with its base) and
// closed pull requests, ByHead the newest of a branch, a merge turns open into merged, and the default branch
// is read from repo.json.
func TestForgeStatesByHeadAndDefaultBranch(t *testing.T) {
	dir := fixture(t)
	writeJSON(t, dir, "repo.json", Repo{NameWithOwner: "octo-user/example-app", DefaultBranch: "trunk"})
	writeJSON(t, dir, prFile(3), PR{Number: 3, Title: "Old try", Author: "octo-user", Head: "feat/demo-c", Base: "trunk", State: "closed"})
	writeJSON(t, dir, prFile(4), PR{Number: 4, Title: "Lower", Author: "octo-user", Head: "feat/demo-c", Base: "release", State: "merged"})
	writeJSON(t, dir, prFile(5), PR{Number: 5, Title: "Gone", Author: "octo-user", Head: "feat/demo-d", Base: "trunk", State: "closed"})
	f := forge.New(t.TempDir(), inProcess{dir})

	if p, err := f.Get(4); err != nil || p.State != core.PRStateMerged || p.MergedInto != "release" {
		t.Fatalf("Get(4) = %+v, %v", p, err)
	}
	if p, err := f.Get(5); err != nil || p.State != core.PRStateClosed || p.MergedInto != "" {
		t.Fatalf("Get(5) = %+v, %v", p, err)
	}
	if p, err := f.Get(1); err != nil || p.State != core.PRStateOpen {
		t.Fatalf("Get(1) = %+v, %v", p, err)
	}
	if p, found, err := f.ByHead("feat/demo-c"); err != nil || !found || p.Number != 4 || p.MergedInto != "release" {
		t.Fatalf("ByHead(feat/demo-c) = %+v, %v, %v; want the newest, #4, merged into release", p, found, err)
	}
	if p, found, err := f.ByHead("feat/demo-d"); err != nil || !found || p.State != core.PRStateClosed {
		t.Fatalf("ByHead(feat/demo-d) = %+v, %v, %v", p, found, err)
	}
	if _, found, err := f.ByHead("feat/none"); err != nil || found {
		t.Fatalf("ByHead(feat/none) found %v, %v", found, err)
	}
	if open, err := f.Open(""); err != nil || len(open) != 2 {
		t.Fatalf("Open = %+v, %v; closed and merged ones are not open", open, err)
	}
	if err := f.Merge(1, "merge", false); err != nil {
		t.Fatal(err)
	}
	if p, found, err := f.ByHead("feat/demo-a"); err != nil || !found || p.State != core.PRStateMerged || p.MergedInto != "main" {
		t.Fatalf("ByHead after the merge = %+v, %v, %v", p, found, err)
	}
	d, ok := f.(interface{ DefaultBranch() (string, error) })
	if !ok {
		t.Fatal("the forge does not say its default branch")
	}
	if b, err := d.DefaultBranch(); err != nil || b != "trunk" {
		t.Fatalf("DefaultBranch = %q, %v", b, err)
	}
	if b, err := forge.New(t.TempDir(), inProcess{fixture(t)}).(interface{ DefaultBranch() (string, error) }).DefaultBranch(); err != nil || b != "main" {
		t.Fatalf("DefaultBranch without one in repo.json = %q, %v", b, err)
	}
}

// TestRepoOwnerRoute: `gh api repos/{owner}/{repo}` gives the full name and the owner's login and type, "User"
// unless repo.json says otherwise.
func TestRepoOwnerRoute(t *testing.T) {
	for _, tc := range []struct{ typ, want string }{{"", "User"}, {"Organization", "Organization"}} {
		dir := t.TempDir()
		writeJSON(t, dir, "user.json", User{Login: "octo-user"})
		writeJSON(t, dir, "repo.json", Repo{NameWithOwner: "octo-org/example-app", OwnerType: tc.typ})
		out, errOut, code := call(t, dir, "api", "repos/{owner}/{repo}")
		if code != 0 {
			t.Fatalf("exit %d: %s", code, errOut)
		}
		var v struct {
			FullName string `json:"full_name"`
			Owner    struct{ Login, Type string }
		}
		if err := json.Unmarshal([]byte(out), &v); err != nil || v.FullName != "octo-org/example-app" ||
			v.Owner.Login != "octo-org" || v.Owner.Type != tc.want {
			t.Errorf("owner type %q: %q (%v)", tc.typ, out, err)
		}
	}
}
