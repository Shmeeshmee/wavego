package forge

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// WorkflowRun is one GitHub Actions run of a workflow file, as a deploy follows it (v2.18 D2).
type WorkflowRun struct {
	ID                               int64
	HeadSHA, Status, Conclusion, URL string // status: queued|in_progress|completed; conclusion: success|failure|cancelled|skipped|...
	Blocked                          bool   // never started for an account reason
	BlockedReason                    string
}

// runsPerPage is how many runs of a workflow file for one commit WorkflowRuns reads; the newest come first.
const runsPerPage = "20"

type ghWorkflowRun struct {
	ID         int64  `json:"id"`
	HeadSHA    string `json:"head_sha"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	URL        string `json:"html_url"`
}

type ghRunJob struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	Steps      []struct {
		Status     string `json:"status"`
		Conclusion string `json:"conclusion"`
	} `json:"steps"`
}

// workflowPath is the API path of a workflow file: .github/workflows/<file>, given by its base name.
func workflowPath(file string) (string, error) {
	f := strings.TrimPrefix(strings.TrimSpace(file), ".github/workflows/")
	if f == "" || strings.Contains(f, "/") {
		return "", fmt.Errorf("forge: %q is not a workflow file name; give the file's name under .github/workflows", file)
	}
	return url.PathEscape(f), nil
}

// WorkflowRuns lists the runs of the workflow file for commit sha on branch, the newest first, with
// `gh api repos/{owner}/{repo}/actions/workflows/<file>/runs?branch=<branch>&head_sha=<sha>`. A completed run
// that failed without starting any job's step for an account reason is marked Blocked.
func (g *gh) WorkflowRuns(file, branch, sha string) ([]WorkflowRun, error) {
	f, err := workflowPath(file)
	if err != nil {
		return nil, err
	}
	q := url.Values{}
	if branch != "" {
		q.Set("branch", branch)
	}
	if sha != "" {
		q.Set("head_sha", sha)
	}
	q.Set("per_page", runsPerPage)
	out, err := g.run("api", "repos/{owner}/{repo}/actions/workflows/"+f+"/runs?"+q.Encode())
	if err != nil {
		return nil, err
	}
	var v struct {
		Runs []ghWorkflowRun `json:"workflow_runs"`
	}
	if err := decode(out, &v, "api workflow runs"); err != nil {
		return nil, err
	}
	res := []WorkflowRun{}
	for _, r := range v.Runs {
		if sha != "" && r.HeadSHA != "" && !strings.HasPrefix(r.HeadSHA, sha) && !strings.HasPrefix(sha, r.HeadSHA) {
			continue
		}
		w := WorkflowRun{ID: r.ID, HeadSHA: r.HeadSHA, Status: r.Status, Conclusion: r.Conclusion, URL: r.URL}
		g.markRunBlocked(&w)
		res = append(res, w)
	}
	return res, nil
}

// runJobs lists the jobs of a workflow run.
func (g *gh) runJobs(runID int64) ([]ghRunJob, error) {
	out, err := g.run("api", "repos/{owner}/{repo}/actions/runs/"+strconv.FormatInt(runID, 10)+"/jobs?per_page=100")
	if err != nil {
		return nil, err
	}
	var v struct {
		Jobs []ghRunJob `json:"jobs"`
	}
	if err := decode(out, &v, "api run jobs"); err != nil {
		return nil, err
	}
	return v.Jobs, nil
}

// failed tells whether a job's conclusion is a failure.
func failed(conclusion string) bool {
	switch conclusion {
	case "failure", "timed_out", "startup_failure":
		return true
	}
	return false
}

// markRunBlocked sets Blocked and BlockedReason on a completed run that did not succeed when none of its jobs
// ran a step and the annotation of a failed job gives a recognised account reason (BlockedPhrases). Jobs or
// annotations that cannot be read leave the run a plain failure: a run is never called blocked on a guess.
func (g *gh) markRunBlocked(w *WorkflowRun) {
	if w.Status != "completed" || w.Conclusion == "success" || w.Conclusion == "skipped" || w.Conclusion == "cancelled" {
		return
	}
	jobs, err := g.runJobs(w.ID)
	if err != nil {
		return
	}
	reason := ""
	for _, j := range jobs {
		for _, s := range j.Steps {
			if s.Status != "queued" && s.Status != "pending" && s.Status != "waiting" && s.Conclusion != "skipped" {
				return // a step ran: this is a failure, whatever an annotation says
			}
		}
		if reason != "" || !failed(j.Conclusion) {
			continue
		}
		// For GitHub Actions the job id is also its check run id.
		out, err := g.run("api", "repos/{owner}/{repo}/check-runs/"+strconv.FormatInt(j.ID, 10)+"/annotations")
		if err != nil || strings.TrimSpace(out) == "" {
			continue
		}
		var as []ghAnnotation
		if decode(out, &as, "api annotations") != nil {
			continue
		}
		for _, a := range as {
			for _, s := range []string{a.Message, a.Title} {
				if reason == "" && blockedPhrase(s) != "" {
					reason = s
				}
			}
		}
	}
	if reason != "" {
		w.Blocked, w.BlockedReason = true, cutReason(reason)
	}
}

// DispatchWorkflow starts the workflow file on ref with `gh workflow run <file> --ref <ref>`.
func (g *gh) DispatchWorkflow(file, ref string) error {
	if _, err := workflowPath(file); err != nil {
		return err
	}
	if ref == "" {
		return errors.New("forge: dispatching a workflow needs a ref")
	}
	_, err := g.run("workflow", "run", strings.TrimPrefix(file, ".github/workflows/"), "--ref", ref)
	return err
}

// WorkflowInfo reads the workflow file on ref (`gh api repos/{owner}/{repo}/contents/.github/workflows/<file>`)
// and tells whether it has a push trigger that runs on ref and a workflow_dispatch trigger.
func (g *gh) WorkflowInfo(file, ref string) (push, dispatch bool, err error) {
	f, err := workflowPath(file)
	if err != nil {
		return false, false, err
	}
	path := "repos/{owner}/{repo}/contents/.github/workflows/" + f
	if ref != "" {
		path += "?ref=" + url.QueryEscape(ref)
	}
	out, err := g.run("api", path)
	if err != nil {
		return false, false, err
	}
	var v struct {
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
	}
	if err := decode(out, &v, "api contents"); err != nil {
		return false, false, err
	}
	text := v.Content
	if v.Encoding == "base64" {
		b, err := base64.StdEncoding.DecodeString(strings.Map(func(r rune) rune {
			if r == '\n' || r == '\r' || r == ' ' {
				return -1
			}
			return r
		}, v.Content))
		if err != nil {
			return false, false, fmt.Errorf("reading the workflow file %s: %w", file, err)
		}
		text = string(b)
	}
	push, dispatch = workflowTriggers(text, ref)
	return push, dispatch, nil
}

// FailedJobLogs returns the last maxBytes (all when maxBytes <= 0) of the log of each failed job of the run,
// by job name, with `gh api repos/{owner}/{repo}/actions/jobs/<job>/logs`.
func (g *gh) FailedJobLogs(runID int64, maxBytes int) (map[string]string, error) {
	jobs, err := g.runJobs(runID)
	if err != nil {
		return nil, err
	}
	res := map[string]string{}
	for _, j := range jobs {
		if !failed(j.Conclusion) {
			continue
		}
		out, err := g.run("api", "repos/{owner}/{repo}/actions/jobs/"+strconv.FormatInt(j.ID, 10)+"/logs")
		if err != nil {
			return nil, err
		}
		name := j.Name
		if _, dup := res[name]; dup || name == "" {
			name = fmt.Sprintf("%s (%d)", j.Name, j.ID)
		}
		res[name] = tail(out, maxBytes)
	}
	return res, nil
}

// ---- workflow triggers ----

// yamlLine is one meaningful line of a workflow file: its indent and its text without the comment.
type yamlLine struct {
	indent int
	text   string
}

// yamlLines splits a workflow file into its non-empty lines, comments removed.
func yamlLines(s string) []yamlLine {
	var res []yamlLine
	for _, l := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		l = stripComment(l)
		t := strings.TrimSpace(l)
		if t == "" || t == "---" {
			continue
		}
		res = append(res, yamlLine{indent: len(l) - len(strings.TrimLeft(l, " ")), text: t})
	}
	return res
}

// stripComment removes a YAML comment: a # at the start or after a space, outside quotes.
func stripComment(l string) string {
	var quote byte
	for i := 0; i < len(l); i++ {
		c := l[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		case c == '#' && (i == 0 || l[i-1] == ' ' || l[i-1] == '\t'):
			return strings.TrimRight(l[:i], " \t")
		}
	}
	return strings.TrimRight(l, " \t")
}

// unquote removes one pair of surrounding quotes.
func unquote(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && (s[0] == '"' && s[len(s)-1] == '"' || s[0] == '\'' && s[len(s)-1] == '\'') {
		return s[1 : len(s)-1]
	}
	return s
}

// keyValue splits "key: value" (the value may be empty); ok is false when the line is not a mapping entry.
func keyValue(t string) (key, value string, ok bool) {
	i := strings.Index(t, ":")
	for i >= 0 && i+1 < len(t) && t[i+1] != ' ' && t[i+1] != '\t' {
		j := strings.Index(t[i+1:], ":")
		if j < 0 {
			return "", "", false
		}
		i += 1 + j
	}
	if i < 0 {
		return "", "", false
	}
	return unquote(t[:i]), strings.TrimSpace(t[i+1:]), true
}

// flowList reads a scalar or a flow sequence such as [main, 'release/*'].
func flowList(v string) []string {
	v = strings.TrimSpace(v)
	if strings.HasPrefix(v, "[") && strings.HasSuffix(v, "]") {
		var res []string
		for _, p := range strings.Split(v[1:len(v)-1], ",") {
			if p = unquote(p); p != "" {
				res = append(res, p)
			}
		}
		return res
	}
	if v == "" || v == "null" || v == "~" {
		return nil
	}
	return []string{unquote(v)}
}

// block returns the lines after lines[i] that are indented deeper than it.
func block(lines []yamlLine, i int) []yamlLine {
	j := i + 1
	for j < len(lines) && lines[j].indent > lines[i].indent {
		j++
	}
	return lines[i+1 : j]
}

// entries reads the direct children of a block: mapping keys with their value and sub-block, or sequence items.
type entry struct {
	key, value string
	sub        []yamlLine
}

func entries(lines []yamlLine) []entry {
	if len(lines) == 0 {
		return nil
	}
	ind := lines[0].indent
	var res []entry
	for i, l := range lines {
		if l.indent != ind {
			continue
		}
		t := l.text
		if strings.HasPrefix(t, "- ") || t == "-" {
			res = append(res, entry{key: unquote(strings.TrimSpace(strings.TrimPrefix(t, "-")))})
			continue
		}
		k, v, ok := keyValue(t)
		if !ok {
			res = append(res, entry{key: unquote(t)})
			continue
		}
		res = append(res, entry{key: k, value: v, sub: block(lines, i)})
	}
	return res
}

// patterns reads a filter's patterns, inline or as a block sequence.
func patterns(e entry) []string {
	if e.value != "" {
		return flowList(e.value)
	}
	var res []string
	for _, c := range entries(e.sub) {
		res = append(res, c.key)
	}
	return res
}

// workflowTriggers tells whether the workflow file's `on` has a push trigger that runs on branch and a
// workflow_dispatch trigger. It reads the shapes GitHub documents: a scalar, a flow list, a flow map of names,
// and a block mapping or list, with push's branches, branches-ignore and tags filters.
func workflowTriggers(yaml, branch string) (push, dispatch bool) {
	lines := yamlLines(yaml)
	for i, l := range lines {
		if l.indent != 0 {
			continue
		}
		k, v, ok := keyValue(l.text)
		if !ok || (k != "on" && k != "true") {
			continue
		}
		if v != "" {
			v = strings.TrimSpace(v)
			if strings.HasPrefix(v, "{") && strings.HasSuffix(v, "}") {
				v = "[" + v[1:len(v)-1] + "]"
			}
			for _, name := range flowList(v) {
				if n, _, ok := keyValue(name + " "); ok {
					name = n
				}
				switch strings.TrimSpace(name) {
				case "push":
					push = true
				case "workflow_dispatch":
					dispatch = true
				}
			}
			return push, dispatch
		}
		for _, e := range entries(block(lines, i)) {
			switch e.key {
			case "workflow_dispatch":
				dispatch = true
			case "push":
				push = pushRuns(entries(e.sub), branch)
			}
		}
		return push, dispatch
	}
	return false, false
}

// pushRuns tells whether a push trigger with these filters runs for a push to branch.
func pushRuns(filters []entry, branch string) bool {
	var branches, ignore []string
	hasBranches, hasIgnore, hasTags := false, false, false
	for _, f := range filters {
		switch f.key {
		case "branches":
			hasBranches, branches = true, patterns(f)
		case "branches-ignore":
			hasIgnore, ignore = true, patterns(f)
		case "tags", "tags-ignore":
			hasTags = true
		}
	}
	switch {
	case hasBranches:
		in := false
		for _, p := range branches {
			if neg := strings.HasPrefix(p, "!"); neg {
				if globMatch(p[1:], branch) {
					in = false
				}
			} else if globMatch(p, branch) {
				in = true
			}
		}
		return in
	case hasIgnore:
		for _, p := range ignore {
			if globMatch(p, branch) {
				return false
			}
		}
		return true
	case hasTags:
		return false // only tags trigger it
	}
	return true
}

// globMatch matches a branch against a GitHub filter pattern: ** matches anything, * anything but /, ? one
// character.
func globMatch(pattern, name string) bool {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(pattern); i++ {
		switch c := pattern[i]; {
		case c == '*' && i+1 < len(pattern) && pattern[i+1] == '*':
			b.WriteString(".*")
			i++
		case c == '*':
			b.WriteString("[^/]*")
		case c == '?':
			b.WriteString(".")
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	return err == nil && re.MatchString(name)
}
