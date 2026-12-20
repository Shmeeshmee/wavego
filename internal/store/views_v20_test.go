package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

func openViews(t *testing.T) (*Store, core.Query) {
	t.Helper()
	st, err := OpenWith(t.TempDir(), Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st, st.Query()
}

// TestViewsSaveListReplaceRemove: a view is saved, listed by name, replaced by name and removed.
func TestViewsSaveListReplaceRemove(t *testing.T) {
	st, q := openViews(t)
	if vs, err := q.Views(); err != nil || len(vs) != 0 {
		t.Fatalf("no file: %v %v", vs, err)
	}
	mine := core.View{Name: " mine ", Query: "project:example-app", Range: "7d", Bucket: "day"}
	if err := q.SaveView(mine); err != nil {
		t.Fatal(err)
	}
	if err := q.SaveView(core.View{Name: "Alpha", From: "2026-12-01", To: "2026-12-07"}); err != nil {
		t.Fatal(err)
	}
	vs, err := q.Views()
	if err != nil || len(vs) != 2 || vs[0].Name != "Alpha" || vs[1] != (core.View{Name: "mine", Query: "project:example-app", Range: "7d", Bucket: "day"}) {
		t.Fatalf("listed: %+v %v", vs, err)
	}
	if err := q.SaveView(core.View{Name: "mine", Query: "project:other-app", Range: "30d"}); err != nil {
		t.Fatal(err)
	}
	vs, _ = q.Views()
	if len(vs) != 2 || vs[1].Query != "project:other-app" || vs[1].Range != "30d" || vs[1].Bucket != "" {
		t.Fatalf("replaced: %+v", vs)
	}
	b, err := os.ReadFile(filepath.Join(st.Home(), "views.json"))
	if err != nil || !strings.Contains(string(b), `"name": "mine"`) {
		t.Fatalf("views.json: %s %v", b, err)
	}
	if err := q.RemoveView("mine"); err != nil {
		t.Fatal(err)
	}
	if vs, _ = q.Views(); len(vs) != 1 || vs[0].Name != "Alpha" {
		t.Fatalf("after remove: %+v", vs)
	}
	if err := q.RemoveView("mine"); err == nil || !strings.Contains(err.Error(), "no saved view") {
		t.Fatalf("removing a missing view: %v", err)
	}
	if _, err := os.Stat(filepath.Join(st.Home(), "views.json.tmp")); !os.IsNotExist(err) {
		t.Errorf("a temporary file is left: %v", err)
	}
}

// TestViewsLimit: the 51st view is refused; replacing one of the 50 is not.
func TestViewsLimit(t *testing.T) {
	_, q := openViews(t)
	for i := 1; i <= core.MaxViews; i++ {
		if err := q.SaveView(core.View{Name: fmt.Sprintf("view %02d", i)}); err != nil {
			t.Fatal(i, err)
		}
	}
	err := q.SaveView(core.View{Name: "one more"})
	if err == nil || !strings.Contains(err.Error(), "50 saved views") {
		t.Fatalf("the 51st: %v", err)
	}
	if err := q.SaveView(core.View{Name: "view 07", Query: "status:stopped"}); err != nil {
		t.Fatalf("replacing at the limit: %v", err)
	}
	if vs, _ := q.Views(); len(vs) != core.MaxViews {
		t.Fatalf("%d views", len(vs))
	}
}

// TestViewsBadName: an empty, too long or control-character name is refused, as is an unknown bucket.
func TestViewsBadName(t *testing.T) {
	_, q := openViews(t)
	for name, want := range map[string]string{
		"":                      "needs a name",
		"   ":                   "needs a name",
		strings.Repeat("é", 41): "at most 40 characters",
		"two\nlines":            "control character",
		"tab\there":             "control character",
		strings.Repeat("x", 40): "",
		strings.Repeat("é", 40): "",
	} {
		err := q.SaveView(core.View{Name: name})
		if want == "" {
			if err != nil {
				t.Errorf("%q: %v", name, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", name, err, want)
		}
	}
	if err := q.SaveView(core.View{Name: "x", Bucket: "month"}); err == nil || !strings.Contains(err.Error(), "hour, day or week") {
		t.Errorf("bucket: %v", err)
	}
	if err := q.SaveView(core.View{Name: "x", Query: strings.Repeat("a", 3000)}); err == nil {
		t.Error("a filter of 3000 bytes was kept")
	}
}

// TestViewsTwoWriters: writers at once, through two stores on the same home, leave a valid file with every
// view.
func TestViewsTwoWriters(t *testing.T) {
	home := t.TempDir()
	var qs []core.Query
	for i := 0; i < 2; i++ {
		st, err := OpenWith(home, Options{NoSync: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		qs = append(qs, st.Query())
	}
	var wg sync.WaitGroup
	errs := make(chan error, 40)
	for w := 0; w < 2; w++ {
		for i := 0; i < 20; i++ {
			wg.Add(1)
			go func(w, i int) {
				defer wg.Done()
				errs <- qs[w].SaveView(core.View{Name: fmt.Sprintf("w%d-%02d", w, i), Query: "project:example-app"})
			}(w, i)
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(filepath.Join(home, "views.json"))
	if err != nil {
		t.Fatal(err)
	}
	var list []map[string]string
	if err := json.Unmarshal(b, &list); err != nil {
		t.Fatalf("views.json is not valid: %v\n%s", err, b)
	}
	if len(list) != 40 {
		t.Fatalf("%d views kept, want 40", len(list))
	}
}

// TestViewsBadFile: a views.json that does not decode is an error and is left as it was.
func TestViewsBadFile(t *testing.T) {
	st, q := openViews(t)
	path := filepath.Join(st.Home(), "views.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Views(); err == nil || !strings.Contains(err.Error(), "does not decode") {
		t.Fatalf("list: %v", err)
	}
	if err := q.SaveView(core.View{Name: "mine"}); err == nil {
		t.Fatal("saved over a broken file")
	}
	if b, _ := os.ReadFile(path); string(b) != "{not json" {
		t.Fatalf("the file changed: %s", b)
	}
}
