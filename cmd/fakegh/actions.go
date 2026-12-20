package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// GitHub Actions for the deploy of v2.18: workflow runs, their jobs and job logs, workflow files and dispatch.
//
//	runs.json  [WorkflowRun, ...]: the runs of the repository's workflow files
//
// `gh api repos/{owner}/{repo}/actions/workflows/<file>/runs?branch=&head_sha=` lists the runs of a file, the
// newest (highest id) first; `.../actions/runs/<id>/jobs` their jobs; `.../actions/jobs/<id>/logs` a job's log;
// `.../check-runs/<job id>/annotations` a job's annotations (a blocked job's words); and
// `.../contents/.github/workflows/<file>?ref=<ref>` the workflow file, read from $FAKEGH_REMOTE at ref.
// `gh workflow run <file> --ref <ref>` records a change "dispatch" and starts the runs of that file marked
// Dispatch, for the head of ref.

// WorkflowRun is one run in runs.json.
type WorkflowRun struct {
	ID       int64  `json:"id"`
	Workflow string `json:"workflow"`         // the workflow file's name, such as deploy-staging.yml
	HeadSHA  string `json:"head_sha"`         // "": a run of whatever commit is asked for
	Branch   string `json:"branch,omitempty"` // "": a run on whatever branch is asked for
	Status   string `json:"status,omitempty"` // queued, in_progress, completed (the default)
	// Conclusion is success, failure, cancelled, skipped...; "" for a completed run is success.
	Conclusion string `json:"conclusion,omitempty"`
	Jobs       []Job  `json:"jobs,omitempty"`
	// Dispatch makes the run one that a `gh workflow run` of its file starts: it is not listed until then.
	Dispatch   bool `json:"dispatch,omitempty"`
	Dispatched bool `json:"dispatched,omitempty"` // set by the dispatch
	// Reads counts the reads of the run's file that listed it; After makes the run completed only from read
	// After on (in_progress before).
	Reads int `json:"reads,omitempty"`
	After int `json:"after,omitempty"`
}

// Job is one job of a workflow run.
type Job struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Conclusion string `json:"conclusion,omitempty"` // success (the default), failure, skipped...
	Log        string `json:"log,omitempty"`
	// Blocked makes the job one that never started: it fails with no step, and this is its annotation.
	Blocked string `json:"blocked,omitempty"`
}

var (
	workflowRunsPath = regexp.MustCompile(`^repos/[^/]+/[^/]+/actions/workflows/([^/?]+)/runs(\?.*)?$`)
	runJobsPath      = regexp.MustCompile(`^repos/[^/]+/[^/]+/actions/runs/(\d+)/jobs(\?.*)?$`)
	jobLogsPath      = regexp.MustCompile(`^repos/[^/]+/[^/]+/actions/jobs/(\d+)/logs$`)
	contentsPath     = regexp.MustCompile(`^repos/[^/]+/[^/]+/contents/\.github/workflows/([^/?]+)(\?.*)?$`)
)

func (f *fake) runs() ([]WorkflowRun, error) {
	var rs []WorkflowRun
	if err := f.readJSON("runs.json", &rs); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return rs, nil
}

func (f *fake) saveRuns(rs []WorkflowRun) error {
	b, err := json.MarshalIndent(rs, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(f.dir, "runs.json"), b, 0o644)
}

// actions answers the GitHub Actions calls of `gh api`; ok is false for a call that is not one.
func (f *fake) actions(c apiCall) (code int, ok bool, err error) {
	if c.method != "GET" {
		return 0, false, nil
	}
	if m := workflowRunsPath.FindStringSubmatch(c.endpoint); m != nil {
		code, err := f.workflowRuns(m[1], m[2])
		return code, true, err
	}
	if m := runJobsPath.FindStringSubmatch(c.endpoint); m != nil {
		code, err := f.runJobs(m[1])
		return code, true, err
	}
	if m := jobLogsPath.FindStringSubmatch(c.endpoint); m != nil {
		code, err := f.jobLog(m[1])
		return code, true, err
	}
	if m := contentsPath.FindStringSubmatch(c.endpoint); m != nil {
		code, err := f.contents(m[1], m[2])
		return code, true, err
	}
	return 0, false, nil
}

func (f *fake) runURL(id int64) string {
	r, _ := f.repo()
	return fmt.Sprintf("https://github.com/%s/actions/runs/%d", r.NameWithOwner, id)
}

// status is the run's status and conclusion at this read.
func (r WorkflowRun) status() (string, string) {
	s := r.Status
	if s == "" {
		s = "completed"
	}
	if s == "completed" && r.After > 0 && r.Reads < r.After {
		return "in_progress", ""
	}
	if s != "completed" {
		return s, ""
	}
	c := r.Conclusion
	if c == "" {
		c = "success"
	}
	return s, c
}

func (f *fake) workflowRuns(file, query string) (int, error) {
	q, _ := url.ParseQuery(strings.TrimPrefix(query, "?"))
	sha, branch := q.Get("head_sha"), q.Get("branch")
	rs, err := f.runs()
	if err != nil {
		return 1, err
	}
	type ghRun struct {
		ID         int64  `json:"id"`
		HeadSHA    string `json:"head_sha"`
		HeadBranch string `json:"head_branch"`
		Status     string `json:"status"`
		Conclusion string `json:"conclusion"`
		URL        string `json:"html_url"`
		Event      string `json:"event"`
	}
	out := []ghRun{}
	listed := false
	for i := range rs {
		r := &rs[i]
		if r.Workflow != file || (r.Dispatch && !r.Dispatched) {
			continue
		}
		if sha != "" && r.HeadSHA != "" && !strings.HasPrefix(r.HeadSHA, sha) && !strings.HasPrefix(sha, r.HeadSHA) {
			continue
		}
		if branch != "" && r.Branch != "" && r.Branch != branch {
			continue
		}
		r.Reads++
		listed = true
		head, on := r.HeadSHA, r.Branch
		if head == "" {
			head = sha
		}
		if on == "" {
			on = branch
		}
		event := "push"
		if r.Dispatch {
			event = "workflow_dispatch"
		}
		st, concl := r.status()
		out = append(out, ghRun{r.ID, head, on, st, concl, f.runURL(r.ID), event})
	}
	if listed {
		if err := f.saveRuns(rs); err != nil {
			return 1, err
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return 0, f.print(map[string]any{"total_count": len(out), "workflow_runs": out})
}

// findRun returns the run of id.
func (f *fake) findRun(id string) (WorkflowRun, bool, error) {
	rs, err := f.runs()
	if err != nil {
		return WorkflowRun{}, false, err
	}
	for _, r := range rs {
		if strconv.FormatInt(r.ID, 10) == id {
			return r, true, nil
		}
	}
	return WorkflowRun{}, false, nil
}

// findJob returns the job of id in any run.
func (f *fake) findJob(id string) (Job, bool, error) {
	rs, err := f.runs()
	if err != nil {
		return Job{}, false, err
	}
	for _, r := range rs {
		for _, j := range r.Jobs {
			if strconv.FormatInt(j.ID, 10) == id {
				return j, true, nil
			}
		}
	}
	return Job{}, false, nil
}

func (f *fake) runJobs(id string) (int, error) {
	r, ok, err := f.findRun(id)
	if err != nil {
		return 1, err
	}
	if !ok {
		return 1, errors.New("Not Found (HTTP 404)")
	}
	type step struct {
		Name       string `json:"name"`
		Status     string `json:"status"`
		Conclusion string `json:"conclusion"`
		Number     int    `json:"number"`
	}
	type ghJob struct {
		ID         int64  `json:"id"`
		RunID      int64  `json:"run_id"`
		Name       string `json:"name"`
		Status     string `json:"status"`
		Conclusion string `json:"conclusion"`
		Steps      []step `json:"steps"`
	}
	st, _ := r.status()
	out := []ghJob{}
	for _, j := range r.Jobs {
		g := ghJob{ID: j.ID, RunID: r.ID, Name: j.Name, Status: st, Steps: []step{}}
		switch {
		case st != "completed":
			g.Steps = append(g.Steps, step{"Run " + j.Name, "in_progress", "", 1})
		case j.Blocked != "":
			g.Conclusion = "failure"
		default:
			g.Conclusion = j.Conclusion
			if g.Conclusion == "" {
				g.Conclusion = "success"
			}
			g.Steps = append(g.Steps, step{"Run " + j.Name, "completed", g.Conclusion, 1})
		}
		out = append(out, g)
	}
	return 0, f.print(map[string]any{"total_count": len(out), "jobs": out})
}

func (f *fake) jobLog(id string) (int, error) {
	j, ok, err := f.findJob(id)
	if err != nil {
		return 1, err
	}
	if !ok || j.Blocked != "" {
		return 1, errors.New("Not Found (HTTP 404)")
	}
	_, err = fmt.Fprint(f.stdout, j.Log)
	return 0, err
}

// jobAnnotations answers the annotations of a job of runs.json; ok is false when no run has it.
func (f *fake) jobAnnotations(id string) (code int, ok bool, err error) {
	j, ok, err := f.findJob(id)
	if err != nil || !ok {
		return 1, ok, err
	}
	type annotation struct {
		Path    string `json:"path"`
		Level   string `json:"annotation_level"`
		Title   string `json:"title"`
		Message string `json:"message"`
	}
	out := []annotation{}
	if j.Blocked != "" {
		out = append(out, annotation{".github", "failure", "", j.Blocked})
	}
	return 0, true, f.print(out)
}

// contents answers the workflow file at ref, read from the remote's ref.
func (f *fake) contents(file, query string) (int, error) {
	q, _ := url.ParseQuery(strings.TrimPrefix(query, "?"))
	ref := q.Get("ref")
	if ref == "" {
		r, err := f.repo()
		if err != nil {
			return 1, err
		}
		if ref = r.DefaultBranch; ref == "" {
			ref = "main"
		}
	}
	remote := os.Getenv(RemoteEnv)
	if remote == "" {
		return 1, fmt.Errorf("fakegh: reading a workflow file needs %s", RemoteEnv)
	}
	text, err := remoteGit(remote, "show", ref+":.github/workflows/"+file)
	if err != nil {
		return 1, errors.New("Not Found (HTTP 404)")
	}
	return 0, f.print(map[string]any{"name": file, "path": ".github/workflows/" + file, "encoding": "base64",
		"content": base64.StdEncoding.EncodeToString([]byte(text + "\n"))})
}

// workflowRun answers `gh workflow run <file> --ref <ref>`: it records a change "dispatch" and starts the
// runs of file marked Dispatch, for the head of ref on the remote when there is one.
func (f *fake) workflowRun(args []string) (int, error) {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return 1, errors.New("fakegh: workflow run needs a workflow file")
	}
	file := args[0]
	ref, _ := flagValue(args[1:], "--ref")
	if ref == "" {
		return 1, errors.New("fakegh: workflow run needs --ref")
	}
	rs, err := f.runs()
	if err != nil {
		return 1, err
	}
	known := false
	head := ""
	if remote := os.Getenv(RemoteEnv); remote != "" {
		head, _ = remoteGit(remote, "rev-parse", "--verify", "--quiet", "refs/heads/"+ref)
	}
	for i := range rs {
		if rs[i].Workflow != file {
			continue
		}
		known = true
		if rs[i].Dispatch && !rs[i].Dispatched {
			rs[i].Dispatched = true
			if rs[i].HeadSHA == "" {
				rs[i].HeadSHA = head
			}
			if rs[i].Branch == "" {
				rs[i].Branch = ref
			}
		}
	}
	if !known {
		return 1, fmt.Errorf("could not find any workflows named %s", file)
	}
	if err := f.saveRuns(rs); err != nil {
		return 1, err
	}
	f.change(Change{Op: "dispatch", Title: file, Base: ref})
	_, err = fmt.Fprintf(f.stdout, "✓ Created workflow_dispatch event for %s at %s\n", file, ref)
	return 0, err
}
