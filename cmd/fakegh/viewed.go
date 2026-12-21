package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// PRFile is one file of a pull request: its path and its blob in the head ("" for a removed file).
type PRFile struct {
	Path string `json:"path"`
	SHA  string `json:"sha,omitempty"`
}

var filesPath = regexp.MustCompile(`^repos/[^/]+/[^/]+/pulls/(\d+)/files(\?.*)?$`)

// nodeID is the GraphQL node id of pull request n (`gh pr view --json id`).
func nodeID(n int) string { return fmt.Sprintf("PR_kwfake%d", n) }

// fromNodeID is the number of the pull request whose node id is id.
func fromNodeID(id string) (int, error) {
	n, err := strconv.Atoi(strings.TrimPrefix(id, "PR_kwfake"))
	if err != nil || !strings.HasPrefix(id, "PR_kwfake") {
		return 0, fmt.Errorf("GraphQL: Could not resolve to a node with the global id of '%s'", id)
	}
	return n, nil
}

// files returns the pull request's files: Files when set, else the files changed from the merge base of its
// base and head branches in the bare repository of $FAKEGH_REMOTE, with their blobs in the head.
func (f *fake) files(p PR) ([]PRFile, error) {
	if len(p.Files) > 0 {
		return p.Files, nil
	}
	remote := os.Getenv(RemoteEnv)
	if remote == "" {
		return nil, nil
	}
	head := "refs/heads/" + p.Head
	out, err := remoteGit(remote, "diff", "--name-only", "-z", "refs/heads/"+p.Base+"..."+head)
	if err != nil {
		return nil, fmt.Errorf("fakegh: the files of #%d: %v", p.Number, err)
	}
	blobs := map[string]string{}
	tree, err := remoteGit(remote, "ls-tree", "-r", "-z", head)
	if err != nil {
		return nil, fmt.Errorf("fakegh: the files of #%d: %v", p.Number, err)
	}
	for _, entry := range strings.Split(tree, "\x00") {
		meta, path, ok := strings.Cut(entry, "\t")
		if fields := strings.Fields(meta); ok && len(fields) == 3 {
			blobs[path] = fields[2]
		}
	}
	var files []PRFile
	for _, path := range strings.Split(out, "\x00") {
		if path != "" {
			files = append(files, PRFile{Path: path, SHA: blobs[path]})
		}
	}
	return files, nil
}

// prFiles answers `gh api --paginate repos/{owner}/{repo}/pulls/<n>/files`: every file on one page.
func (f *fake) prFiles(number string) (int, error) {
	p, err := f.pr(number)
	if err != nil {
		return 1, err
	}
	files, err := f.files(p)
	if err != nil {
		return 1, err
	}
	type file struct {
		Filename string `json:"filename"`
		SHA      string `json:"sha"`
		Status   string `json:"status"`
	}
	out := []file{}
	for _, x := range files {
		status := "modified"
		if x.SHA == "" {
			status = "removed"
		}
		out = append(out, file{x.Path, x.SHA, status})
	}
	return 0, f.print(out)
}

// viewedState answers the GraphQL query of the signed-in user's viewed state of a pull request's files: VIEWED
// when the file was marked and its blob is unchanged since, UNVIEWED otherwise (v2.22 SPEC V1).
func (f *fake) viewedState(c apiCall) (int, error) {
	p, err := f.pr(c.fields["number"])
	if err != nil {
		return 1, err
	}
	files, err := f.files(p)
	if err != nil {
		return 1, err
	}
	nodes := []map[string]string{}
	for _, x := range files {
		state := "UNVIEWED"
		if sha, ok := p.Viewed[x.Path]; ok && sha == x.SHA {
			state = "VIEWED"
		}
		nodes = append(nodes, map[string]string{"path": x.Path, "viewerViewedState": state})
	}
	return 0, f.print(map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{
		"files": map[string]any{"nodes": nodes, "pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil}}}}}})
}

// markViewed answers the markFileAsViewed mutation with the paths in the variables p0, p1, ... each under
// the alias m<i>: a path of the pull request that MarkFails does not name is marked viewed at its blob and
// recorded as a change mark_viewed; any other is an error naming its alias, and gh exits 1, as GitHub
// answers a partly failed mutation.
func (f *fake) markViewed(c apiCall) (int, error) {
	n, err := fromNodeID(c.fields["id"])
	if err != nil {
		return 1, err
	}
	p, err := f.pr(strconv.Itoa(n))
	if err != nil {
		return 1, err
	}
	files, err := f.files(p)
	if err != nil {
		return 1, err
	}
	blobs := map[string]string{}
	for _, x := range files {
		blobs[x.Path] = x.SHA
	}
	fails := map[string]bool{}
	for _, x := range p.MarkFails {
		fails[x] = true
	}
	if p.Viewed == nil {
		p.Viewed = map[string]string{}
	}
	data := map[string]any{}
	var errs []map[string]any
	for i := 0; ; i++ {
		path, ok := c.fields["p"+strconv.Itoa(i)]
		if !ok {
			break
		}
		alias := "m" + strconv.Itoa(i)
		sha, known := blobs[path]
		switch {
		case !known:
			errs = append(errs, map[string]any{"message": fmt.Sprintf("Could not resolve file %s in the pull request", path), "path": []string{alias}})
			data[alias] = nil
		case fails[path]:
			errs = append(errs, map[string]any{"message": "Resource not accessible by integration", "path": []string{alias}})
			data[alias] = nil
		default:
			p.Viewed[path] = sha
			f.change(Change{Op: "mark_viewed", Number: n, Path: path})
			data[alias] = map[string]any{"clientMutationId": nil}
		}
	}
	if err := f.savePR(p); err != nil {
		return 1, err
	}
	answer := map[string]any{"data": data}
	if len(errs) > 0 {
		answer["errors"] = errs
	}
	b, err := json.Marshal(answer)
	if err != nil {
		return 1, err
	}
	if _, err := fmt.Fprintln(f.stdout, string(b)); err != nil {
		return 1, err
	}
	if len(errs) > 0 {
		return 1, errors.New("gh: " + errs[0]["message"].(string))
	}
	return 0, nil
}
