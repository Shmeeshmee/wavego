package jira

import (
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// issueJSON is a Jira issue as GET /issue and the search return it.
func issueJSON(id, key, summary, category string, labels ...string) string {
	l := `[]`
	if len(labels) > 0 {
		l = `["` + strings.Join(labels, `","`) + `"]`
	}
	return `{"id":"` + id + `","key":"` + key + `","fields":{"summary":"` + summary + `",` +
		`"description":{"version":1,"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"Body of ` + key + `"}]}]},` +
		`"labels":` + l + `,"status":{"name":"S-` + category + `","statusCategory":{"key":"` + category + `"}},` +
		`"updated":"2026-12-20T10:00:00.000+0000","reporter":{"accountId":"rep-1","displayName":"Rep"}}}`
}

// TestLabeledIssues: the JQL of J3, the fields, paging by nextPageToken, Done-category issues left out,
// sorted by number.
func TestLabeledIssues(t *testing.T) {
	f := newFake(t)
	var bodies []string
	f.handle("POST /rest/api/3/search/jql", func(w http.ResponseWriter, _ *http.Request, body string) {
		bodies = append(bodies, body)
		if !strings.Contains(body, "nextPageToken") {
			_, _ = io.WriteString(w, `{"issues":[`+issueJSON("10012", "APP-12", "Second", "indeterminate", "wavego")+`],"nextPageToken":"p2","isLast":false}`)
			return
		}
		_, _ = io.WriteString(w, `{"issues":[`+issueJSON("10003", "APP-3", "First", "new", "wavego", "ui")+`,`+
			issueJSON("10004", "APP-4", "Closed one", "done", "wavego")+`],"isLast":true}`)
	})
	list, err := f.forge(t, "", nil).LabeledIssues(`wavego`)
	if err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 2 {
		t.Fatalf("pages %d", len(bodies))
	}
	first, second := jsonOf(t, bodies[0]), jsonOf(t, bodies[1])
	wantJQL := `project = "APP" AND labels = "wavego" AND statusCategory != Done`
	if first["jql"] != wantJQL || second["jql"] != wantJQL || second["nextPageToken"] != "p2" {
		t.Errorf("bodies %s | %s", bodies[0], bodies[1])
	}
	if !reflect.DeepEqual(first["fields"], []any{"summary", "description", "labels", "status", "updated", "reporter"}) {
		t.Errorf("fields %v", first["fields"])
	}
	want := []core.Issue{
		{Number: 10003, Key: "APP-3", Title: "First", Body: "Body of APP-3", URL: f.srv.URL + "/browse/APP-3",
			Author: "rep-1", State: core.IssueOpen, Labels: []string{"wavego", "ui"},
			UpdatedAt: time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)},
		{Number: 10012, Key: "APP-12", Title: "Second", Body: "Body of APP-12", URL: f.srv.URL + "/browse/APP-12",
			Author: "rep-1", State: core.IssueOpen, Labels: []string{"wavego"},
			UpdatedAt: time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)},
	}
	if len(list) != 2 {
		t.Fatalf("%+v", list)
	}
	for i := range want {
		if !list[i].UpdatedAt.Equal(want[i].UpdatedAt) {
			t.Errorf("%d: updated %v", i, list[i].UpdatedAt)
		}
		list[i].UpdatedAt = want[i].UpdatedAt
	}
	if !reflect.DeepEqual(list, want) {
		t.Errorf("got  %+v\nwant %+v", list, want)
	}
	checkAuth(t, f.requests())
}

// TestJQLQuoting: a quote in a label cannot end the JQL string.
func TestJQLQuoting(t *testing.T) {
	if got := jqlString(`a"b\c`); got != `"a\"b\\c"` {
		t.Errorf("%s", got)
	}
}

// TestIssue: the fields asked for, a Done issue closed, comments over two pages, oldest first, an app's a bot's.
func TestIssue(t *testing.T) {
	f := newFake(t)
	f.on("GET /rest/api/3/issue/10012", 200, issueJSON("10012", "APP-12", "Fix it", "done", "wavego"))
	var queries []string
	f.handle("GET /rest/api/3/issue/10012/comment", func(w http.ResponseWriter, r *http.Request, _ string) {
		queries = append(queries, r.URL.RawQuery)
		c := func(acc, typ, text, at string) string {
			return `{"author":{"accountId":"` + acc + `","accountType":"` + typ + `"},"body":{"version":1,"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"` + text + `"}]}]},"created":"` + at + `"}`
		}
		if r.URL.Query().Get("startAt") == "0" {
			_, _ = io.WriteString(w, `{"startAt":0,"maxResults":2,"total":3,"comments":[`+
				c("u-2", "atlassian", "second", "2026-12-20T11:00:00.000+0000")+`,`+
				c("u-1", "atlassian", "first", "2026-12-20T09:00:00.000+0000")+`]}`)
			return
		}
		_, _ = io.WriteString(w, `{"startAt":2,"maxResults":2,"total":3,"comments":[`+c("app-1", "app", "by the bot", "2026-12-20T12:30:00.000+0200")+`]}`)
	})
	iss, err := f.forge(t, "", nil).Issue(10012)
	if err != nil {
		t.Fatal(err)
	}
	if got := f.requests()[0]; got.Query != "fields=summary%2Cdescription%2Clabels%2Cstatus%2Cupdated%2Creporter" {
		t.Errorf("issue query %q", got.Query)
	}
	if len(queries) != 2 || queries[0] != "maxResults=100&orderBy=created&startAt=0" || queries[1] != "maxResults=100&orderBy=created&startAt=2" {
		t.Errorf("comment queries %v", queries)
	}
	if iss.State != core.IssueClosed || iss.Key != "APP-12" || iss.Title != "Fix it" || iss.Body != "Body of APP-12" {
		t.Errorf("%+v", iss)
	}
	var got []string
	for _, c := range iss.Comments {
		kind := "HUMAN"
		if c.Bot {
			kind = "BOT"
		}
		got = append(got, c.Author+"|"+c.Body+"|"+kind)
	}
	want := []string{"u-1|first|HUMAN", "app-1|by the bot|BOT", "u-2|second|HUMAN"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("comments %v", got)
	}
}

// TestLabeledBy: the newest changelog entry that added the label, across pages; one that removed it or
// touched another field does not count.
func TestLabeledBy(t *testing.T) {
	f := newFake(t)
	h := func(acc, at, field, from, to string) string {
		return `{"author":{"accountId":"` + acc + `"},"created":"` + at + `","items":[{"field":"` + field + `","fromString":"` + from + `","toString":"` + to + `"}]}`
	}
	f.handle("GET /rest/api/3/issue/10012/changelog", func(w http.ResponseWriter, r *http.Request, _ string) {
		if r.URL.Query().Get("startAt") == "0" {
			_, _ = io.WriteString(w, `{"startAt":0,"maxResults":3,"total":5,"isLast":false,"values":[`+
				h("alice", "2026-12-01T10:00:00.000+0000", "labels", "", "wavego")+`,`+
				h("bob", "2026-12-02T10:00:00.000+0000", "labels", "wavego", "")+`,`+
				h("carol", "2026-12-03T10:00:00.000+0000", "labels", "ui", "ui wavego")+`]}`)
			return
		}
		_, _ = io.WriteString(w, `{"startAt":3,"maxResults":3,"total":5,"isLast":true,"values":[`+
			h("dave", "2026-12-04T10:00:00.000+0000", "labels", "ui wavego", "ui wavego wavego:working")+`,`+
			h("erin", "2026-12-05T10:00:00.000+0000", "summary", "wavego", "wavego x")+`]}`)
	})
	fg := f.forge(t, "", nil)
	who, at, found, err := fg.LabeledBy(10012, "wavego")
	if err != nil || !found || who != "carol" || !at.Equal(time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("%q %v %v %v", who, at, found, err)
	}
	if who, _, found, err := fg.LabeledBy(10012, "wavego:working"); err != nil || !found || who != "dave" {
		t.Errorf("working: %q %v %v", who, found, err)
	}
	if _, _, found, err := fg.LabeledBy(10012, "other"); err != nil || found {
		t.Errorf("other: %v %v", found, err)
	}
}

// TestWrites: labels added and removed with update.labels, a comment and a remote link, each with its body.
func TestWrites(t *testing.T) {
	f := newFake(t)
	f.on("PUT /rest/api/3/issue/10012", 204, "")
	f.on("POST /rest/api/3/issue/10012/comment", 201, `{"id":"1"}`)
	f.on("POST /rest/api/3/issue/10012/remotelink", 201, `{"id":1}`)
	fg := f.forge(t, "", nil)
	if err := fg.AddLabels(10012, "wavego:working", "wavego:planned"); err != nil {
		t.Fatal(err)
	}
	if err := fg.AddLabels(10012); err != nil {
		t.Fatal(err)
	}
	if err := fg.RemoveLabel(10012, "wavego"); err != nil {
		t.Fatal(err)
	}
	if err := fg.CommentIssue(10012, "wavego: started."); err != nil {
		t.Fatal(err)
	}
	if err := fg.LinkPR(10012, "https://github.com/o/r/pull/7", "Fix it (APP-12)"); err != nil {
		t.Fatal(err)
	}
	got := f.requests()
	if len(got) != 4 {
		t.Fatalf("%d requests: %+v", len(got), got)
	}
	add, remove, comment, link := jsonOf(t, got[0].Body), jsonOf(t, got[1].Body), jsonOf(t, got[2].Body), jsonOf(t, got[3].Body)
	wantAdd := map[string]any{"update": map[string]any{"labels": []any{map[string]any{"add": "wavego:working"}, map[string]any{"add": "wavego:planned"}}}}
	wantRemove := map[string]any{"update": map[string]any{"labels": []any{map[string]any{"remove": "wavego"}}}}
	if got[0].Method != "PUT" || got[0].Path != "/rest/api/3/issue/10012" || !reflect.DeepEqual(add, wantAdd) {
		t.Errorf("add %+v", got[0])
	}
	if !reflect.DeepEqual(remove, wantRemove) {
		t.Errorf("remove %s", got[1].Body)
	}
	body, _ := comment["body"].(map[string]any)
	if got[2].Path != "/rest/api/3/issue/10012/comment" || body["type"] != "doc" || !strings.Contains(got[2].Body, "wavego: started.") {
		t.Errorf("comment %s", got[2].Body)
	}
	wantLink := map[string]any{"globalId": "https://github.com/o/r/pull/7", "object": map[string]any{"url": "https://github.com/o/r/pull/7", "title": "Fix it (APP-12)"}}
	if got[3].Path != "/rest/api/3/issue/10012/remotelink" || !reflect.DeepEqual(link, wantLink) {
		t.Errorf("link %s", got[3].Body)
	}
	checkAuth(t, got)
}

// TestCreateIssue: a Task in the project with the labels and the text as ADF; the new issue read back.
func TestCreateIssue(t *testing.T) {
	f := newFake(t)
	f.on("POST /rest/api/3/issue", 201, `{"id":"10020","key":"APP-20","self":"x"}`)
	f.on("GET /rest/api/3/issue/10020", 200, issueJSON("10020", "APP-20", "New thing", "new", "wavego"))
	iss, err := f.forge(t, "", nil).CreateIssue("New thing", "Please do it.", []string{"wavego"})
	if err != nil {
		t.Fatal(err)
	}
	if iss.Number != 10020 || iss.Key != "APP-20" || iss.URL != f.srv.URL+"/browse/APP-20" {
		t.Errorf("%+v", iss)
	}
	got := f.requests()
	fields, _ := jsonOf(t, got[0].Body)["fields"].(map[string]any)
	if fields["summary"] != "New thing" || !reflect.DeepEqual(fields["project"], map[string]any{"key": "APP"}) ||
		!reflect.DeepEqual(fields["issuetype"], map[string]any{"name": "Task"}) ||
		!reflect.DeepEqual(fields["labels"], []any{"wavego"}) || !strings.Contains(got[0].Body, "Please do it.") {
		t.Errorf("create %s", got[0].Body)
	}
	if d, _ := fields["description"].(map[string]any); d["type"] != "doc" {
		t.Errorf("description %v", fields["description"])
	}
	f.on("POST /rest/api/3/issue", 201, `{"key":"APP-21"}`)
	if _, err := f.forge(t, "", nil).CreateIssue("x", "y", nil); err == nil || !strings.Contains(err.Error(), "look for the issue in Jira") {
		t.Errorf("no id: %v", err)
	}
}

// ghFake serves DiffStat as the repository's GitHub forge.
type ghFake struct{ core.IssueForge }

func (ghFake) DiffStat(pr int) (int, []string, error) {
	if pr == 7 {
		return 12, []string{"a.go"}, nil
	}
	return 0, nil, errors.New("no such pull request")
}

// TestDiffStat: passed to the GitHub forge; without one, an error.
func TestDiffStat(t *testing.T) {
	f := newFake(t)
	fi, err := New(f.config(), ghFake{})
	if err != nil {
		t.Fatal(err)
	}
	if n, files, err := fi.DiffStat(7); n != 12 || len(files) != 1 || err != nil {
		t.Errorf("%d %v %v", n, files, err)
	}
	if _, _, err := f.forge(t, "", nil).DiffStat(7); err == nil {
		t.Error("no gh: no error")
	}
	if len(f.requests()) != 0 {
		t.Error("DiffStat called Jira")
	}
}

const transitionsJSON = `{"transitions":[
 {"id":"11","name":"Start","to":{"name":"In Progress","statusCategory":{"key":"indeterminate"}}},
 {"id":"31","name":"Ship it","to":{"name":"Released","statusCategory":{"key":"done"}}},
 {"id":"41","name":"Close","to":{"name":"Closed","statusCategory":{"key":"done"}}}]}`

// TestCloseDone: the named transition, the first Done one by default, off, none available, and an issue
// already Done.
func TestCloseDone(t *testing.T) {
	setup := func(t *testing.T, category, transitions string) *fakeJira {
		f := newFake(t)
		f.on("GET /rest/api/3/issue/10012", 200, issueJSON("10012", "APP-12", "Fix", category))
		f.on("GET /rest/api/3/issue/10012/transitions", 200, transitions)
		f.on("POST /rest/api/3/issue/10012/transitions", 204, "")
		return f
	}
	posted := func(f *fakeJira) []string {
		var ids []string
		for _, s := range f.requests() {
			if s.Method == "POST" {
				ids = append(ids, s.Body)
			}
		}
		return ids
	}

	f := setup(t, "indeterminate", transitionsJSON)
	status, err := f.forge(t, "close", nil).CloseDone(10012)
	if err != nil || status != "Closed" || !reflect.DeepEqual(posted(f), []string{`{"transition":{"id":"41"}}`}) {
		t.Errorf("named: %q %v %v", status, err, posted(f))
	}
	if q := f.requests()[0].Query; q != "fields=status" {
		t.Errorf("status query %q", q)
	}
	checkAuth(t, f.requests())

	f = setup(t, "indeterminate", transitionsJSON)
	status, err = f.forge(t, "", nil).CloseDone(10012)
	if err != nil || status != "Released" || !reflect.DeepEqual(posted(f), []string{`{"transition":{"id":"31"}}`}) {
		t.Errorf("default: %q %v %v", status, err, posted(f))
	}

	f = setup(t, "indeterminate", transitionsJSON)
	status, err = f.forge(t, "off", nil).CloseDone(10012)
	if err != nil || status != "" || len(f.requests()) != 0 {
		t.Errorf("off: %q %v %d requests", status, err, len(f.requests()))
	}

	f = setup(t, "indeterminate", `{"transitions":[{"id":"11","name":"Start","to":{"name":"In Progress","statusCategory":{"key":"indeterminate"}}}]}`)
	_, err = f.forge(t, "", nil).CloseDone(10012)
	if err == nil || err.Error() != `jira: APP-12 has no transition to a Done status (it has: "Start"); set tickets.jira_done to the one to use, or to off` || len(posted(f)) != 0 {
		t.Errorf("none: %v", err)
	}
	_, err = f.forge(t, "Deploy", nil).CloseDone(10012)
	if err == nil || !strings.Contains(err.Error(), `no transition named "Deploy" (it has: "Start")`) {
		t.Errorf("named missing: %v", err)
	}
	f = setup(t, "indeterminate", `{"transitions":[]}`)
	if _, err = f.forge(t, "", nil).CloseDone(10012); err == nil || !strings.Contains(err.Error(), "(it has: none)") {
		t.Errorf("empty: %v", err)
	}

	f = setup(t, "done", transitionsJSON)
	status, err = f.forge(t, "", nil).CloseDone(10012)
	if err != nil || status != "S-done" || len(f.requests()) != 1 {
		t.Errorf("already done: %q %v %d requests", status, err, len(f.requests()))
	}
}

// TestPlaceholderADF: the placeholder converters keep the text (adf.go replaces them).
func TestPlaceholderADF(t *testing.T) {
	doc := plainADF("one\n\ntwo")
	if got := plainText(doc); got != "one\ntwo" {
		t.Errorf("%q from %s", got, doc)
	}
	if plainText(nil) != "" || plainText([]byte("null")) != "" {
		t.Error("empty")
	}
}
