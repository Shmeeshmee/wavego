package purge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

func TestProjectName(t *testing.T) {
	for in, want := range map[string]string{
		"/home/user/example-app":                   "-home-user-example-app",
		"/home/user/github.com/example-app-wt-1.4": "-home-user-github-com-example-app-wt-1-4",
		"/home/user/.config/x_y z":                 "-home-user--config-x-y-z",
		"/srv/Example/App2":                        "-srv-Example-App2",
	} {
		if got := ProjectName(in); got != want {
			t.Errorf("ProjectName(%q) = %q, want %q", in, got, want)
		}
	}
}

// seedProjects makes a projects root with folders for main and wt and returns it.
func seedProjects(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		write(t, filepath.Join(root, filepath.FromSlash(rel)), content)
	}
}

func TestClaudeTranscripts(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "projects")
	main := filepath.Join(tmp, "home", "user", "example-app")
	wt := filepath.Join(tmp, "home", "user", "example-app-wt-1.4")
	other := filepath.Join(tmp, "home", "user", "other")
	pm, pw, po := ProjectName(main), ProjectName(wt), ProjectName(other)
	seedProjects(t, root, map[string]string{
		pm + "/aaa.jsonl":     "12345",   // gone: 5
		pw + "/bbb.jsonl":     "1234567", // gone: 7
		pw + "/ccc.jsonl":     "keep",    // another session
		pw + "/aaa.json":      "keep",    // another name
		pw + "/aaa/sub.jsonl": "keep",    // a folder named after an id
		pw + "/bbb.jsonl.bak": "keep",    // another name
		po + "/aaa.jsonl":     "keep",    // a folder of another directory
		pm + "-x/bbb.jsonl":   "keep",    // a folder whose name only starts like one of the run's
	})
	missing := filepath.Join(tmp, "home", "user", "never-ran")
	files, bytes, err := ClaudeTranscripts(root, []string{main, wt, missing, ""}, []string{"aaa", "bbb", "", "../x"})
	if err != nil {
		t.Fatal(err)
	}
	if files != 2 || bytes != 12 {
		t.Fatalf("files %d bytes %d, want 2 and 12", files, bytes)
	}
	for _, p := range []string{pm + "/aaa.jsonl", pw + "/bbb.jsonl"} {
		if exists(filepath.Join(root, p)) {
			t.Errorf("%s stays", p)
		}
	}
	for _, p := range []string{pm, pw, pw + "/ccc.jsonl", pw + "/aaa.json", pw + "/aaa", pw + "/aaa/sub.jsonl",
		pw + "/bbb.jsonl.bak", po + "/aaa.jsonl", pm + "-x/bbb.jsonl"} {
		if !exists(filepath.Join(root, p)) {
			t.Errorf("%s was removed", p)
		}
	}
	// Running again finds nothing and is no error.
	if files, bytes, err := ClaudeTranscripts(root, []string{main, wt}, []string{"aaa", "bbb"}); err != nil || files != 0 || bytes != 0 {
		t.Fatalf("again: %d %d %v", files, bytes, err)
	}
}

func TestClaudeTranscriptsMissingRoot(t *testing.T) {
	tmp := t.TempDir()
	files, bytes, err := ClaudeTranscripts(filepath.Join(tmp, "none"), []string{filepath.Join(tmp, "app")}, []string{"aaa"})
	if err != nil || files != 0 || bytes != 0 {
		t.Fatalf("%d %d %v", files, bytes, err)
	}
}

func TestClaudeTranscriptsEnvRoot(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "projects")
	t.Setenv(EnvClaudeProjects, root)
	app := filepath.Join(tmp, "app")
	seedProjects(t, root, map[string]string{ProjectName(app) + "/s1.jsonl": "abc"})
	files, bytes, err := ClaudeTranscripts("", []string{app}, []string{"s1"})
	if err != nil || files != 1 || bytes != 3 {
		t.Fatalf("%d %d %v", files, bytes, err)
	}
}

func TestClaudeTranscriptsLongPath(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "projects")
	app := filepath.Join(tmp, strings.Repeat("d", 120), strings.Repeat("e", 120))
	cut := ProjectName(app)[:maxProjectName]
	seedProjects(t, root, map[string]string{
		cut + "-1a2b3c/s1.jsonl": "abcd",
		cut + "-1a2b3c/s2.jsonl": "keep",
		cut + "x/s1.jsonl":       "keep",
	})
	files, bytes, err := ClaudeTranscripts(root, []string{app}, []string{"s1"})
	if err != nil || files != 1 || bytes != 4 {
		t.Fatalf("%d %d %v", files, bytes, err)
	}
	if !exists(filepath.Join(root, cut+"x", "s1.jsonl")) || !exists(filepath.Join(root, cut+"-1a2b3c", "s2.jsonl")) {
		t.Fatal("a file that is not the run's was removed")
	}
}

// sessionRun makes a run of prefix p with one batch of 1.1 and 1.2, each with a session, an integration
// session, and batchDone deciding whether the batch finished.
func (e *env) sessionRun(batchDone bool) core.Run {
	e.t.Helper()
	pkgs := []core.PackageID{"1.1", "1.2"}
	r, err := e.st.CreateRun(core.RunMeta{Repo: e.dir, PlanDir: "docs/x", Prefix: "p", Feature: "feat/p"})
	if err != nil {
		e.t.Fatal(err)
	}
	e.emit(r, core.EvRunStarted, 0, "", core.RunStartedData{ID: r.ID(), Project: "proj", Repo: e.dir, Plan: "docs/x",
		Prefix: "p", Feature: "feat/p", Batches: [][]core.PackageID{pkgs}})
	e.emit(r, core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: pkgs, BaseHead: "0000"})
	for i, id := range pkgs {
		e.emit(r, core.EvSessionStarted, 1, id, core.SessionStartedData{Kind: "package", SessionID: "sid-" + string(rune('a'+i))})
		e.emit(r, core.EvPkgFinalized, 1, id, core.PkgFinalizedData{Verdict: core.VerdictDone})
	}
	e.emit(r, core.EvSessionStarted, 1, core.IntegrationPkg(1), core.SessionStartedData{Kind: "integration", SessionID: "sid-int"})
	if batchDone {
		e.emit(r, core.EvBatchFinished, 1, "", core.BatchFinishedData{OK: true})
	}
	return r
}

func TestAfterRunClaudeTranscripts(t *testing.T) {
	e := newEnv(t)
	root := filepath.Join(e.tmp, "projects")
	t.Setenv(EnvClaudeProjects, root)
	pm := ProjectName(e.dir)
	p1 := ProjectName(e.repo.WorktreePath("p", "1.1"))
	p2 := ProjectName(e.repo.WorktreePath("p", "1.2"))
	seed := func() {
		seedProjects(t, root, map[string]string{
			p1 + "/sid-a.jsonl":   "aa",
			p2 + "/sid-b.jsonl":   "bbb",
			pm + "/sid-int.jsonl": "iiii",
			pm + "/sid-z.jsonl":   "keep",
		})
	}
	gone := []string{p1 + "/sid-a.jsonl", p2 + "/sid-b.jsonl", pm + "/sid-int.jsonl"}

	// Not done: nothing goes.
	seed()
	r := e.sessionRun(false)
	res, err := AfterRun(e.rec, e.repo, r, e.state(r), Options{Transcripts: TranscriptsKeep, ClaudeTranscripts: true})
	if err != nil || res.Files != 0 {
		t.Fatalf("not done: %+v %v", res, err)
	}
	// Done but the option is off: nothing goes.
	r = e.sessionRun(true)
	res, err = AfterRun(e.rec, e.repo, r, e.state(r), Options{Transcripts: TranscriptsKeep})
	if err != nil || res.Files != 0 {
		t.Fatalf("option off: %+v %v", res, err)
	}
	for _, p := range gone {
		if !exists(filepath.Join(root, p)) {
			t.Fatalf("%s was removed", p)
		}
	}
	// Done with the option: the run's three transcripts go.
	res, err = AfterRun(e.rec, e.repo, r, e.state(r), Options{Transcripts: TranscriptsKeep, ClaudeTranscripts: true})
	if err != nil || res.Files != 3 || res.Bytes != 9 || len(res.Warnings) != 0 {
		t.Fatalf("option on: %+v %v", res, err)
	}
	for _, p := range gone {
		if exists(filepath.Join(root, p)) {
			t.Errorf("%s stays", p)
		}
	}
	if !exists(filepath.Join(root, pm, "sid-z.jsonl")) {
		t.Error("another session's transcript was removed")
	}
	for _, d := range []string{pm, p1, p2} {
		if fi, err := os.Stat(filepath.Join(root, d)); err != nil || !fi.IsDir() {
			t.Errorf("folder %s was removed", d)
		}
	}
}
