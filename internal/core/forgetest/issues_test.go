package forgetest

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

var t0 = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

// TestIssuesLabels: label events record who put a label on and when; LabeledBy gives the latest "labeled"
// event; AddLabels and CreateIssue create missing labels; RemoveLabel of an absent label is no error.
func TestIssuesLabels(t *testing.T) {
	f := NewIssues("bot")
	f.Now = func() time.Time { return t0.Add(time.Hour) }
	f.Add(core.Issue{Number: 4, Title: "fix", Author: "owner", Comments: []core.IssueComment{{Author: "owner", Body: "hi"}}})
	f.Add(core.Issue{Number: 5, Title: "closed", State: core.IssueClosed, Labels: []string{"wavego"}})
	if _, _, found, err := f.LabeledBy(4, "wavego"); found || err != nil {
		t.Fatalf("labeled before any event: %v %v", found, err)
	}
	f.Label(4, "wavego", "owner", t0)
	f.Unlabel(4, "wavego", "owner", t0.Add(time.Minute))
	f.Label(4, "wavego", "stranger", t0.Add(2*time.Minute))
	who, at, found, err := f.LabeledBy(4, "wavego")
	if err != nil || !found || who != "stranger" || !at.Equal(t0.Add(2*time.Minute)) {
		t.Fatalf("LabeledBy = %q %v %v %v", who, at, found, err)
	}
	if n := len(f.Events); n != 3 || !f.Events[1].Removed {
		t.Fatalf("events %+v", f.Events)
	}
	got, err := f.LabeledIssues("wavego")
	if err != nil || len(got) != 1 || got[0].Number != 4 || got[0].Comments != nil {
		t.Fatalf("LabeledIssues %+v %v", got, err)
	}
	full, _ := f.Issue(4)
	if len(full.Comments) != 1 {
		t.Errorf("Issue comments %+v", full.Comments)
	}
	if err := f.AddLabels(4, "wavego:working", "wavego"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.CreatedLabels, []string{"wavego:working"}) {
		t.Errorf("created %q", f.CreatedLabels)
	}
	who, _, _, _ = f.LabeledBy(4, "wavego:working")
	if who != "bot" || !slices.Equal(f.Labels(4), []string{"wavego", "wavego:working"}) {
		t.Errorf("after AddLabels: %q %q", who, f.Labels(4))
	}
	if err := f.RemoveLabel(4, "absent"); err != nil {
		t.Errorf("RemoveLabel absent: %v", err)
	}
	if err := f.RemoveLabel(4, "wavego:working"); err != nil || slices.Contains(f.Labels(4), "wavego:working") {
		t.Errorf("RemoveLabel: %v %q", err, f.Labels(4))
	}
	if err := f.AddLabels(9, "x"); !errors.Is(err, ErrNoIssue) {
		t.Errorf("AddLabels on no issue: %v", err)
	}
}

// TestIssuesCommentsCreateDiff: comments, created issues, the diff stat, errors and the call log.
func TestIssuesCommentsCreateDiff(t *testing.T) {
	f := NewIssues("bot")
	f.Now = func() time.Time { return t0 }
	f.Add(core.Issue{Number: 2})
	if err := f.CommentIssue(2, "planned"); err != nil {
		t.Fatal(err)
	}
	iss, _ := f.Issue(2)
	if len(iss.Comments) != 1 || iss.Comments[0].Author != "bot" || f.Commented[0] != (IssueComment{2, "planned"}) {
		t.Errorf("comment %+v %+v", iss.Comments, f.Commented)
	}
	c, err := f.CreateIssue("follow-up", "body", []string{"wavego"})
	if err != nil || c.Number != 3 || c.State != core.IssueOpen || !slices.Equal(c.Labels, []string{"wavego"}) || len(f.Created) != 1 {
		t.Fatalf("CreateIssue %+v %v", c, err)
	}
	if who, _, found, _ := f.LabeledBy(3, "wavego"); !found || who != "bot" {
		t.Errorf("created issue label by %q", who)
	}
	if lines, files, err := f.DiffStat(8); lines != 0 || files != nil || err != nil {
		t.Errorf("unset diff %d %q %v", lines, files, err)
	}
	f.SetDiff(8, 120, "a.go", "b.go")
	if lines, files, _ := f.DiffStat(8); lines != 120 || !slices.Equal(files, []string{"a.go", "b.go"}) {
		t.Errorf("diff %d %q", lines, files)
	}
	boom := errors.New("boom")
	f.Errs["CommentIssue 2"] = boom
	if err := f.CommentIssue(2, "x"); !errors.Is(err, boom) {
		t.Errorf("Errs: %v", err)
	}
	if me, _ := f.Me(); me != "bot" {
		t.Errorf("Me %q", me)
	}
	log := f.CallLog()
	if log[0] != "CommentIssue(2, planned)" || log[len(log)-1] != "Me()" {
		t.Errorf("calls %q", log)
	}
}
