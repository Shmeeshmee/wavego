package mcp

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// TestFindRunOnlyInAllowedRepositories: an id alone finds a run of an allowed repository, a waiting run
// included; a run of a repository not allowed (alpha) is refused as an unknown id is.
func TestFindRunOnlyInAllowedRepositories(t *testing.T) {
	e := setup(t, 0)
	waiting := storetest.SeedWaiting(t, os.Getenv("WAVEGO_HOME"), storetest.Start.Add(10*24*time.Hour), e.ids[3])
	s := newServer(Deps{AllowRepos: []string{storetest.RepoB}, Store: e.st})
	for _, id := range []string{e.ids[2], e.ids[3], waiting} {
		if repo, err := s.findRun(id); err != nil || repo != normRepo(storetest.RepoB) {
			t.Errorf("%s: %q %v", id, repo, err)
		}
	}
	for _, id := range []string{e.ids[0], e.ids[1], "zz-20990101-000000"} {
		repo, err := s.findRun(id)
		if err == nil || repo != "" || !strings.Contains(err.Error(), "run "+id+" is in no allowed repository") {
			t.Errorf("%s: %q %v", id, repo, err)
		}
	}
	if _, err := s.findRun(" "); err == nil || !strings.Contains(err.Error(), "give run") {
		t.Errorf("empty id: %v", err)
	}
}

// TestResumeTakesUnhold: wave_resume accepts unhold; until the release is built it changes nothing.
func TestResumeTakesUnhold(t *testing.T) {
	e := setup(t, 0)
	if out, isErr := e.call(ToolResume, map[string]any{"run": e.ids[2], "unhold": []string{"1.1"}}); isErr {
		t.Fatalf("resume: %s", out)
	}
	lines := strings.Join(e.runner.Lines(), "\n")
	if !strings.Contains(lines, "/bin/wavego resume "+e.ids[2]+" --detach") {
		t.Fatalf("ran:\n%s", lines)
	}
}
