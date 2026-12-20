package flow

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// The files of a flow's folder (SPEC F1).
const (
	metaFile   = "flow.json"
	eventsFile = "events.jsonl"
)

// metaJSON is flow.json.
type metaJSON struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Project string    `json:"project"`
	Repo    string    `json:"repo"`
	Plans   []string  `json:"plans"`
	Target  string    `json:"target"`
	Branch  bool      `json:"branch"`
	Default string    `json:"default,omitempty"`
	Created time.Time `json:"created"`
}

// Dir is the folder of a flow: Home/flows/<project>/<id>.
func (s Store) Dir(project, id string) string {
	return filepath.Join(s.Home, "flows", project, id)
}

// checkName refuses a project or flow id that is not one plain path element.
func checkName(what, v string) error {
	if v == "" || v == "." || v == ".." || strings.ContainsAny(v, `/\`) {
		return fmt.Errorf("flow: bad %s %q", what, v)
	}
	return nil
}

func checkRef(project, id string) error {
	if err := checkName("project", project); err != nil {
		return err
	}
	return checkName("flow id", id)
}

// Create stores a new flow: its folder with flow.json, and a flow.created event at m.Created. It refuses a
// flow that is already there.
func (s Store) Create(m Meta) error {
	if err := checkRef(m.Project, m.ID); err != nil {
		return err
	}
	if len(m.Plans) == 0 {
		return errors.New("flow: no plan")
	}
	dir := s.Dir(m.Project, m.ID)
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return fmt.Errorf("create the flow folder: %w", err)
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("flow %s already exists", m.ID)
		}
		return fmt.Errorf("create the flow folder: %w", err)
	}
	b, err := json.MarshalIndent(metaJSON{
		ID: m.ID, Name: m.Name, Project: m.Project, Repo: m.Repo, Plans: m.Plans,
		Target: m.Target, Branch: m.Branch, Default: m.Default, Created: m.Created,
	}, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, metaFile+".tmp")
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", metaFile, err)
	}
	if err := os.Rename(tmp, filepath.Join(dir, metaFile)); err != nil {
		return fmt.Errorf("write %s: %w", metaFile, err)
	}
	return s.Append(m.Project, m.ID, Event{Type: EventCreated, Time: m.Created})
}

// Append adds one event to the flow's events.jsonl, one writer at a time (an exclusive lock on the file). An
// event without a time gets the time now. A torn last line left by a writer that died is closed off first, so
// the new event is a line of its own.
func (s Store) Append(project, id string, e Event) error {
	if err := checkRef(project, id); err != nil {
		return err
	}
	dir := s.Dir(project, id)
	if _, err := os.Stat(filepath.Join(dir, metaFile)); err != nil {
		return fmt.Errorf("flow %s: %w", id, err)
	}
	if e.Time.IsZero() {
		e.Time = time.Now().UTC()
	}
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	f, err := os.OpenFile(filepath.Join(dir, eventsFile), os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("append to the flow's events: %w", err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("lock the flow's events: %w", err)
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN) //nolint:errcheck
	if fi, err := f.Stat(); err == nil && fi.Size() > 0 {
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, fi.Size()-1); err == nil && last[0] != '\n' {
			line = append([]byte{'\n'}, line...)
		}
	}
	if _, err := f.Write(line); err != nil {
		return fmt.Errorf("append to the flow's events: %w", err)
	}
	return nil
}

// load reads a flow's Meta and its events. A line that does not decode (a torn last line) is passed over.
func (s Store) load(project, id string) (Meta, []Event, error) {
	if err := checkRef(project, id); err != nil {
		return Meta{}, nil, err
	}
	dir := s.Dir(project, id)
	b, err := os.ReadFile(filepath.Join(dir, metaFile))
	if err != nil {
		return Meta{}, nil, fmt.Errorf("flow %s: %w", id, err)
	}
	var mj metaJSON
	if err := json.Unmarshal(b, &mj); err != nil {
		return Meta{}, nil, fmt.Errorf("flow %s: read %s: %w", id, metaFile, err)
	}
	m := Meta{
		ID: mj.ID, Name: mj.Name, Project: mj.Project, Repo: mj.Repo, Plans: mj.Plans,
		Target: mj.Target, Branch: mj.Branch, Default: mj.Default, Created: mj.Created,
	}
	raw, err := os.ReadFile(filepath.Join(dir, eventsFile))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Meta{}, nil, fmt.Errorf("flow %s: %w", id, err)
	}
	var events []Event
	for _, l := range bytes.Split(raw, []byte{'\n'}) {
		if len(bytes.TrimSpace(l)) == 0 {
			continue
		}
		var e Event
		if json.Unmarshal(l, &e) != nil || e.Type == "" {
			continue
		}
		events = append(events, e)
	}
	return m, events, nil
}

// Open is a flow's state: the fold of events.jsonl over flow.json.
func (s Store) Open(project, id string) (State, error) {
	m, events, err := s.load(project, id)
	if err != nil {
		return State{}, err
	}
	return Fold(m, events), nil
}

// refs are the project and id of every stored flow.
func (s Store) refs() ([][2]string, error) {
	root := filepath.Join(s.Home, "flows")
	projects, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the flows: %w", err)
	}
	var out [][2]string
	for _, p := range projects {
		if !p.IsDir() {
			continue
		}
		ids, err := os.ReadDir(filepath.Join(root, p.Name()))
		if err != nil {
			return nil, fmt.Errorf("read the flows: %w", err)
		}
		for _, f := range ids {
			if f.IsDir() {
				out = append(out, [2]string{p.Name(), f.Name()})
			}
		}
	}
	return out, nil
}

// sameRepo reports whether two repository paths name the same folder.
func sameRepo(a, b string) bool { return filepath.Clean(a) == filepath.Clean(b) }

// List is the flows of repo, newest first; with repo "" those of every repository. A folder without a
// readable flow.json is passed over.
func (s Store) List(repo string) ([]State, error) {
	refs, err := s.refs()
	if err != nil {
		return nil, err
	}
	var out []State
	for _, r := range refs {
		st, err := s.Open(r[0], r[1])
		if err != nil {
			continue
		}
		if repo != "" && !sameRepo(st.Repo, repo) {
			continue
		}
		out = append(out, st)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].Created.Equal(out[j].Created) {
			return out[i].Created.After(out[j].Created)
		}
		return out[i].ID > out[j].ID
	})
	return out, nil
}

// Find is the project of the flow id; an error wrapping fs.ErrNotExist when there is none.
func (s Store) Find(id string) (string, error) {
	if err := checkName("flow id", id); err != nil {
		return "", err
	}
	refs, err := s.refs()
	if err != nil {
		return "", err
	}
	for _, r := range refs {
		if r[1] != id {
			continue
		}
		if _, err := os.Stat(filepath.Join(s.Dir(r[0], r[1]), metaFile)); err == nil {
			return r[0], nil
		}
	}
	return "", fmt.Errorf("no flow %s: %w", id, fs.ErrNotExist)
}

// Questions are the open flow questions of repo ("" every repository): one blocking question of kind flow per
// plan stuck after its land (SPEC F4). A plan stuck because its run stopped has none.
func (s Store) Questions(repo string) ([]core.Question, error) {
	flows, err := s.List(repo)
	if err != nil {
		return nil, err
	}
	var out []core.Question
	for _, st := range flows {
		var events []Event
		for _, p := range st.Plans {
			if p.State != PlanStuck || p.Question == "" {
				continue
			}
			if events == nil {
				if _, events, err = s.load(st.Project, st.ID); err != nil {
					return nil, err
				}
			}
			out = append(out, core.Question{
				ID:       p.Question,
				Kind:     core.QuestionFlow,
				Blocking: true,
				Project:  st.Project,
				Repo:     st.Repo,
				Run:      p.Land,
				Text:     questionText(st, p),
				Default:  "retry",
				Asked:    stuckAt(events, p.Name),
			})
		}
	}
	return out, nil
}

// questionText says the plan, the pull request, the land's reason and its to-do (SPEC F4).
func questionText(st State, p PlanState) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Flow %s: the plan %s is stuck after its land", st.Name, p.Name)
	switch {
	case p.PRURL != "":
		fmt.Fprintf(&b, " of %s", p.PRURL)
	case p.PR != 0:
		fmt.Fprintf(&b, " of #%d", p.PR)
	}
	if p.Reason != "" {
		b.WriteString(": " + p.Reason)
	}
	b.WriteString(".")
	if p.Todo != "" {
		b.WriteString(" " + p.Todo)
	}
	b.WriteString(" Answer skip to leave its pull request open and go on without it, or retry to land it again;" +
		" any other answer lands it again with your words as a note for the fix session.")
	return b.String()
}

// stuckAt is the time of the plan's last plan.stuck event.
func stuckAt(events []Event, plan string) time.Time {
	var t time.Time
	for _, e := range events {
		if e.Type == EventStuck && e.Plan == plan {
			t = e.Time
		}
	}
	return t
}

// Answer answers the flow question of a plan: it appends plan.answered, which the supervisor acts on (SPEC
// F4). Refused when the plan is not stuck with an open flow question, or when the note the answer gives (NoteOf)
// is longer than NoteLimit.
func (s Store) Answer(project, id, plan, text, verdict, by string) error {
	st, err := s.Open(project, id)
	if err != nil {
		return err
	}
	var p *PlanState
	for i := range st.Plans {
		if st.Plans[i].Name == plan {
			p = &st.Plans[i]
		}
	}
	switch {
	case p == nil:
		return fmt.Errorf("flow %s has no plan %s", id, plan)
	case p.State != PlanStuck:
		return fmt.Errorf("the plan %s of flow %s is %s, not stuck: nothing to answer", plan, id, p.State)
	case p.Question == "":
		return fmt.Errorf("the plan %s of flow %s is stuck because its run stopped: answer the run's question", plan, id)
	}
	if n := utf8.RuneCountInString(NoteOf(text, verdict)); n > NoteLimit {
		return fmt.Errorf("the answer is a note for the fix session of %d characters; a note has at most %d", n, NoteLimit)
	}
	data, err := json.Marshal(eventData{Text: text, Verdict: verdict, By: by})
	if err != nil {
		return err
	}
	return s.Append(project, id, Event{Type: EventAnswered, Plan: plan, Data: data})
}

// Lanes are the lanes of the flow id as its supervisor sees them: what each plan waits for and why, from
// flow.created and every plan.added (SPEC G2), with the display lanes. A plan whose reasons do not match its
// dependencies one for one has none in Why.
func (s Store) Lanes(project, id string) (Lanes, error) {
	f, _, err := load(s, project, id)
	if err != nil {
		return Lanes{}, err
	}
	view := &supervisor{f: f}
	deps := map[string][]string{}
	why := map[string][]string{}
	for _, n := range f.meta.Plans {
		deps[n] = view.depsOf(n)
		if w, ok := f.why[n]; ok && len(w) == len(deps[n]) {
			why[n] = w
		}
	}
	return Lanes{Deps: deps, Why: why, Lanes: lanesOf(f.meta.Plans, deps)}, nil
}
