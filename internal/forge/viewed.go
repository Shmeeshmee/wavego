package forge

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// markChunk is the most files one markFileAsViewed request marks, each under its own alias.
const markChunk = 25

// viewedQuery reads the signed-in user's viewed state of a pull request's files, one page per call of
// gh api graphql --paginate.
const viewedQuery = `query($owner: String!, $name: String!, $number: Int!, $endCursor: String) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      files(first: 100, after: $endCursor) {
        nodes { path viewerViewedState }
        pageInfo { hasNextPage endCursor }
      }
    }
  }
}`

// PRFiles lists the files of a pull request with gh api --paginate (the REST files list), then reads which
// of them the signed-in user marked viewed and left unchanged since (GraphQL viewerViewedState VIEWED). A file
// changed since its mark reads UNVIEWED again (v2.22 SPEC V1).
func (g *gh) PRFiles(number int) ([]core.PRFile, error) {
	n := strconv.Itoa(number)
	out, err := g.run("api", "--paginate", "repos/{owner}/{repo}/pulls/"+n+"/files")
	if err != nil {
		return nil, err
	}
	var files []core.PRFile
	seen := map[string]bool{}
	err = decodePages(out, "api pulls/"+n+"/files", func(page []struct {
		Filename string `json:"filename"`
	}) {
		for _, f := range page {
			if f.Filename != "" && !seen[f.Filename] {
				seen[f.Filename] = true
				files = append(files, core.PRFile{Path: f.Filename})
			}
		}
	})
	if err != nil || len(files) == 0 {
		return files, err
	}
	out, err = g.run("api", "graphql", "--paginate", "-f", "query="+viewedQuery,
		"-f", "owner={owner}", "-f", "name={repo}", "-F", "number="+n)
	if err != nil {
		return nil, err
	}
	viewed := map[string]bool{}
	err = decodePages(out, "api graphql", func(page struct {
		Data struct {
			Repository struct {
				PullRequest struct {
					Files struct {
						Nodes []struct {
							Path  string `json:"path"`
							State string `json:"viewerViewedState"`
						} `json:"nodes"`
					} `json:"files"`
				} `json:"pullRequest"`
			} `json:"repository"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}) {
		if len(page.Errors) > 0 && err == nil {
			err = fmt.Errorf("gh api graphql (viewed state of #%d): %s; check `gh auth status`", number, page.Errors[0].Message)
		}
		for _, f := range page.Data.Repository.PullRequest.Files.Nodes {
			viewed[f.Path] = f.State == "VIEWED"
		}
	})
	if err != nil {
		return nil, err
	}
	for i := range files {
		files[i].Viewed = viewed[files[i].Path]
	}
	return files, nil
}

// MarkViewed marks paths of the pull request viewed for the signed-in user with the GraphQL mutation
// markFileAsViewed, the pull request's node id read with gh pr view --json id. marked counts the paths
// GitHub accepted; err tells about the first that failed. No paths: no call.
func (g *gh) MarkViewed(number int, paths []string) (int, error) {
	if len(paths) == 0 {
		return 0, nil
	}
	n := strconv.Itoa(number)
	out, err := g.run("pr", "view", n, "--json", "id")
	if err != nil {
		return 0, err
	}
	var v struct {
		ID string `json:"id"`
	}
	if err := decode(out, &v, "pr view"); err != nil {
		return 0, err
	}
	if v.ID == "" {
		return 0, fmt.Errorf("gh pr view %d gave no node id; check that the pull request exists", number)
	}
	marked := 0
	var first error
	for start := 0; start < len(paths); start += markChunk {
		chunk := paths[start:min(start+markChunk, len(paths))]
		ok, err := g.markChunk(v.ID, chunk)
		marked += ok
		if err != nil && first == nil {
			first = err
		}
	}
	return marked, first
}

// markChunk marks the paths in one request, each under the alias m<i>, and returns how many GitHub accepted.
func (g *gh) markChunk(id string, paths []string) (int, error) {
	var q strings.Builder
	q.WriteString("mutation($id: ID!")
	for i := range paths {
		fmt.Fprintf(&q, ", $p%d: String!", i)
	}
	q.WriteString(") {")
	for i := range paths {
		fmt.Fprintf(&q, " m%d: markFileAsViewed(input: {pullRequestId: $id, path: $p%d}) { clientMutationId }", i, i)
	}
	q.WriteString(" }")
	args := []string{"api", "graphql", "-f", "query=" + q.String(), "-f", "id=" + id}
	for i, p := range paths {
		args = append(args, "-f", fmt.Sprintf("p%d=%s", i, p))
	}
	out, errOut, exit, err := g.raw(args...)
	if err != nil {
		return 0, err
	}
	var v struct {
		Errors []struct {
			Message string `json:"message"`
			Path    []any  `json:"path"`
		} `json:"errors"`
	}
	if strings.TrimSpace(out) != "" {
		if derr := decode(out, &v, "api graphql"); derr != nil {
			if exit != 0 {
				return 0, exitError(args, exit, errOut)
			}
			return 0, derr
		}
	}
	if len(v.Errors) == 0 {
		if exit != 0 {
			return 0, exitError(args, exit, errOut)
		}
		return len(paths), nil
	}
	failed := map[string]bool{}
	for _, e := range v.Errors {
		alias, _ := firstOf(e.Path).(string)
		if alias == "" {
			return 0, fmt.Errorf("gh api graphql (mark files viewed): %s; check that gh may write to the repository", e.Message)
		}
		failed[alias] = true
	}
	return len(paths) - len(failed), fmt.Errorf("gh api graphql (mark files viewed): %s; check that gh may write to the repository",
		v.Errors[0].Message)
}

func firstOf(s []any) any {
	if len(s) == 0 {
		return nil
	}
	return s[0]
}
