package forge

import (
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// PRFiles lists every page of the REST files list and takes the viewed state from GraphQL: only VIEWED
// counts; a file changed since its mark (UNVIEWED) reads unviewed.
func TestPRFilesPaginatedWithViewedState(t *testing.T) {
	r, f := fake()
	r.On("gh api --paginate repos/{owner}/{repo}/pulls/7/files", ok(
		`[{"filename":"a.go"},{"filename":"a_test.go"}]`+"\n"+`[{"filename":"docs/x.md"},{"filename":"go.sum"}]`))
	r.On("gh api graphql --paginate", ok(
		`{"data":{"repository":{"pullRequest":{"files":{"nodes":[{"path":"a.go","viewerViewedState":"UNVIEWED"},{"path":"a_test.go","viewerViewedState":"VIEWED"}]}}}}}`+
			`{"data":{"repository":{"pullRequest":{"files":{"nodes":[{"path":"docs/x.md","viewerViewedState":"DISMISSED"}]}}}}}`))
	files, err := f.PRFiles(7)
	if err != nil {
		t.Fatal(err)
	}
	want := []core.PRFile{{Path: "a.go"}, {Path: "a_test.go", Viewed: true}, {Path: "docs/x.md"}, {Path: "go.sum"}}
	if len(files) != len(want) {
		t.Fatalf("files %+v", files)
	}
	for i := range want {
		if files[i] != want[i] {
			t.Fatalf("file %d: %+v, want %+v", i, files[i], want[i])
		}
	}
	args := argsOf(t, r, "gh api graphql --paginate")
	if !has(args, "number=7") || !strings.Contains(strings.Join(args, " "), "-F owner={owner} -F name={repo}") {
		t.Errorf("graphql args %q", args)
	}
	if q := args[4]; !strings.Contains(q, "viewerViewedState") || !strings.Contains(q, "$endCursor") {
		t.Errorf("query %q", q)
	}
}

// No files: no GraphQL call. A failing list is an error.
func TestPRFilesEmptyAndFailing(t *testing.T) {
	r, f := fake()
	r.On("gh api --paginate", ok("[]\n"))
	files, err := f.PRFiles(7)
	if err != nil || len(files) != 0 {
		t.Fatalf("%v %v", files, err)
	}
	for _, l := range r.Lines() {
		if strings.Contains(l, "graphql") {
			t.Errorf("graphql call for no files: %s", l)
		}
	}
	r2, f2 := fake()
	r2.On("gh api --paginate", core.Response{Exit: 1, Stderr: "HTTP 404"})
	if _, err := f2.PRFiles(7); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("err %v", err)
	}
}

// MarkViewed reads the node id and marks the paths with aliased markFileAsViewed mutations, 25 per request.
func TestMarkViewedMutations(t *testing.T) {
	r, f := fake()
	r.On("gh pr view 7 --json id", ok(`{"id":"PR_node"}`))
	r.On("gh api graphql", ok(`{"data":{}}`))
	var paths []string
	for i := 0; i < 27; i++ {
		paths = append(paths, "t/f"+string(rune('a'+i%26))+"_test.go")
	}
	n, err := f.MarkViewed(7, paths)
	if err != nil || n != 27 {
		t.Fatalf("marked %d %v", n, err)
	}
	var muts []core.Call
	for _, c := range r.Calls() {
		if strings.HasPrefix(c.Line(), "gh api graphql") {
			muts = append(muts, c)
		}
	}
	if len(muts) != 2 {
		t.Fatalf("mutations %d: %q", len(muts), r.Lines())
	}
	q := muts[0].Args[3]
	if !strings.Contains(q, "m0: markFileAsViewed(input: {pullRequestId: $id, path: $p0})") || strings.Count(q, "markFileAsViewed") != 25 {
		t.Errorf("query %q", q)
	}
	if !has(muts[0].Args, "id=PR_node") || !has(muts[0].Args, "p0="+paths[0]) || !has(muts[1].Args, "p1="+paths[26]) {
		t.Errorf("args %q / %q", muts[0].Args, muts[1].Args)
	}
	for _, l := range r.Lines() {
		if strings.Contains(l, "--force") || strings.Contains(l, "--admin") {
			t.Errorf("forbidden flag: %s", l)
		}
	}
}

// No paths: no call at all.
func TestMarkViewedNothing(t *testing.T) {
	r, f := fake()
	if n, err := f.MarkViewed(7, nil); n != 0 || err != nil {
		t.Fatalf("%d %v", n, err)
	}
	if len(r.Calls()) != 0 {
		t.Fatalf("calls %q", r.Lines())
	}
}

// A path GitHub refuses counts out of marked and gives an error; the others count.
func TestMarkViewedPartialFailure(t *testing.T) {
	r, f := fake()
	r.On("gh pr view", ok(`{"id":"PR_node"}`))
	r.On("gh api graphql", core.Response{Exit: 1, Stdout: `{"data":{"m0":{"clientMutationId":null},"m1":null},"errors":[{"message":"no such file","path":["m1"]}]}`})
	n, err := f.MarkViewed(7, []string{"a.md", "b.md", "c.md"})
	if n != 2 || err == nil || !strings.Contains(err.Error(), "no such file") {
		t.Fatalf("marked %d %v", n, err)
	}
	r2, f2 := fake()
	r2.On("gh pr view", ok(`{"id":"PR_node"}`))
	r2.On("gh api graphql", core.Response{Exit: 1, Stderr: "HTTP 403: Resource not accessible"})
	if n, err := f2.MarkViewed(7, []string{"a.md"}); n != 0 || err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("marked %d %v", n, err)
	}
}
