package jira

// The client: Jira Cloud REST API v3 over net/http with basic auth (SPEC J2). One call has Timeout; a 429, or a
// 503 of a call that is safe to repeat (see retryable), is tried once more after Retry-After, at most
// maxRetryAfter. An error names the call, the status and Jira's own message, never the token.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// maxRetryAfter is the longest Retry-After the client waits for before its one retry.
const maxRetryAfter = 60 * time.Second

// defaultRetryAfter is the wait before the retry when Jira sends no usable Retry-After.
const defaultRetryAfter = time.Second

// pageSize is the maxResults asked of every paged call.
const pageSize = 100

// maxBody is the most of an answer the client reads.
const maxBody = 32 << 20

// client calls one Jira site as one account.
type client struct {
	site         string // scheme and host, no trailing slash
	email, token string
	http         *http.Client
	wait         func(ctx context.Context, d time.Duration) error // before the retry; tests replace it
}

// newClient checks the site, the e-mail and the token and returns their client. The site is https, or http
// on 127.0.0.1 or localhost only (tests).
func newClient(c Config) (*client, error) {
	site, err := checkSite(c.Site)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(c.Email) == "" {
		return nil, errors.New("jira: no e-mail: set tickets.jira_email")
	}
	if strings.TrimSpace(c.Token) == "" {
		return nil, fmt.Errorf("jira: no token: set %s, or run wavego tickets jira login", TokenEnv)
	}
	h := c.HTTP
	if h == nil {
		h = &http.Client{Timeout: Timeout}
	}
	return &client{site: site, email: strings.TrimSpace(c.Email), token: strings.TrimSpace(c.Token), http: h, wait: sleepCtx}, nil
}

// checkSite returns the site as scheme://host[:port], or why it is refused.
func checkSite(site string) (string, error) {
	s := strings.TrimRight(strings.TrimSpace(site), "/")
	if s == "" {
		return "", errors.New("jira: no site: set tickets.jira_site to https://<name>.atlassian.net")
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("jira: the site %q is not of the form https://<name>.atlassian.net", s)
	}
	h := strings.ToLower(u.Hostname())
	loopback := h == "127.0.0.1" || h == "localhost"
	switch u.Scheme {
	case "https":
		// The token goes to this host as basic auth: only a Jira Cloud host, or loopback for tests.
		if !loopback && (!strings.HasSuffix(h, ".atlassian.net") || h == ".atlassian.net") {
			return "", fmt.Errorf("jira: the site %s is not a Jira Cloud site: write it like https://<name>.atlassian.net", s)
		}
	case "http":
		if !loopback {
			return "", fmt.Errorf("jira: the site %s must use https", s)
		}
	default:
		return "", fmt.Errorf("jira: the site %s must use https", s)
	}
	return u.Scheme + "://" + u.Host, nil
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Error is a call Jira answered with an error status.
type Error struct {
	Call    string // "GET /rest/api/3/issue/10001"
	Status  int
	Message string // Jira's own words; may be empty
}

func (e *Error) Error() string {
	s := fmt.Sprintf("jira: %s: %d %s", e.Call, e.Status, http.StatusText(e.Status))
	if e.Message != "" {
		s += ": " + e.Message
	}
	return s
}

// hide takes the token out of s, should anything ever echo it.
func (c *client) hide(s string) string {
	if c.token == "" {
		return s
	}
	return strings.ReplaceAll(s, c.token, "[token]")
}

// do makes one call: method on path (under /rest/api/3) with query, body sent as JSON when not nil, and the
// answer decoded into out when not nil.
func (c *client) do(ctx context.Context, method, path string, query url.Values, body, out any) error {
	call := method + " " + path
	var payload []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("jira: %s: encode the request: %w", call, err)
		}
		payload = b
	}
	target := c.site + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	for attempt := 0; ; attempt++ {
		status, header, data, err := c.once(ctx, method, target, payload)
		if err != nil {
			return fmt.Errorf("jira: %s: %s", call, c.hide(err.Error()))
		}
		if attempt == 0 && retryable(method, path, status) {
			if err := c.wait(ctx, retryAfter(header.Get("Retry-After"), time.Now())); err != nil {
				return fmt.Errorf("jira: %s: %s", call, err)
			}
			continue
		}
		if status < 200 || status > 299 {
			return &Error{Call: call, Status: status, Message: c.hide(jiraMessage(data))}
		}
		if out == nil || len(bytes.TrimSpace(data)) == 0 {
			return nil
		}
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("jira: %s: read the answer: %s", call, c.hide(err.Error()))
		}
		return nil
	}
}

// retryable says whether an answer with status is tried once more. A 429 is: Jira's rate limit refuses the
// call before it runs. A 503 is only for a call that does the same when repeated: GET, PUT (the label edit
// adds and removes) and the search, a POST that only reads; a create, comment, remote link or transition
// that Jira ran before it answered 503 would be done twice.
func retryable(method, path string, status int) bool {
	switch status {
	case http.StatusTooManyRequests:
		return true
	case http.StatusServiceUnavailable:
		return method == http.MethodGet || method == http.MethodPut ||
			(method == http.MethodPost && path == "/rest/api/3/search/jql")
	}
	return false
}

// once sends one request with its own Timeout.
func (c *client) once(ctx context.Context, method, target string, payload []byte) (int, http.Header, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	var rd io.Reader
	if payload != nil {
		rd = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, rd)
	if err != nil {
		return 0, nil, nil, err
	}
	req.SetBasicAuth(c.email, c.token)
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // the URL is in the call already
		}
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return 0, nil, nil, fmt.Errorf("no answer within %s", Timeout)
		}
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return 0, nil, nil, fmt.Errorf("read the answer: %w", err)
	}
	return resp.StatusCode, resp.Header, data, nil
}

// retryAfter reads a Retry-After header, seconds or an HTTP date, capped at maxRetryAfter.
func retryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	d := defaultRetryAfter
	if n, err := strconv.Atoi(v); err == nil && n >= 0 {
		d = time.Duration(n) * time.Second
	} else if t, err := http.ParseTime(v); err == nil {
		d = t.Sub(now)
		if d < 0 {
			d = 0
		}
	}
	if d > maxRetryAfter {
		d = maxRetryAfter
	}
	return d
}

// jiraMessage is Jira's own message out of an error answer: errorMessages, then errors by field, else the
// first line of the body.
func jiraMessage(data []byte) string {
	var v struct {
		ErrorMessages []string          `json:"errorMessages"`
		Errors        map[string]string `json:"errors"`
		Message       string            `json:"message"`
	}
	if json.Unmarshal(data, &v) == nil {
		parts := append([]string{}, v.ErrorMessages...)
		keys := make([]string, 0, len(v.Errors))
		for k := range v.Errors {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			parts = append(parts, k+": "+v.Errors[k])
		}
		if v.Message != "" {
			parts = append(parts, v.Message)
		}
		if len(parts) > 0 {
			return strings.Join(parts, "; ")
		}
	}
	s := strings.TrimSpace(string(data))
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}

// The answers of the calls, as far as wavego reads them.

type jUser struct {
	AccountID   string `json:"accountId"`
	DisplayName string `json:"displayName"`
	AccountType string `json:"accountType"` // "atlassian", "app", "customer"
}

type jStatus struct {
	Name           string `json:"name"`
	StatusCategory struct {
		Key string `json:"key"` // "new", "indeterminate", "done"
	} `json:"statusCategory"`
}

func (s jStatus) done() bool { return s.StatusCategory.Key == "done" }

type jIssue struct {
	ID     string `json:"id"`
	Key    string `json:"key"`
	Fields struct {
		Summary     string          `json:"summary"`
		Description json.RawMessage `json:"description"`
		Labels      []string        `json:"labels"`
		Status      jStatus         `json:"status"`
		Updated     jTime           `json:"updated"`
		Reporter    *jUser          `json:"reporter"`
	} `json:"fields"`
}

type jComment struct {
	Author  *jUser          `json:"author"`
	Body    json.RawMessage `json:"body"`
	Created jTime           `json:"created"`
}

type jHistory struct {
	Author  *jUser `json:"author"`
	Created jTime  `json:"created"`
	Items   []struct {
		Field      string `json:"field"`
		FromString string `json:"fromString"`
		ToString   string `json:"toString"`
	} `json:"items"`
}

type jTransition struct {
	ID   string  `json:"id"`
	Name string  `json:"name"`
	To   jStatus `json:"to"`
}

// jTime is a Jira time, "2026-12-20T10:00:00.000+0000"; RFC 3339 is read too.
type jTime struct{ time.Time }

func (t *jTime) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil || s == "" {
		return nil // null or not a string: no time
	}
	for _, layout := range []string{"2006-01-02T15:04:05.000-0700", "2006-01-02T15:04:05-0700", time.RFC3339Nano} {
		if v, err := time.Parse(layout, s); err == nil {
			t.Time = v
			return nil
		}
	}
	return fmt.Errorf("unknown time %q", s)
}

// issueFields are the fields an issue is read with.
var issueFields = []string{"summary", "description", "labels", "status", "updated", "reporter"}

// myself is GET /myself: the token's account.
func (c *client) myself(ctx context.Context) (jUser, error) {
	var u jUser
	err := c.do(ctx, http.MethodGet, "/rest/api/3/myself", nil, nil, &u)
	if err == nil && u.AccountID == "" {
		err = errors.New("jira: GET /rest/api/3/myself: the answer has no accountId")
	}
	return u, err
}

// search is POST /search/jql, every page.
func (c *client) search(ctx context.Context, jql string) ([]jIssue, error) {
	var all []jIssue
	token := ""
	for {
		body := map[string]any{"jql": jql, "fields": issueFields, "maxResults": pageSize}
		if token != "" {
			body["nextPageToken"] = token
		}
		var page struct {
			Issues        []jIssue `json:"issues"`
			NextPageToken string   `json:"nextPageToken"`
			IsLast        *bool    `json:"isLast"`
		}
		if err := c.do(ctx, http.MethodPost, "/rest/api/3/search/jql", nil, body, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Issues...)
		if page.NextPageToken == "" || page.NextPageToken == token || (page.IsLast != nil && *page.IsLast) {
			return all, nil
		}
		token = page.NextPageToken
	}
}

func issuePath(id int) string { return "/rest/api/3/issue/" + strconv.Itoa(id) }

// issue is GET /issue/{id} with issueFields (or the fields given).
func (c *client) issue(ctx context.Context, id int, fields ...string) (jIssue, error) {
	if len(fields) == 0 {
		fields = issueFields
	}
	var i jIssue
	err := c.do(ctx, http.MethodGet, issuePath(id), url.Values{"fields": {strings.Join(fields, ",")}}, nil, &i)
	return i, err
}

// paged reads every page of a startAt-paged list at path; the list is under key.
func paged[T any](ctx context.Context, c *client, path, key string, extra url.Values) ([]T, error) {
	var all []T
	start := 0
	for {
		q := url.Values{"startAt": {strconv.Itoa(start)}, "maxResults": {strconv.Itoa(pageSize)}}
		for k, v := range extra {
			q[k] = v
		}
		var page map[string]json.RawMessage
		if err := c.do(ctx, http.MethodGet, path, q, nil, &page); err != nil {
			return nil, err
		}
		var items []T
		if raw, ok := page[key]; ok {
			if err := json.Unmarshal(raw, &items); err != nil {
				return nil, fmt.Errorf("jira: GET %s: read the answer: %v", path, err)
			}
		}
		all = append(all, items...)
		var total int
		var isLast *bool
		_ = json.Unmarshal(page["total"], &total)
		if raw, ok := page["isLast"]; ok {
			var b bool
			if json.Unmarshal(raw, &b) == nil {
				isLast = &b
			}
		}
		start += len(items)
		switch {
		case len(items) == 0:
			return all, nil
		case isLast != nil:
			if *isLast {
				return all, nil
			}
		case start >= total:
			return all, nil
		}
	}
}

// comments is GET /issue/{id}/comment, every page.
func (c *client) comments(ctx context.Context, id int) ([]jComment, error) {
	return paged[jComment](ctx, c, issuePath(id)+"/comment", "comments", url.Values{"orderBy": {"created"}})
}

// changelog is GET /issue/{id}/changelog, every page.
func (c *client) changelog(ctx context.Context, id int) ([]jHistory, error) {
	return paged[jHistory](ctx, c, issuePath(id)+"/changelog", "values", nil)
}

// editLabels is PUT /issue/{id} with update.labels: add, then remove.
func (c *client) editLabels(ctx context.Context, id int, add, remove []string) error {
	ops := []map[string]string{}
	for _, l := range add {
		ops = append(ops, map[string]string{"add": l})
	}
	for _, l := range remove {
		ops = append(ops, map[string]string{"remove": l})
	}
	body := map[string]any{"update": map[string]any{"labels": ops}}
	return c.do(ctx, http.MethodPut, issuePath(id), url.Values{"notifyUsers": {"false"}}, body, nil)
}

// comment is POST /issue/{id}/comment.
func (c *client) comment(ctx context.Context, id int, body json.RawMessage) error {
	return c.do(ctx, http.MethodPost, issuePath(id)+"/comment", nil, map[string]any{"body": body}, nil)
}

// createTask is POST /issue: a Task in project; it returns the new issue's id.
func (c *client) createTask(ctx context.Context, project, summary string, description json.RawMessage, labels []string) (int, error) {
	fields := map[string]any{
		"project":     map[string]string{"key": project},
		"issuetype":   map[string]string{"name": "Task"},
		"summary":     summary,
		"description": description,
	}
	if len(labels) > 0 {
		fields["labels"] = labels
	}
	var out struct {
		ID  string `json:"id"`
		Key string `json:"key"`
	}
	if err := c.do(ctx, http.MethodPost, "/rest/api/3/issue", nil, map[string]any{"fields": fields}, &out); err != nil {
		return 0, err
	}
	id, err := strconv.Atoi(out.ID)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("jira: POST /rest/api/3/issue: the answer has no issue id (key %q); look for the issue in Jira before trying again", out.Key)
	}
	return id, nil
}

// remoteLink is POST /issue/{id}/remotelink; the URL is the global id, so linking again updates the link.
func (c *client) remoteLink(ctx context.Context, id int, link, title string) error {
	body := map[string]any{"globalId": link, "object": map[string]string{"url": link, "title": title}}
	return c.do(ctx, http.MethodPost, issuePath(id)+"/remotelink", nil, body, nil)
}

// transitions is GET /issue/{id}/transitions.
func (c *client) transitions(ctx context.Context, id int) ([]jTransition, error) {
	var out struct {
		Transitions []jTransition `json:"transitions"`
	}
	err := c.do(ctx, http.MethodGet, issuePath(id)+"/transitions", nil, nil, &out)
	return out.Transitions, err
}

// transition is POST /issue/{id}/transitions.
func (c *client) transition(ctx context.Context, id int, transitionID string) error {
	body := map[string]any{"transition": map[string]string{"id": transitionID}}
	return c.do(ctx, http.MethodPost, issuePath(id)+"/transitions", nil, body, nil)
}

// project is GET /project/{key}.
func (c *client) project(ctx context.Context, key string) (key2, name string, err error) {
	var out struct {
		Key  string `json:"key"`
		Name string `json:"name"`
	}
	err = c.do(ctx, http.MethodGet, "/rest/api/3/project/"+url.PathEscape(key), nil, nil, &out)
	return out.Key, out.Name, err
}
