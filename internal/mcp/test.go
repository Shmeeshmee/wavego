package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// ToolTest starts a test run of a repository's .wavego/TESTS.md (v2.23 T2).
const ToolTest = "wave_test"

// TestIn is the input of wave_test.
type TestIn struct {
	Repo  string   `json:"repo" jsonschema:"the repository, an absolute path listed in mcp.allow_repos"`
	Where string   `json:"where,omitempty" jsonschema:"local or staging; default staging when TESTS.md names a staging URL"`
	Areas []string `json:"areas,omitempty" jsonschema:"the areas of TESTS.md to test; default every area"`
}

var testDef = toolDef{ToolTest, "Test the app of a repository by the areas of its .wavego/TESTS.md: one headless " +
	"session per area, all at once through the machine's queue, against the app on staging or running locally. " +
	"Each session writes its findings, which become issues (or Jira tickets). It starts a detached test run and " +
	"returns its run id at once; follow it with wave_status and wave_report. One test run per repository and place " +
	"at a time: a request while one runs waits, and a newer one replaces it.",
	json.RawMessage(`{"type":"object","properties":{` +
		`"repo":{"type":"string","description":"the repository, an absolute path listed in mcp.allow_repos"},` +
		`"where":{"type":"string","enum":["local","staging"],"description":"local or staging; default staging when TESTS.md names a staging URL, else local"},` +
		`"areas":{"type":"array","items":{"type":"string"},"description":"the names of the areas to test; default every area"}` +
		`},"required":["repo"],"additionalProperties":false}`)}

// testRunRe finds a test run's id in what `wavego test --detach` printed.
var testRunRe = regexp.MustCompile(`test-\d{8}-\d{6}(-[0-9A-Za-z]+)?`)

func (s *server) test(ctx context.Context, in TestIn) (string, error) {
	repo, err := s.allowed(in.Repo)
	if err != nil {
		return "", err
	}
	args := []string{"test"}
	switch in.Where {
	case "":
	case "local", "staging":
		args = append(args, "--"+in.Where)
	default:
		return "", fmt.Errorf("where %q: give local or staging", in.Where)
	}
	seen := map[string]bool{}
	for _, a := range in.Areas {
		a = strings.TrimSpace(a)
		if a == "" || seen[strings.ToLower(a)] {
			continue
		}
		if strings.HasPrefix(a, "-") {
			return "", fmt.Errorf("area %q is not an area name", a)
		}
		seen[strings.ToLower(a)] = true
		args = append(args, "--area", a)
	}
	args = append(args, "--detach")
	res := s.exec(ctx, repo, args)
	if res.done && (res.err != nil || res.exit != 0) {
		return "", fmt.Errorf("wavego test failed (exit %d): %s", res.exit, res.message())
	}
	id := testRunRe.FindString(res.stdout)
	if id == "" {
		if !res.done {
			return fmt.Sprintf("starting a test run in %s; the run id is not known yet: call wave_status in a few seconds", repo), nil
		}
		text := strings.TrimSpace(res.stdout)
		if text == "" {
			return "", errors.New("wavego test printed nothing; call wave_status")
		}
		// No run of its own: left to the test run of this repository and place that runs now, or nothing to test.
		return cut(text, StatusLimit), nil
	}
	return jsonResult(map[string]string{"run": id, "repo": repo, "kind": core.RunKindTest,
		"next": "wave_status with this run id; wave_report when it ends"})
}
