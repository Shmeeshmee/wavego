// Package fakeissues is the GitHub issues of the end-to-end tests: a `gh` that answers the issue, label and
// issue-event calls of internal/forge (issues.go) from issues.json in $FAKEGH_DIR, opens pull requests
// (`gh pr create`) as pr-<n>.json files cmd/fakegh reads, gives a pull request's diff size from the bare
// repository $FAKEGH_REMOTE, closes the issues a merged pull request's body names with "Closes #n", and hands
// every other call to cmd/fakegh ($FAKEGH_REAL). The program is fakeissues/gh; tests change the state with
// Update, as a person on GitHub would.
package fakeissues

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Environment variables the program reads.
const (
	DirEnv    = "FAKEGH_DIR"    // the folder of fakegh's files, and of issues.json
	RemoteEnv = "FAKEGH_REMOTE" // the bare repository the pull requests' branches are in
	RealEnv   = "FAKEGH_REAL"   // cmd/fakegh, which answers every call this program does not
)

// File is the state of the issues, in $FAKEGH_DIR.
const File = "issues.json"

// Event is one issue event: labeled, unlabeled or closed.
type Event struct {
	Event string    `json:"event"`
	Actor string    `json:"actor"`
	Label string    `json:"label,omitempty"`
	At    time.Time `json:"at"`
}

// Comment is one comment on an issue.
type Comment struct {
	ID     int64     `json:"id"`
	Author string    `json:"author"`
	Bot    bool      `json:"bot,omitempty"`
	Body   string    `json:"body"`
	At     time.Time `json:"at"`
}

// Issue is one issue.
type Issue struct {
	Number   int       `json:"number"`
	Title    string    `json:"title"`
	Body     string    `json:"body"`
	Author   string    `json:"author"`
	State    string    `json:"state"` // open or closed
	Labels   []string  `json:"labels"`
	Events   []Event   `json:"events"`
	Comments []Comment `json:"comments"`
	Updated  time.Time `json:"updated"`
}

// State is issues.json: the repository's labels, its issues, and the calls that changed them.
type State struct {
	Labels  []string `json:"labels"`
	Issues  []Issue  `json:"issues"`
	Changes []Change `json:"changes"`
}

// Change is one change made through the program, in order: op is label_create, add_label, remove_label,
// comment, create, close or pr_create.
type Change struct {
	Op     string `json:"op"`
	Number int    `json:"number,omitempty"`
	Label  string `json:"label,omitempty"`
	Body   string `json:"body,omitempty"`
	Actor  string `json:"actor,omitempty"`
}

// Issue returns issue n, or nil.
func (s *State) Issue(n int) *Issue {
	for i := range s.Issues {
		if s.Issues[i].Number == n {
			return &s.Issues[i]
		}
	}
	return nil
}

// HasLabel reports whether the repository has the label (GitHub compares label names without case).
func (s *State) HasLabel(name string) bool {
	for _, l := range s.Labels {
		if strings.EqualFold(l, name) {
			return true
		}
	}
	return false
}

// Has reports whether the issue carries the label.
func (i *Issue) Has(label string) bool {
	for _, l := range i.Labels {
		if strings.EqualFold(l, label) {
			return true
		}
	}
	return false
}

// AddLabel puts label on the issue as actor, at a time after every earlier event, with a labeled event.
func (s *State) AddLabel(i *Issue, label, actor string) {
	if !s.HasLabel(label) {
		s.Labels = append(s.Labels, label)
	}
	if i.Has(label) {
		return
	}
	i.Labels = append(i.Labels, label)
	i.event("labeled", actor, label)
}

// RemoveLabel takes label off the issue as actor, with an unlabeled event.
func (s *State) RemoveLabel(i *Issue, label, actor string) {
	for k, l := range i.Labels {
		if strings.EqualFold(l, label) {
			i.Labels = append(i.Labels[:k], i.Labels[k+1:]...)
			i.event("unlabeled", actor, label)
			return
		}
	}
}

// AddComment writes a comment on the issue as author.
func (i *Issue) AddComment(author, body string) {
	at := i.next()
	i.Comments = append(i.Comments, Comment{ID: at.UnixNano(), Author: author, Body: body, At: at})
	i.Updated = at
}

// Close closes the issue as actor.
func (i *Issue) Close(actor string) {
	if i.State == "closed" {
		return
	}
	i.State = "closed"
	i.event("closed", actor, "")
}

func (i *Issue) event(what, actor, label string) {
	at := i.next()
	i.Events = append(i.Events, Event{Event: what, Actor: actor, Label: label, At: at})
	i.Updated = at
}

// next is now, or just after the issue's last event or comment when now is not later: the order of what
// happened is kept even within one clock tick.
func (i *Issue) next() time.Time {
	at := time.Now().UTC()
	last := i.Updated
	for _, e := range i.Events {
		if e.At.After(last) {
			last = e.At
		}
	}
	for _, c := range i.Comments {
		if c.At.After(last) {
			last = c.At
		}
	}
	if !at.After(last) {
		at = last.Add(time.Millisecond)
	}
	return at
}

// lock takes the folder's lock of the issues; cmd/fakegh's own lock is another file.
func lock(dir string) (func(), error) {
	return flock(filepath.Join(dir, ".issues.lock"))
}

func flock(path string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	l, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(l.Fd()), syscall.LOCK_EX); err != nil {
		l.Close()
		return nil, err
	}
	return func() { _ = syscall.Flock(int(l.Fd()), syscall.LOCK_UN); l.Close() }, nil
}

func load(dir string) (State, error) {
	var s State
	b, err := os.ReadFile(filepath.Join(dir, File))
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return s, fmt.Errorf("fakeissues: %s: %v", File, err)
	}
	return s, nil
}

func save(dir string, s State) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, "."+File+".tmp")
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, File))
}

// Update changes the state in dir under its lock, as the program does.
func Update(dir string, change func(*State) error) error {
	unlock, err := lock(dir)
	if err != nil {
		return err
	}
	defer unlock()
	s, err := load(dir)
	if err != nil {
		return err
	}
	if err := change(&s); err != nil {
		return err
	}
	return save(dir, s)
}

// Read returns the state in dir.
func Read(dir string) (State, error) {
	unlock, err := lock(dir)
	if err != nil {
		return State{}, err
	}
	defer unlock()
	return load(dir)
}

// Open adds an open issue by author with labels put on by labeller, and returns its number: the next free
// number among the issues and the pull requests, as GitHub numbers them.
func (s *State) Open(dir, title, body, author, labeller string, labels ...string) int {
	n := s.nextNumber(dir)
	s.Issues = append(s.Issues, Issue{Number: n, Title: title, Body: body, Author: author, State: "open",
		Labels: []string{}, Events: []Event{}, Comments: []Comment{}, Updated: time.Now().UTC()})
	i := s.Issue(n)
	for _, l := range labels {
		s.AddLabel(i, l, labeller)
	}
	return n
}

var prFile = regexp.MustCompile(`^pr-(\d+)\.json$`)

func (s *State) nextNumber(dir string) int {
	n := 0
	for _, i := range s.Issues {
		n = max(n, i.Number)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if m := prFile.FindStringSubmatch(e.Name()); m != nil {
			k, _ := strconv.Atoi(m[1])
			n = max(n, k)
		}
	}
	return n + 1
}

// ---- the program ----

// Main answers one gh call and returns its exit status.
func Main(args []string, stdout, stderr io.Writer) int {
	dir := os.Getenv(DirEnv)
	if dir == "" {
		fmt.Fprintf(stderr, "fakeissues: set %s\n", DirEnv)
		return 2
	}
	p := &prog{dir: dir, stdout: stdout, stderr: stderr}
	handled, code, err := p.do(args)
	if !handled {
		return p.real(args)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		if code == 0 {
			code = 1
		}
	}
	return code
}

type prog struct {
	dir            string
	stdout, stderr io.Writer
}

// real runs cmd/fakegh with the same arguments and streams.
func (p *prog) real(args []string) int {
	bin := os.Getenv(RealEnv)
	if bin == "" {
		fmt.Fprintf(p.stderr, "fakeissues: set %s to cmd/fakegh\n", RealEnv)
		return 2
	}
	cmd := exec.Command(bin, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, p.stdout, p.stderr
	err := cmd.Run()
	var ee *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &ee):
		return ee.ExitCode()
	default:
		fmt.Fprintf(p.stderr, "fakeissues: %v\n", err)
		return 2
	}
}

type user struct {
	Login     string `json:"login"`
	SignedOut bool   `json:"signed_out"`
}

type repo struct {
	NameWithOwner string `json:"name_with_owner"`
}

func (p *prog) readJSON(name string, v any) error {
	b, err := os.ReadFile(filepath.Join(p.dir, name))
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func (p *prog) login() (string, bool) {
	var u user
	if err := p.readJSON("user.json", &u); err != nil || u.SignedOut {
		return "", false
	}
	return u.Login, true
}

func (p *prog) nameWithOwner() string {
	var r repo
	if err := p.readJSON("repo.json", &r); err != nil || r.NameWithOwner == "" {
		return "octo-user/example-app"
	}
	return r.NameWithOwner
}

func (p *prog) print(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(p.stdout, string(b))
	return err
}

func flagValue(args []string, name string) (string, bool) {
	for i, a := range args {
		if a == name && i+1 < len(args) {
			return args[i+1], true
		}
		if v, ok := strings.CutPrefix(a, name+"="); ok {
			return v, true
		}
	}
	return "", false
}

func flagValues(args []string, name string) []string {
	var out []string
	for i, a := range args {
		if a == name && i+1 < len(args) {
			out = append(out, args[i+1])
		}
	}
	return out
}

var (
	issueCommentsPath = regexp.MustCompile(`^repos/[^/]+/[^/]+/issues/(\d+)/comments(\?.*)?$`)
	issueEventsPath   = regexp.MustCompile(`^repos/[^/]+/[^/]+/issues/(\d+)/events(\?.*)?$`)
)

// do answers the calls this program knows; handled is false for the others.
func (p *prog) do(args []string) (handled bool, code int, err error) {
	if len(args) < 2 {
		return false, 0, nil
	}
	cmd := args[0] + " " + args[1]
	switch cmd {
	case "issue list", "issue view", "issue edit", "issue comment", "issue create", "label list", "label create":
	case "pr create":
	case "pr view":
		if f, _ := flagValue(args, "--json"); !strings.Contains(f, "additions") {
			return false, 0, nil
		}
	case "pr merge":
		return true, p.merge(args), nil
	default:
		if args[0] != "api" || !p.issueAPI(args[1:]) {
			return false, 0, nil
		}
	}
	login, ok := p.login()
	if !ok {
		return false, 0, nil // cmd/fakegh gives the signed-out answer
	}
	unlock, err := lock(p.dir)
	if err != nil {
		return true, 2, err
	}
	defer unlock()
	s, err := load(p.dir)
	if err != nil {
		return true, 2, err
	}
	changed := false
	switch cmd {
	case "issue list":
		code, err = p.issueList(&s, args[2:])
	case "issue view":
		code, err = p.issueView(&s, args[2:])
	case "issue edit":
		code, err = p.issueEdit(&s, args[2:], login)
		changed = true
	case "issue comment":
		code, err = p.issueComment(&s, args[2:], login)
		changed = true
	case "issue create":
		code, err = p.issueCreate(&s, args[2:], login)
		changed = true
	case "label list":
		code, err = 0, p.print(labelList(s.Labels))
	case "label create":
		code, err = p.labelCreate(&s, args[2:])
		changed = true
	case "pr create":
		code, err = p.prCreate(&s, args[2:], login)
		changed = true
	case "pr view":
		code, err = p.prDiff(args[2:])
	default:
		code, err = p.api(&s, args[1:])
	}
	if changed && code == 0 && err == nil {
		if serr := save(p.dir, s); serr != nil {
			return true, 2, serr
		}
	}
	return true, code, err
}

// issueAPI reports whether a gh api call is about an issue this program keeps.
func (p *prog) issueAPI(args []string) bool {
	for _, a := range args {
		m := issueEventsPath.FindStringSubmatch(a)
		if m == nil {
			m = issueCommentsPath.FindStringSubmatch(a)
		}
		if m == nil {
			continue
		}
		n, _ := strconv.Atoi(m[1])
		s, err := Read(p.dir)
		return err == nil && s.Issue(n) != nil
	}
	return false
}

func labelList(labels []string) []map[string]string {
	out := []map[string]string{}
	for _, l := range labels {
		out = append(out, map[string]string{"name": l})
	}
	return out
}

type ghIssue struct {
	Number    int                 `json:"number"`
	Title     string              `json:"title"`
	Body      string              `json:"body"`
	URL       string              `json:"url"`
	Author    map[string]string   `json:"author"`
	State     string              `json:"state"`
	Labels    []map[string]string `json:"labels"`
	UpdatedAt time.Time           `json:"updatedAt"`
}

func (p *prog) gh(i Issue) ghIssue {
	return ghIssue{Number: i.Number, Title: i.Title, Body: i.Body, URL: fmt.Sprintf("https://github.com/%s/issues/%d", p.nameWithOwner(), i.Number),
		Author: map[string]string{"login": i.Author}, State: strings.ToUpper(i.State), Labels: labelList(i.Labels), UpdatedAt: i.Updated}
}

func (p *prog) issueList(s *State, args []string) (int, error) {
	label, _ := flagValue(args, "--label")
	state, _ := flagValue(args, "--state")
	out := []ghIssue{}
	for _, i := range s.Issues {
		if (state == "" || state == "open") && i.State != "open" {
			continue
		}
		if label != "" && !i.Has(label) {
			continue
		}
		out = append(out, p.gh(i))
	}
	return 0, p.print(out)
}

func (p *prog) issue(s *State, args []string) (*Issue, error) {
	if len(args) == 0 {
		return nil, errors.New("fakeissues: an issue number is needed")
	}
	n, err := strconv.Atoi(strings.TrimPrefix(args[0], "#"))
	if err != nil {
		return nil, fmt.Errorf("fakeissues: %q is not an issue number", args[0])
	}
	i := s.Issue(n)
	if i == nil {
		return nil, fmt.Errorf("GraphQL: Could not resolve to an issue or pull request with the number of %d. (repository.issue)", n)
	}
	return i, nil
}

func (p *prog) issueView(s *State, args []string) (int, error) {
	i, err := p.issue(s, args)
	if err != nil {
		return 1, err
	}
	return 0, p.print(p.gh(*i))
}

// issueEdit adds and removes labels as gh does: a label the repository lacks cannot be added, and removing
// one the repository lacks fails with "'<label>' not found".
func (p *prog) issueEdit(s *State, args []string, login string) (int, error) {
	i, err := p.issue(s, args)
	if err != nil {
		return 1, err
	}
	add, remove := flagValues(args, "--add-label"), flagValues(args, "--remove-label")
	for _, l := range append(append([]string{}, add...), remove...) {
		if !s.HasLabel(l) {
			return 1, fmt.Errorf("'%s' not found", l)
		}
	}
	for _, l := range add {
		if !i.Has(l) {
			s.AddLabel(i, l, login)
			s.Changes = append(s.Changes, Change{Op: "add_label", Number: i.Number, Label: l, Actor: login})
		}
	}
	for _, l := range remove {
		if i.Has(l) {
			s.RemoveLabel(i, l, login)
			s.Changes = append(s.Changes, Change{Op: "remove_label", Number: i.Number, Label: l, Actor: login})
		}
	}
	_, err = fmt.Fprintf(p.stdout, "https://github.com/%s/issues/%d\n", p.nameWithOwner(), i.Number)
	return 0, err
}

func (p *prog) issueComment(s *State, args []string, login string) (int, error) {
	i, err := p.issue(s, args)
	if err != nil {
		return 1, err
	}
	body, ok := flagValue(args, "--body")
	if !ok {
		return 1, errors.New("fakeissues: only issue comment <n> --body <text> is known")
	}
	i.AddComment(login, body)
	s.Changes = append(s.Changes, Change{Op: "comment", Number: i.Number, Body: body, Actor: login})
	_, err = fmt.Fprintf(p.stdout, "https://github.com/%s/issues/%d#issuecomment-%d\n", p.nameWithOwner(), i.Number, i.Comments[len(i.Comments)-1].ID)
	return 0, err
}

func (p *prog) issueCreate(s *State, args []string, login string) (int, error) {
	title, _ := flagValue(args, "--title")
	body, _ := flagValue(args, "--body")
	labels := flagValues(args, "--label")
	if title == "" {
		return 1, errors.New("fakeissues: issue create needs --title")
	}
	for _, l := range labels {
		if !s.HasLabel(l) {
			return 1, fmt.Errorf("could not add label: '%s' not found", l)
		}
	}
	n := s.Open(p.dir, title, body, login, login, labels...)
	s.Changes = append(s.Changes, Change{Op: "create", Number: n, Body: title, Actor: login})
	_, err := fmt.Fprintf(p.stdout, "Creating issue in %s\n\nhttps://github.com/%s/issues/%d\n", p.nameWithOwner(), p.nameWithOwner(), n)
	return 0, err
}

func (p *prog) labelCreate(s *State, args []string) (int, error) {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return 1, errors.New("fakeissues: label create needs a name")
	}
	if s.HasLabel(args[0]) {
		return 1, fmt.Errorf("label with name %q already exists; use `--force` to update its color and description", args[0])
	}
	s.Labels = append(s.Labels, args[0])
	s.Changes = append(s.Changes, Change{Op: "label_create", Label: args[0]})
	return 0, nil
}

// api answers the comments and events of an issue.
func (p *prog) api(s *State, args []string) (int, error) {
	var endpoint string
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			endpoint = a
		}
	}
	if m := issueEventsPath.FindStringSubmatch(endpoint); m != nil {
		n, _ := strconv.Atoi(m[1])
		type ev struct {
			Event     string             `json:"event"`
			Actor     map[string]string  `json:"actor"`
			Label     *map[string]string `json:"label,omitempty"`
			CreatedAt time.Time          `json:"created_at"`
		}
		out := []ev{}
		for _, e := range s.Issue(n).Events {
			x := ev{Event: e.Event, Actor: map[string]string{"login": e.Actor, "type": "User"}, CreatedAt: e.At}
			if e.Label != "" {
				x.Label = &map[string]string{"name": e.Label}
			}
			out = append(out, x)
		}
		return 0, p.print(out)
	}
	m := issueCommentsPath.FindStringSubmatch(endpoint)
	n, _ := strconv.Atoi(m[1])
	type cm struct {
		ID        int64             `json:"id"`
		User      map[string]string `json:"user"`
		Body      string            `json:"body"`
		CreatedAt time.Time         `json:"created_at"`
	}
	out := []cm{}
	for _, c := range s.Issue(n).Comments {
		typ := "User"
		if c.Bot {
			typ = "Bot"
		}
		out = append(out, cm{c.ID, map[string]string{"login": c.Author, "type": typ}, c.Body, c.At})
	}
	return 0, p.print(out)
}

// fakePR is the part of cmd/fakegh's pr-<n>.json this program writes and reads.
type fakePR struct {
	Number    int              `json:"number"`
	Title     string           `json:"title"`
	Body      string           `json:"body,omitempty"`
	Author    string           `json:"author"`
	Head      string           `json:"head"`
	Base      string           `json:"base"`
	Mergeable string           `json:"mergeable,omitempty"`
	State     string           `json:"state,omitempty"`
	PushedAt  time.Time        `json:"pushed_at"`
	Checks    []map[string]any `json:"checks,omitempty"`
}

// prCreate opens a pull request as pr-<n>.json, with one passing check, and prints its URL.
func (p *prog) prCreate(s *State, args []string, login string) (int, error) {
	base, _ := flagValue(args, "--base")
	head, _ := flagValue(args, "--head")
	title, _ := flagValue(args, "--title")
	body, _ := flagValue(args, "--body")
	if file, ok := flagValue(args, "--body-file"); ok {
		b, err := os.ReadFile(file)
		if err != nil {
			return 1, err
		}
		body = string(b)
	}
	if base == "" || head == "" || title == "" {
		return 1, errors.New("fakeissues: pr create needs --base, --head and --title")
	}
	unlock, err := flock(filepath.Join(p.dir, ".lock")) // cmd/fakegh's lock: it reads the pr files under it
	if err != nil {
		return 2, err
	}
	defer unlock()
	n := s.nextNumber(p.dir)
	pr := fakePR{Number: n, Title: title, Body: body, Author: login, Head: head, Base: base, Mergeable: "MERGEABLE",
		State: "open", PushedAt: time.Now().UTC(), Checks: []map[string]any{{"name": "test", "state": "pass"}}}
	b, err := json.MarshalIndent(pr, "", "  ")
	if err != nil {
		return 2, err
	}
	if err := os.WriteFile(filepath.Join(p.dir, fmt.Sprintf("pr-%d.json", n)), b, 0o644); err != nil {
		return 2, err
	}
	s.Changes = append(s.Changes, Change{Op: "pr_create", Number: n, Body: title, Actor: login})
	_, err = fmt.Fprintf(p.stdout, "https://github.com/%s/pull/%d\n", p.nameWithOwner(), n)
	return 0, err
}

func (p *prog) readPR(n int) (fakePR, error) {
	var pr fakePR
	err := p.readJSON(fmt.Sprintf("pr-%d.json", n), &pr)
	return pr, err
}

// prDiff answers `pr view <n> --json additions,deletions,files` from the bare repository: the lines and files
// of the diff from the merge base of base and head to head.
func (p *prog) prDiff(args []string) (int, error) {
	if len(args) == 0 {
		return 1, errors.New("fakeissues: pr view needs a number")
	}
	n, err := strconv.Atoi(strings.TrimPrefix(args[0], "#"))
	if err != nil {
		return 1, err
	}
	pr, err := p.readPR(n)
	if err != nil {
		return 1, fmt.Errorf("GraphQL: Could not resolve to a PullRequest with the number of %d. (repository.pullRequest)", n)
	}
	remote := os.Getenv(RemoteEnv)
	out, err := exec.Command("git", "--git-dir", remote, "diff", "--numstat", "refs/heads/"+pr.Base+"...refs/heads/"+pr.Head).Output()
	if err != nil {
		return 1, fmt.Errorf("fakeissues: git diff of #%d: %v", n, err)
	}
	adds, dels := 0, 0
	files := []map[string]any{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.SplitN(line, "\t", 3)
		if len(f) != 3 {
			continue
		}
		a, _ := strconv.Atoi(f[0])
		d, _ := strconv.Atoi(f[1])
		adds, dels = adds+a, dels+d
		files = append(files, map[string]any{"path": f[2], "additions": a, "deletions": d})
	}
	sort.Slice(files, func(i, j int) bool { return files[i]["path"].(string) < files[j]["path"].(string) })
	return 0, p.print(map[string]any{"additions": adds, "deletions": dels, "files": files})
}

var closes = regexp.MustCompile(`(?i)\b(?:close[sd]?|fix(?:e[sd])?|resolve[sd]?) #(\d+)\b`)

// merge hands the merge to cmd/fakegh and then closes the issues the pull request's body names, as GitHub
// does for a merge into the default branch.
func (p *prog) merge(args []string) int {
	code := p.real(args)
	if code != 0 || len(args) < 3 {
		return code
	}
	n, err := strconv.Atoi(strings.TrimPrefix(args[2], "#"))
	if err != nil {
		return code
	}
	pr, err := p.readPR(n)
	if err != nil || pr.State != "merged" {
		return code
	}
	login, _ := p.login()
	_ = Update(p.dir, func(s *State) error {
		for _, m := range closes.FindAllStringSubmatch(pr.Body, -1) {
			k, _ := strconv.Atoi(m[1])
			if i := s.Issue(k); i != nil && i.State == "open" {
				i.Close(login)
				s.Changes = append(s.Changes, Change{Op: "close", Number: k, Actor: login})
			}
		}
		return nil
	})
	return code
}
