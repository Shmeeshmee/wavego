package planstore

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// tree returns every entry under dir, by slash path, with the text of each file and the modification time.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		fi, err := d.Info()
		if err != nil {
			return err
		}
		v := fi.ModTime().Format(time.RFC3339Nano)
		if d.Type().IsRegular() {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			v += " " + string(b)
		}
		out[filepath.ToSlash(rel)] = v
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestRepairHealthyStoreUnchanged: a store with plans, versions before and its lock is left exactly as it was.
func TestRepairHealthyStoreUnchanged(t *testing.T) {
	s := newStore(t)
	mustPut(t, s, "p", planFiles("one"))
	mustPut(t, s, "p", planFiles("two"))
	mustPut(t, s, "q", planFiles("three"))
	if _, _, err := s.Put("other-app", "r", planFiles("four"), nil); err != nil {
		t.Fatal(err)
	}
	before := tree(t, s.home)
	restored, removed, err := s.Repair()
	if err != nil || restored != nil || removed != nil {
		t.Fatalf("restored %v, removed %v, err %v", restored, removed, err)
	}
	if after := tree(t, s.home); !reflect.DeepEqual(before, after) {
		t.Fatalf("the store changed:\nbefore %v\nafter  %v", before, after)
	}
	// An empty home, and one with no store at all, are healthy too.
	if r, m, err := Open(t.TempDir()).Repair(); err != nil || r != nil || m != nil {
		t.Fatalf("empty home: %v %v %v", r, m, err)
	}
}

// TestRepairRestoresPrev: a put cut short after the plan was moved to <name>.prev and before the new one took
// its place leaves only the .prev and the temporary folder; Repair puts the plan back and removes the
// temporary folder, naming both.
func TestRepairRestoresPrev(t *testing.T) {
	s := newStore(t)
	mustPut(t, s, "p", planFiles("one"))
	dir := s.plansDir("example-app")
	if err := os.Rename(filepath.Join(dir, "p"), filepath.Join(dir, "p.prev")); err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(dir, tempPrefix+"p-12345")
	if err := writeFiles(tmp, planFiles("half")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Get("example-app", "p"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("before the repair: %v", err)
	}
	restored, removed, err := s.Repair()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(restored, []string{"example-app/p"}) || !reflect.DeepEqual(removed, []string{"example-app/" + tempPrefix + "p-12345"}) {
		t.Fatalf("restored %v, removed %v", restored, removed)
	}
	src, _, err := s.Get("example-app", "p")
	if err != nil || !sameFiles(readAll(t, src), planFiles("one")) {
		t.Fatalf("the plan is not back: %v", err)
	}
	entries, _ := os.ReadDir(dir)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if !reflect.DeepEqual(names, []string{".lock", "p"}) {
		t.Fatalf("store holds %v", names)
	}
	// Done once, there is nothing left to do.
	if r, m, err := s.Repair(); err != nil || r != nil || m != nil {
		t.Fatalf("second repair: %v %v %v", r, m, err)
	}
}

// TestRepairRemovesTemporary: a put cut short while the new version was written leaves the plan whole and a
// temporary folder; only the temporary folder goes.
func TestRepairRemovesTemporary(t *testing.T) {
	s := newStore(t)
	mustPut(t, s, "p", planFiles("one"))
	mustPut(t, s, "p", planFiles("two"))
	dir := s.plansDir("example-app")
	tmp := filepath.Join(dir, tempPrefix+"p-999")
	if err := writeFiles(tmp, map[string][]byte{"RUN.tsv": []byte("# prefix: half\n")}); err != nil {
		t.Fatal(err)
	}
	restored, removed, err := s.Repair()
	if err != nil || restored != nil || !reflect.DeepEqual(removed, []string{"example-app/" + tempPrefix + "p-999"}) {
		t.Fatalf("restored %v, removed %v, err %v", restored, removed, err)
	}
	if _, err := os.Stat(tmp); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the temporary folder is still there: %v", err)
	}
	src, _, err := s.Get("example-app", "p")
	if err != nil || !sameFiles(readAll(t, src), planFiles("two")) {
		t.Fatalf("the plan changed: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "p.prev", "SPEC.md")); err != nil || string(b) != "spec one\n" {
		t.Fatalf("the version before changed: %q %v", b, err)
	}
}

// TestRemoveLeavesNoLonePrev: Remove takes the version before first, so a removal cut short between its two
// steps leaves the plan and no .prev for Repair to bring back.
func TestRemoveLeavesNoLonePrev(t *testing.T) {
	s := newStore(t)
	mustPut(t, s, "p", planFiles("one"))
	mustPut(t, s, "p", planFiles("two"))
	if err := s.Remove("example-app", "p"); err != nil {
		t.Fatal(err)
	}
	if r, m, err := s.Repair(); err != nil || r != nil || m != nil {
		t.Fatalf("repair after remove: %v %v %v", r, m, err)
	}
	if _, _, err := s.Get("example-app", "p"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a removed plan came back: %v", err)
	}
}

// TestNamesOfTheStoreRefused: a plan cannot be named as the store names its version before or a plan being
// written.
func TestNamesOfTheStoreRefused(t *testing.T) {
	s := newStore(t)
	for name, says := range map[string]string{"x.prev": ".prev", tempPrefix + "x": tempPrefix} {
		if _, _, err := s.Put("example-app", name, planFiles("one"), nil); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(s.home, "projects")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a refused put wrote into the store: %v", err)
	}
}
