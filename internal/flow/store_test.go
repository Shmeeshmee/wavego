package flow

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

func testStore(t *testing.T) Store {
	t.Helper()
	home := t.TempDir()
	t.Setenv("WAVEGO_HOME", home)
	return Store{Home: home}
}

func mustCreate(t *testing.T, s Store, m Meta) {
	t.Helper()
	if err := s.Create(m); err != nil {
		t.Fatal(err)
	}
}

func mustAppend(t *testing.T, s Store, m Meta, e Event) {
	t.Helper()
	if err := s.Append(m.Project, m.ID, e); err != nil {
		t.Fatal(err)
	}
}

func TestCreateOpen(t *testing.T) {
	s := testStore(t)
	m := testMeta()
	m.Branch, m.Target = true, "flow/x"
	mustCreate(t, s, m)
	if s.Dir("proj", m.ID) != filepath.Join(s.Home, "flows", "proj", m.ID) {
		t.Fatalf("dir %s", s.Dir("proj", m.ID))
	}
	b, err := os.ReadFile(filepath.Join(s.Dir("proj", m.ID), "flow.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{`"repo": "/src/proj"`, `"plans"`, `"target": "flow/x"`, `"branch": true`, `"created"`} {
		if !strings.Contains(string(b), k) {
			t.Errorf("flow.json lacks %s:\n%s", k, b)
		}
	}
	st, err := s.Open("proj", m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if st.Name != m.Name || st.Repo != m.Repo || !st.Branch || st.Target != "flow/x" || !st.Created.Equal(t0) ||
		st.Status != FlowRunning || len(st.Plans) != 2 {
		t.Fatalf("state %+v", st)
	}
	if err := s.Create(m); err == nil {
		t.Fatal("a second create of the same flow was not refused")
	}
	if err := s.Create(Meta{ID: "../x", Project: "proj", Plans: []string{"a"}}); err == nil {
		t.Fatal("a bad id was not refused")
	}
	if err := s.Append("proj", "flow-none", Event{Type: EventStopping}); err == nil {
		t.Fatal("append to a missing flow was not refused")
	}
	if _, err := s.Open("proj", "flow-none"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("open missing: %v", err)
	}
}

func TestAppendFoldsAndFillsTime(t *testing.T) {
	s := testStore(t)
	m := testMeta()
	mustCreate(t, s, m)
	mustAppend(t, s, m, ev(EventStarted, "a", eventData{Run: "wgo-1"}))
	mustAppend(t, s, m, Event{Type: EventStopping})
	st, err := s.Open("proj", m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != FlowStopping || planOf(t, st, "a").State != PlanRunning {
		t.Fatalf("state %+v", st)
	}
	_, events, _ := s.load("proj", m.ID)
	if n := len(events); n != 3 || events[2].Time.IsZero() {
		t.Fatalf("events %+v", events)
	}
}

func TestTornLastLineIgnored(t *testing.T) {
	s := testStore(t)
	m := testMeta()
	mustCreate(t, s, m)
	mustAppend(t, s, m, ev(EventStarted, "a", eventData{Run: "wgo-1"}))
	path := filepath.Join(s.Dir("proj", m.ID), "events.jsonl")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(`{"type":"plan.merged","plan":"a","ti`) // a writer died mid-line
	f.Close()
	st, err := s.Open("proj", m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if p := planOf(t, st, "a"); p.State != PlanRunning {
		t.Fatalf("torn line was folded: %+v", p)
	}
	// The next append is a line of its own, after the torn one.
	mustAppend(t, s, m, ev(EventStarted, "b", eventData{Run: "wgo-2"}))
	st, _ = s.Open("proj", m.ID)
	if p := planOf(t, st, "b"); p.State != PlanRunning || p.Run != "wgo-2" {
		t.Fatalf("append after a torn line lost: %+v", p)
	}
	if p := planOf(t, st, "a"); p.State != PlanRunning {
		t.Fatalf("torn line was folded: %+v", p)
	}
}

func TestConcurrentAppendersAllKept(t *testing.T) {
	s := testStore(t)
	m := testMeta()
	mustCreate(t, s, m)
	big := strings.Repeat("x", 8000) // longer than one small write
	const n = 50
	var wg sync.WaitGroup
	for w := 0; w < 2; w++ {
		w := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < n; i++ {
				d, _ := json.Marshal(eventData{Reason: big, PID: w*1000 + i})
				if err := s.Append(m.Project, m.ID, Event{Type: "test.note", Data: d}); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	_, events, err := s.load("proj", m.ID)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[int]bool{}
	for _, e := range events {
		if e.Type != "test.note" {
			continue
		}
		var d eventData
		if err := json.Unmarshal(e.Data, &d); err != nil || d.Reason != big {
			t.Fatalf("a line was mixed: %v", err)
		}
		seen[d.PID] = true
	}
	if len(seen) != 2*n {
		t.Fatalf("kept %d of %d events", len(seen), 2*n)
	}
}

func TestListFind(t *testing.T) {
	s := testStore(t)
	old := testMeta()
	newer := testMeta()
	newer.ID, newer.Created = "flow-20261220-110000", t0.Add(time.Hour)
	other := testMeta()
	other.ID, other.Project, other.Repo, other.Created = "flow-20261220-120000", "other", "/src/other", t0.Add(2*time.Hour)
	for _, m := range []Meta{old, newer, other} {
		mustCreate(t, s, m)
	}
	os.MkdirAll(filepath.Join(s.Home, "flows", "proj", "junk"), 0o755) // no flow.json: passed over

	all, err := s.List("")
	if err != nil {
		t.Fatal(err)
	}
	if ids(all) != "flow-20261220-120000 flow-20261220-110000 flow-20261220-100000" {
		t.Fatalf("list all: %s", ids(all))
	}
	mine, _ := s.List("/src/proj/")
	if ids(mine) != "flow-20261220-110000 flow-20261220-100000" {
		t.Fatalf("list repo: %s", ids(mine))
	}
	if p, err := s.Find("flow-20261220-120000"); err != nil || p != "other" {
		t.Fatalf("find: %q %v", p, err)
	}
	if _, err := s.Find("flow-none"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("find missing: %v", err)
	}
	if _, err := s.Find("junk"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("find a folder without flow.json: %v", err)
	}
	if l, err := (Store{Home: t.TempDir()}).List(""); err != nil || len(l) != 0 {
		t.Fatalf("empty home: %v %v", l, err)
	}
}

func ids(sts []State) string {
	var out []string
	for _, st := range sts {
		out = append(out, st.ID)
	}
	return strings.Join(out, " ")
}

// stuckFlow makes a flow whose plan a is stuck after its land and whose plan b is stuck because its run
// stopped.
func stuckFlow(t *testing.T, s Store) Meta {
	t.Helper()
	m := testMeta()
	mustCreate(t, s, m)
	mustAppend(t, s, m, ev(EventStarted, "a", eventData{Run: "wgo-1"}))
	mustAppend(t, s, m, ev(EventLanding, "a", eventData{Land: "land-1", PR: 7, PRURL: "https://x/pull/7"}))
	stuck := ev(EventStuck, "a", eventData{Cause: StuckLand, Reason: "a /hold on the pull request", Todo: "remove the hold"})
	stuck.Time = t0.Add(5 * time.Minute)
	mustAppend(t, s, m, stuck)
	mustAppend(t, s, m, ev(EventStarted, "b", eventData{Run: "wgo-2"}))
	mustAppend(t, s, m, ev(EventRunEnded, "b", eventData{Status: core.RunStopped, Reason: "budget"}))
	return m
}

func TestQuestions(t *testing.T) {
	s := testStore(t)
	m := stuckFlow(t, s)
	qs, err := s.Questions("")
	if err != nil {
		t.Fatal(err)
	}
	if len(qs) != 1 {
		t.Fatalf("questions %+v", qs)
	}
	q := qs[0]
	if q.ID != "f:"+m.ID+":a" || q.Kind != core.QuestionFlow || !q.Blocking || q.Project != "proj" ||
		q.Repo != "/src/proj" || q.Default != "retry" || q.Run != "land-1" || !q.Asked.Equal(t0.Add(5*time.Minute)) {
		t.Fatalf("question %+v", q)
	}
	for _, want := range []string{"plan a", "https://x/pull/7", "a /hold on the pull request", "remove the hold"} {
		if !strings.Contains(q.Text, want) {
			t.Errorf("text lacks %q: %s", want, q.Text)
		}
	}
	if qs, _ := s.Questions("/src/elsewhere"); len(qs) != 0 {
		t.Fatalf("another repository's questions: %+v", qs)
	}
	if qs, _ := s.Questions("/src/proj"); len(qs) != 1 {
		t.Fatalf("by repository: %+v", qs)
	}
}

func TestQuestionsNoneForStoppedRun(t *testing.T) {
	s := testStore(t)
	m := testMeta()
	mustCreate(t, s, m)
	mustAppend(t, s, m, ev(EventStarted, "a", eventData{Run: "wgo-1"}))
	mustAppend(t, s, m, ev(EventRunEnded, "a", eventData{Status: core.RunStopped}))
	mustAppend(t, s, m, Event{Type: EventStopped})
	if qs, err := s.Questions(""); err != nil || len(qs) != 0 {
		t.Fatalf("questions %+v %v", qs, err)
	}
}

func TestAnswer(t *testing.T) {
	cases := []struct {
		name, text, verdict, want string
	}{
		{"skip", "skip", core.AnswerVerdict, PlanSkipped},
		{"overrule", "", core.OverruleVerdict, PlanSkipped},
		{"anything else retries", "fixed it", core.AnswerVerdict, PlanLanding},
		{"confirm retries", "", core.ConfirmVerdict, PlanLanding},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := testStore(t)
			m := stuckFlow(t, s)
			if err := s.Answer("proj", m.ID, "a", c.text, c.verdict, core.AnsweredByCLI); err != nil {
				t.Fatal(err)
			}
			st, _ := s.Open("proj", m.ID)
			p := planOf(t, st, "a")
			if p.State != c.want || p.Question != "" || p.PR != 7 {
				t.Fatalf("plan %+v", p)
			}
			_, events, _ := s.load("proj", m.ID)
			last := events[len(events)-1]
			var d eventData
			json.Unmarshal(last.Data, &d)
			if last.Type != EventAnswered || last.Plan != "a" || d.Text != c.text || d.Verdict != c.verdict || d.By != "cli" {
				t.Fatalf("event %+v %+v", last, d)
			}
			if qs, _ := s.Questions(""); len(qs) != 0 {
				t.Fatalf("the question did not close: %+v", qs)
			}
			// Answered once: a second answer is refused.
			if err := s.Answer("proj", m.ID, "a", "skip", "", "cli"); err == nil {
				t.Fatal("a second answer was not refused")
			}
		})
	}
}

func TestAnswerRefused(t *testing.T) {
	s := testStore(t)
	m := stuckFlow(t, s)
	mustAppend(t, s, m, Event{Type: EventStarted}) // no plan: passed over
	for _, c := range []struct{ plan, want string }{
		{"b", "run stopped"}, // stuck by its run: the run's question stands for it
		{"zzz", "no plan"},
	} {
		err := s.Answer("proj", m.ID, c.plan, "skip", "", "cli")
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("answer %s: %v", c.plan, err)
		}
	}
	m2 := testMeta()
	m2.ID = "flow-20261220-100001"
	mustCreate(t, s, m2)
	mustAppend(t, s, m2, ev(EventStarted, "a", eventData{Run: "wgo-3"}))
	if err := s.Answer("proj", m2.ID, "a", "skip", "", "cli"); err == nil || !strings.Contains(err.Error(), "not stuck") {
		t.Errorf("answer a running plan: %v", err)
	}
	if err := s.Answer("proj", "flow-none", "a", "skip", "", "cli"); err == nil {
		t.Error("answer a missing flow was not refused")
	}
}
