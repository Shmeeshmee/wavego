package tickets

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// TestStoreRoundTrip: Save, Load and List give back what was saved, sorted by number, in
// <home>/projects/<project>/tickets/<n>.json.
func TestStoreRoundTrip(t *testing.T) {
	home := t.TempDir()
	if got, err := List(home, "app"); err != nil || len(got) != 0 {
		t.Fatalf("empty List %v %v", got, err)
	}
	if _, found, err := Load(home, "app", 1); found || err != nil {
		t.Fatalf("Load missing %v %v", found, err)
	}
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	a := core.Ticket{Repo: "/r", Number: 12, Title: "b", State: core.TicketReview, Questions: []string{"q"}, AskedAt: at,
		Files: []string{"x.go"}, PR: 40, CostUSD: 1.5, Commented: core.TicketReview, Updated: at}
	b := core.Ticket{Repo: "/r", Number: 3, Title: "a", State: core.TicketPicked, LabeledBy: "owner", Merge: true, Updated: at}
	for _, tk := range []core.Ticket{a, b} {
		if err := Save(home, "app", tk); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(home, "projects", "app", "tickets", "12.json")); err != nil {
		t.Fatal(err)
	}
	got, found, err := Load(home, "app", 12)
	if err != nil || !found || !reflect.DeepEqual(got, a) {
		t.Fatalf("Load %+v %v %v", got, found, err)
	}
	all, err := List(home, "app")
	if err != nil || len(all) != 2 || all[0].Number != 3 || all[1].Number != 12 || !reflect.DeepEqual(all[0], b) {
		t.Fatalf("List %+v %v", all, err)
	}
	if err := Save(home, "app", core.Ticket{}); err == nil {
		t.Error("saved number 0")
	}
	if err := Save(home, "../x", b); err == nil {
		t.Error("saved under a bad project")
	}
}

// TestStoreAtomic: a crash between the write and the rename leaves the old file, and List skips the
// temporary file such a crash can leave.
func TestStoreAtomic(t *testing.T) {
	home := t.TempDir()
	old := core.Ticket{Number: 5, State: core.TicketPicked}
	if err := Save(home, "app", old); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rename = os.Rename })
	rename = func(string, string) error { return errors.New("crash") }
	if err := Save(home, "app", core.Ticket{Number: 5, State: core.TicketMerged}); err == nil {
		t.Fatal("the save did not fail")
	}
	got, _, err := Load(home, "app", 5)
	if err != nil || got.State != core.TicketPicked {
		t.Fatalf("after the crash: %+v %v", got, err)
	}
	// A crash leaves its temporary file behind; List and Load read past it.
	if err := os.WriteFile(filepath.Join(Dir(home, "app"), ".5-123.tmp"), []byte("{half"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(Dir(home, "app"), "notes.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	all, err := List(home, "app")
	if err != nil || len(all) != 1 || all[0].State != core.TicketPicked {
		t.Fatalf("List %+v %v", all, err)
	}
	rename = os.Rename
	if err := Save(home, "app", core.Ticket{Number: 5, State: core.TicketMerged}); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := Load(home, "app", 5); got.State != core.TicketMerged {
		t.Errorf("after a good save: %+v", got)
	}
}
