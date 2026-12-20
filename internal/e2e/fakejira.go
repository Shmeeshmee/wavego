package e2e

// The fake Jira of the end-to-end tests (v2.15): an httptest server on 127.0.0.1 in the test process that
// answers the calls of internal/jira (SPEC J2) for one project and one account, keeping its issues, labels,
// comments, changelog, remote links and transitions in memory. Every call must carry the account's basic
// auth; one without it is answered 401 and counted.

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/jira"
)

// The fake Jira's account and project.
const (
	JiraEmail   = "e2e@example.com"
	JiraAccount = "acct-e2e-owner"
	JiraName    = "E2E Owner"
	JiraProject = "APP"
	// JiraFirstID is the numeric id of the project's first issue, APP-1.
	JiraFirstID = 10001
)

// JiraStatus is a workflow status and its category key: new, indeterminate or done.
type JiraStatus struct{ Name, Category string }

// The statuses of the fake's workflow.
var (
	JiraToDo       = JiraStatus{"To Do", "new"}
	JiraInProgress = JiraStatus{"In Progress", "indeterminate"}
	JiraDone       = JiraStatus{"Done", "done"}
)

// JiraTransition is a transition of the workflow, offered from every status but its target.
type JiraTransition struct {
	ID, Name string
	To       JiraStatus
}

// jiraTransitions are the fake's transitions, in the order Jira lists them.
var jiraTransitions = []JiraTransition{
	{"11", "Start progress", JiraInProgress},
	{"21", "Finish", JiraDone},
	{"31", "Reopen", JiraToDo},
}

// JiraComment is a comment as the fake keeps it; Text is its body read back as plain text.
type JiraComment struct {
	Author string
	Body   json.RawMessage
	Text   string
	At     time.Time
}

// JiraChange is one entry of an issue's changelog.
type JiraChange struct {
	Author   string
	At       time.Time
	Field    string
	From, To string
}

// JiraLink is a remote link on an issue.
type JiraLink struct{ GlobalID, URL, Title string }

// JiraIssue is an issue as the fake keeps it.
type JiraIssue struct {
	ID          int
	Key         string
	Summary     string
	Description string
	Reporter    string
	Labels      []string
	Status      JiraStatus
	Updated     time.Time
	Comments    []JiraComment
	Changelog   []JiraChange
	Links       []JiraLink
	Transitions []string // the names of the transitions done, oldest first
}

// Has reports whether the issue carries label.
func (i JiraIssue) Has(label string) bool {
	for _, l := range i.Labels {
		if l == label {
			return true
		}
	}
	return false
}

// JiraCall is one request the fake answered.
type JiraCall struct{ Method, Path, Body string }

// FakeJira is the fake Jira server.
type FakeJira struct {
	T     testing.TB
	URL   string // http://127.0.0.1:<port>, the tickets.jira_site of the test
	token string

	mu      sync.Mutex
	issues  map[int]*JiraIssue
	next    int
	clock   time.Time
	calls   []JiraCall
	badAuth int
}

// NewFakeJira starts the fake Jira for the account JiraEmail with token, closed when the test ends.
func NewFakeJira(t testing.TB, token string) *FakeJira {
	t.Helper()
	j := &FakeJira{T: t, token: token, issues: map[int]*JiraIssue{}, next: JiraFirstID,
		clock: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	srv := httptest.NewServer(http.HandlerFunc(j.serve))
	t.Cleanup(srv.Close)
	j.URL = srv.URL
	return j
}

// tick returns the fake's clock and moves it on a second, so every change has its own time, in order.
func (j *FakeJira) tick() time.Time {
	j.clock = j.clock.Add(time.Second)
	return j.clock
}

// Open creates an issue in To Do reported by the account, with labels put on by labeller (a changelog entry
// each), and returns its id.
func (j *FakeJira) Open(summary, description, labeller string, labels ...string) int {
	j.mu.Lock()
	defer j.mu.Unlock()
	iss := j.create(summary, description, JiraAccount, nil)
	for _, l := range labels {
		j.addLabel(iss, l, labeller)
	}
	return iss.ID
}

// AddLabel puts label on issue id as by, with its changelog entry.
func (j *FakeJira) AddLabel(id int, label, by string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	iss := j.issues[id]
	if iss == nil {
		j.T.Fatalf("fake jira: no issue %d", id)
	}
	j.addLabel(iss, label, by)
}

// Issue returns a copy of issue id as the fake has it now.
func (j *FakeJira) Issue(id int) JiraIssue {
	j.mu.Lock()
	defer j.mu.Unlock()
	iss := j.issues[id]
	if iss == nil {
		j.T.Fatalf("fake jira: no issue %d", id)
	}
	c := *iss
	c.Labels = append([]string{}, iss.Labels...)
	c.Comments = append([]JiraComment{}, iss.Comments...)
	c.Changelog = append([]JiraChange{}, iss.Changelog...)
	c.Links = append([]JiraLink{}, iss.Links...)
	c.Transitions = append([]string{}, iss.Transitions...)
	return c
}

// Calls returns every request the fake answered, oldest first.
func (j *FakeJira) Calls() []JiraCall {
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]JiraCall{}, j.calls...)
}

// BadAuth is the number of requests that came without the account's basic auth.
func (j *FakeJira) BadAuth() int {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.badAuth
}

func (j *FakeJira) create(summary, description, reporter string, labels []string) *JiraIssue {
	id := j.next
	j.next++
	iss := &JiraIssue{ID: id, Key: JiraProject + "-" + strconv.Itoa(id-JiraFirstID+1), Summary: summary,
		Description: description, Reporter: reporter, Labels: append([]string{}, labels...), Status: JiraToDo,
		Updated: j.tick()}
	j.issues[id] = iss
	return iss
}

func (j *FakeJira) addLabel(iss *JiraIssue, label, by string) {
	if iss.Has(label) {
		return
	}
	from := strings.Join(iss.Labels, " ")
	iss.Labels = append(iss.Labels, label)
	j.changed(iss, by, "labels", from, strings.Join(iss.Labels, " "))
}

func (j *FakeJira) removeLabel(iss *JiraIssue, label, by string) {
	if !iss.Has(label) {
		return
	}
	from := strings.Join(iss.Labels, " ")
	var keep []string
	for _, l := range iss.Labels {
		if l != label {
			keep = append(keep, l)
		}
	}
	iss.Labels = keep
	j.changed(iss, by, "labels", from, strings.Join(iss.Labels, " "))
}

func (j *FakeJira) changed(iss *JiraIssue, by, field, from, to string) {
	at := j.tick()
	iss.Changelog = append(iss.Changelog, JiraChange{Author: by, At: at, Field: field, From: from, To: to})
	iss.Updated = at
}

// The answers, in the shapes of the Jira Cloud REST API v3.

func jiraTime(t time.Time) string { return t.Format("2006-01-02T15:04:05.000-0700") }

func jiraUser(id string) map[string]any {
	u := map[string]any{"accountId": id, "accountType": "atlassian"}
	if id == JiraAccount {
		u["displayName"] = JiraName
	}
	return u
}

func jiraStatus(s JiraStatus) map[string]any {
	return map[string]any{"name": s.Name, "statusCategory": map[string]any{"key": s.Category}}
}

func (j *FakeJira) issueJSON(iss *JiraIssue) map[string]any {
	labels := append([]string{}, iss.Labels...)
	if labels == nil {
		labels = []string{}
	}
	return map[string]any{
		"id": strconv.Itoa(iss.ID), "key": iss.Key, "self": j.URL + "/rest/api/3/issue/" + strconv.Itoa(iss.ID),
		"fields": map[string]any{
			"summary": iss.Summary, "description": jira.TextADF(iss.Description), "labels": labels,
			"status": jiraStatus(iss.Status), "updated": jiraTime(iss.Updated), "reporter": jiraUser(iss.Reporter),
		},
	}
}

var (
	issuePathRe = regexp.MustCompile(`^/rest/api/3/issue/(\d+)(/[a-z]+)?$`)
	jqlLabel    = regexp.MustCompile(`labels = "((?:[^"\\]|\\.)*)"`)
	jqlProject  = regexp.MustCompile(`project = "((?:[^"\\]|\\.)*)"`)
)

func (j *FakeJira) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	j.mu.Lock()
	defer j.mu.Unlock()
	j.calls = append(j.calls, JiraCall{Method: r.Method, Path: r.URL.Path, Body: string(body)})
	if user, pass, ok := r.BasicAuth(); !ok || user != JiraEmail || pass != j.token {
		j.badAuth++
		answer(w, http.StatusUnauthorized, map[string]any{"errorMessages": []string{"Client must be authenticated to access this resource."}})
		return
	}
	path := r.URL.Path
	switch {
	case r.Method == http.MethodGet && path == "/rest/api/3/myself":
		answer(w, http.StatusOK, jiraUser(JiraAccount))
	case r.Method == http.MethodGet && path == "/rest/api/3/project/"+JiraProject:
		answer(w, http.StatusOK, map[string]any{"id": "10000", "key": JiraProject, "name": "Example app"})
	case strings.HasPrefix(path, "/rest/api/3/project/"):
		answer(w, http.StatusNotFound, map[string]any{"errorMessages": []string{"No project could be found."}})
	case r.Method == http.MethodPost && path == "/rest/api/3/search/jql":
		j.search(w, body)
	case r.Method == http.MethodPost && path == "/rest/api/3/issue":
		j.createCall(w, body)
	default:
		m := issuePathRe.FindStringSubmatch(path)
		if m == nil {
			answer(w, http.StatusNotFound, map[string]any{"errorMessages": []string{"fake jira: no such call " + r.Method + " " + path}})
			return
		}
		id, _ := strconv.Atoi(m[1])
		iss := j.issues[id]
		if iss == nil {
			answer(w, http.StatusNotFound, map[string]any{"errorMessages": []string{"Issue does not exist or you do not have permission to see it."}})
			return
		}
		j.issueCall(w, r, iss, m[2], body)
	}
}

func answer(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if v != nil {
		_ = json.NewEncoder(w).Encode(v)
	}
}

func badRequest(w http.ResponseWriter, msg string) {
	answer(w, http.StatusBadRequest, map[string]any{"errorMessages": []string{msg}})
}

// search answers POST /search/jql for the JQL internal/jira writes: project, labels and statusCategory != Done.
func (j *FakeJira) search(w http.ResponseWriter, body []byte) {
	var q struct {
		JQL string `json:"jql"`
	}
	if err := json.Unmarshal(body, &q); err != nil {
		badRequest(w, "fake jira: the search's body: "+err.Error())
		return
	}
	pm, lm := jqlProject.FindStringSubmatch(q.JQL), jqlLabel.FindStringSubmatch(q.JQL)
	if pm == nil || lm == nil || !strings.Contains(q.JQL, "statusCategory != Done") {
		badRequest(w, "fake jira: unexpected JQL "+q.JQL)
		return
	}
	ids := make([]int, 0, len(j.issues))
	for id := range j.issues {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	list := []map[string]any{}
	for _, id := range ids {
		iss := j.issues[id]
		if pm[1] == JiraProject && iss.Has(lm[1]) && iss.Status.Category != "done" {
			list = append(list, j.issueJSON(iss))
		}
	}
	answer(w, http.StatusOK, map[string]any{"issues": list, "isLast": true})
}

// createCall answers POST /issue: a Task of the project, reported by the account.
func (j *FakeJira) createCall(w http.ResponseWriter, body []byte) {
	var req struct {
		Fields struct {
			Project struct {
				Key string `json:"key"`
			} `json:"project"`
			IssueType struct {
				Name string `json:"name"`
			} `json:"issuetype"`
			Summary     string          `json:"summary"`
			Description json.RawMessage `json:"description"`
			Labels      []string        `json:"labels"`
		} `json:"fields"`
	}
	if err := json.Unmarshal(body, &req); err != nil || req.Fields.Project.Key != JiraProject || req.Fields.Summary == "" {
		badRequest(w, "fake jira: create needs the project "+JiraProject+" and a summary")
		return
	}
	iss := j.create(req.Fields.Summary, jira.ADFText(req.Fields.Description), JiraAccount, req.Fields.Labels)
	answer(w, http.StatusCreated, map[string]any{"id": strconv.Itoa(iss.ID), "key": iss.Key,
		"self": j.URL + "/rest/api/3/issue/" + strconv.Itoa(iss.ID)})
}

// issueCall answers the calls on one issue: the issue, its comments, changelog, remote links and transitions.
func (j *FakeJira) issueCall(w http.ResponseWriter, r *http.Request, iss *JiraIssue, sub string, body []byte) {
	switch {
	case sub == "" && r.Method == http.MethodGet:
		answer(w, http.StatusOK, j.issueJSON(iss))
	case sub == "" && r.Method == http.MethodPut:
		var req struct {
			Update struct {
				Labels []map[string]string `json:"labels"`
			} `json:"update"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			badRequest(w, "fake jira: the edit's body: "+err.Error())
			return
		}
		for _, op := range req.Update.Labels {
			if l, ok := op["add"]; ok {
				j.addLabel(iss, l, JiraAccount)
			}
			if l, ok := op["remove"]; ok {
				j.removeLabel(iss, l, JiraAccount)
			}
		}
		answer(w, http.StatusNoContent, nil)
	case sub == "/comment" && r.Method == http.MethodGet:
		list := []map[string]any{}
		for _, c := range iss.Comments {
			list = append(list, map[string]any{"author": jiraUser(c.Author), "body": c.Body, "created": jiraTime(c.At)})
		}
		answer(w, http.StatusOK, paged(r, "comments", list))
	case sub == "/comment" && r.Method == http.MethodPost:
		var req struct {
			Body json.RawMessage `json:"body"`
		}
		if err := json.Unmarshal(body, &req); err != nil || len(req.Body) == 0 {
			badRequest(w, "fake jira: a comment needs a body")
			return
		}
		at := j.tick()
		iss.Comments = append(iss.Comments, JiraComment{Author: JiraAccount, Body: req.Body, Text: jira.ADFText(req.Body), At: at})
		iss.Updated = at
		answer(w, http.StatusCreated, map[string]any{"id": strconv.Itoa(len(iss.Comments))})
	case sub == "/changelog" && r.Method == http.MethodGet:
		list := []map[string]any{}
		for _, c := range iss.Changelog {
			list = append(list, map[string]any{"author": jiraUser(c.Author), "created": jiraTime(c.At),
				"items": []map[string]any{{"field": c.Field, "fromString": c.From, "toString": c.To}}})
		}
		answer(w, http.StatusOK, paged(r, "values", list))
	case sub == "/remotelink" && r.Method == http.MethodPost:
		var req struct {
			GlobalID string `json:"globalId"`
			Object   struct {
				URL   string `json:"url"`
				Title string `json:"title"`
			} `json:"object"`
		}
		if err := json.Unmarshal(body, &req); err != nil || req.Object.URL == "" {
			badRequest(w, "fake jira: a remote link needs object.url")
			return
		}
		l := JiraLink{GlobalID: req.GlobalID, URL: req.Object.URL, Title: req.Object.Title}
		for i := range iss.Links {
			if l.GlobalID != "" && iss.Links[i].GlobalID == l.GlobalID {
				iss.Links[i] = l
				answer(w, http.StatusOK, map[string]any{"id": i + 1})
				return
			}
		}
		iss.Links = append(iss.Links, l)
		answer(w, http.StatusCreated, map[string]any{"id": len(iss.Links)})
	case sub == "/transitions" && r.Method == http.MethodGet:
		list := []map[string]any{}
		for _, t := range jiraTransitions {
			if t.To != iss.Status {
				list = append(list, map[string]any{"id": t.ID, "name": t.Name, "to": jiraStatus(t.To)})
			}
		}
		answer(w, http.StatusOK, map[string]any{"transitions": list})
	case sub == "/transitions" && r.Method == http.MethodPost:
		var req struct {
			Transition struct {
				ID string `json:"id"`
			} `json:"transition"`
		}
		_ = json.Unmarshal(body, &req)
		for _, t := range jiraTransitions {
			if t.ID == req.Transition.ID && t.To != iss.Status {
				from := iss.Status.Name
				iss.Status = t.To
				iss.Transitions = append(iss.Transitions, t.Name)
				j.changed(iss, JiraAccount, "status", from, t.To.Name)
				answer(w, http.StatusNoContent, nil)
				return
			}
		}
		badRequest(w, "fake jira: no transition "+req.Transition.ID+" from "+iss.Status.Name)
	default:
		answer(w, http.StatusMethodNotAllowed, map[string]any{"errorMessages": []string{"fake jira: no such call " + r.Method + " " + r.URL.Path}})
	}
}

// paged is one startAt page of list under key, with startAt, maxResults, total and isLast.
func paged(r *http.Request, key string, list []map[string]any) map[string]any {
	start, _ := strconv.Atoi(r.URL.Query().Get("startAt"))
	max, err := strconv.Atoi(r.URL.Query().Get("maxResults"))
	if err != nil || max <= 0 {
		max = 50
	}
	if start < 0 || start > len(list) {
		start = len(list)
	}
	end := start + max
	if end > len(list) {
		end = len(list)
	}
	return map[string]any{"startAt": start, "maxResults": max, "total": len(list), "isLast": end >= len(list),
		key: list[start:end]}
}
