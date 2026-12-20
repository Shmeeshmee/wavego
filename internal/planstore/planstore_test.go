package planstore

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

func TestValidName(t *testing.T) {
	for _, ok := range []string{"v1.9", "a", "0", "feat-demo_2", "x.y.z", strings.Repeat("a", 64), "prev", "v1.prevx"} {
		if err := ValidName(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for bad, says := range map[string]string{
		"":                      "needs a name",
		strings.Repeat("a", 65): "at most 64",
		".hidden":               "starts with a dot",
		".":                     "starts with a dot",
		"..":                    "starts with a dot",
		"V1":                    "lowercase",
		"a b":                   "lowercase",
		"a/b":                   "lowercase",
		`a\b`:                   "lowercase",
		"../x":                  "starts with a dot",
		"x/../y":                "lowercase",
		"é":                     "lowercase",
		"v1.prev":               ".prev",
	} {
		err := ValidName(bad)
		if err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%q: want an error saying %q, got %v", bad, says, err)
		}
	}
}

const runTSV = "# prefix: demo\n# batch: 1.1 1.2\n1.1\t\tFirst\n1.2\t\tSecond\n"

// planFiles is a small plan whose every file carries mark.
func planFiles(mark string) map[string][]byte {
	return map[string][]byte{
		"RUN.tsv":                []byte(runTSV + "# " + mark + "\n"),
		"IMPLEMENTATION_PLAN.md": []byte("# Plan " + mark + "\n\n### 1.1 First\n\n### 1.2 Second\n"),
		"SPEC.md":                []byte("spec " + mark + "\n"),
		"notes/1.1.txt":          []byte("note " + mark + "\n"),
		"tickets/1.2.md":         []byte("ticket " + mark + "\n"),
	}
}

func newStore(t *testing.T) *Store {
	t.Helper()
	return Open(t.TempDir())
}

func mustPut(t *testing.T, s *Store, name string, files map[string][]byte) Info {
	t.Helper()
	in, probs, err := s.Put("example-app", name, files, nil)
	if err != nil || len(probs) > 0 {
		t.Fatalf("put %s: %v %v", name, probs, err)
	}
	return in
}

// readAll reads every file of src.
func readAll(t *testing.T, src core.PlanSource) map[string][]byte {
	t.Helper()
	names, err := src.Files()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, n := range names {
		b, err := src.ReadFile(n)
		if err != nil {
			t.Fatal(err)
		}
		out[n] = b
	}
	return out
}

func sameFiles(a, b map[string][]byte) bool {
	if len(a) != len(b) {
		return false
	}
	for n, x := range a {
		if y, ok := b[n]; !ok || !bytes.Equal(x, y) {
			return false
		}
	}
	return true
}

func TestPutGet(t *testing.T) {
	s := newStore(t)
	before := time.Now().Add(-2 * time.Second)
	files := planFiles("one")
	in := mustPut(t, s, "v1.9", files)
	if in.Project != "example-app" || in.Name != "v1.9" || in.Packages != 2 ||
		!reflect.DeepEqual(in.Batches, [][]string{{"1.1", "1.2"}}) || in.PutAt.Before(before) || len(in.Files) != 5 {
		t.Fatalf("info: %+v", in)
	}
	src, got, err := s.Get("example-app", "v1.9")
	if err != nil {
		t.Fatal(err)
	}
	if src.Kind() != core.PlanStore || src.Name() != "v1.9" || !filepath.IsAbs(src.Path()) {
		t.Fatalf("source: %s %s %s", src.Kind(), src.Name(), src.Path())
	}
	if want := filepath.Join(s.home, "projects", "example-app", "plans", "v1.9"); src.Path() != want {
		t.Fatalf("path %s, want %s", src.Path(), want)
	}
	names, _ := src.Files()
	if !sort.StringsAreSorted(names) || len(names) != 5 {
		t.Fatalf("files not sorted: %v", names)
	}
	if !sameFiles(readAll(t, src), files) {
		t.Fatal("files read back differ")
	}
	if _, err := src.ReadFile("INTERFACES.md"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("absent file: %v", err)
	}
	if !got.PutAt.Equal(in.PutAt) || !reflect.DeepEqual(got.Files, in.Files) {
		t.Fatalf("get info %+v, put info %+v", got, in)
	}
	if _, _, err := s.Get("example-app", "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing plan: %v", err)
	}
	if _, _, err := s.Get("other-app", "v1.9"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing project: %v", err)
	}
}

func TestPutKeepsOnePrevious(t *testing.T) {
	s := newStore(t)
	mustPut(t, s, "p", planFiles("one"))
	mustPut(t, s, "p", planFiles("two"))
	mustPut(t, s, "p", planFiles("three"))
	src, _, err := s.Get("example-app", "p")
	if err != nil || !sameFiles(readAll(t, src), planFiles("three")) {
		t.Fatalf("current is not the last put: %v", err)
	}
	dir := s.plansDir("example-app")
	prev, err := os.ReadFile(filepath.Join(dir, "p.prev", "SPEC.md"))
	if err != nil || string(prev) != "spec two\n" {
		t.Fatalf("prev: %q %v", prev, err)
	}
	entries, _ := os.ReadDir(dir)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if !reflect.DeepEqual(names, []string{".lock", "p", "p.prev"}) {
		t.Fatalf("store holds %v", names)
	}
	list, _ := s.List("example-app")
	if len(list) != 1 || list[0].Name != "p" {
		t.Fatalf("list shows the previous version: %+v", list)
	}
}

func TestPutCheckFailsStoresNothing(t *testing.T) {
	s := newStore(t)
	var seen core.PlanSource
	check := func(src core.PlanSource) []Problem {
		seen = src
		return []Problem{{File: "RUN.tsv", Message: "no prefix"}, {File: "IMPLEMENTATION_PLAN.md", Message: "no section for 1.2"}}
	}
	_, probs, err := s.Put("example-app", "p", planFiles("one"), check)
	if err != nil || len(probs) != 2 {
		t.Fatalf("want both problems, got %v %v", probs, err)
	}
	if seen == nil || seen.Kind() != core.PlanStore || !sameFiles(readAll(t, seen), planFiles("one")) {
		t.Fatal("the check did not see the plan")
	}
	if _, err := os.Stat(filepath.Join(s.home, "projects")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a refused put wrote into the store: %v", err)
	}
	// A refused put over a stored plan leaves it as it was, with no previous version.
	mustPut(t, s, "p", planFiles("one"))
	if _, probs, _ := s.Put("example-app", "p", planFiles("two"), check); len(probs) == 0 {
		t.Fatal("want problems")
	}
	src, _, _ := s.Get("example-app", "p")
	if !sameFiles(readAll(t, src), planFiles("one")) {
		t.Fatal("the refused put changed the plan")
	}
	if _, err := os.Stat(filepath.Join(s.plansDir("example-app"), "p.prev")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("a refused put made a previous version")
	}
}

func TestPutLimits(t *testing.T) {
	big := bytes.Repeat([]byte("x"), MaxFileBytes+1)
	tooMany := planFiles("x")
	for i := 0; i < MaxFiles; i++ {
		tooMany[fmt.Sprintf("notes/p%d.txt", i)] = []byte("n")
	}
	tooBig := planFiles("x")
	for i := 0; i < 9; i++ {
		tooBig[fmt.Sprintf("notes/p%d.txt", i)] = bytes.Repeat([]byte("y"), MaxFileBytes)
	}
	with := func(name string, b []byte) map[string][]byte {
		f := planFiles("x")
		f[name] = b
		return f
	}
	for what, c := range map[string]struct {
		files map[string][]byte
		says  []string
	}{
		"file too large":   {with("SPEC.md", big), []string{"SPEC.md", "513 KB", "512 KB"}},
		"plan too large":   {tooBig, []string{"at most 4096 KB"}},
		"too many files":   {tooMany, []string{"205 files", "at most 200"}},
		"name not listed":  {with("OTHER.md", nil), []string{"OTHER.md", "not a file a plan may hold"}},
		"folder not known": {with("docs/a.md", nil), []string{"docs/a.md"}},
		"bad note":         {with("notes/a.md", nil), []string{"notes/a.md", "notes/"}},
		"nested note":      {with("notes/a/b.txt", nil), []string{"notes/a/b.txt"}},
		"absolute":         {with("/etc/RUN.tsv", nil), []string{"/etc/RUN.tsv", "absolute"}},
		"dot dot":          {with("notes/../RUN.tsv", nil), []string{"notes/../RUN.tsv", ".."}},
		"dot dot top":      {with("../SPEC.md", nil), []string{"../SPEC.md", ".."}},
		"not clean":        {with("./SPEC.md", nil), []string{"./SPEC.md"}},
		"no RUN.tsv":       {map[string][]byte{"SPEC.md": nil}, []string{"no RUN.tsv"}},
	} {
		s := newStore(t)
		checked := false
		_, probs, err := s.Put("example-app", "p", c.files, func(core.PlanSource) []Problem { checked = true; return nil })
		if err != nil || len(probs) == 0 {
			t.Errorf("%s: want a problem, got %v %v", what, probs, err)
			continue
		}
		var all []string
		for _, p := range probs {
			all = append(all, p.File+": "+p.Message)
		}
		text := strings.Join(all, "\n")
		for _, w := range c.says {
			if !strings.Contains(text, w) {
				t.Errorf("%s: problems %q do not say %q", what, text, w)
			}
		}
		if !checked {
			t.Errorf("%s: the check did not run, so its problems would not come in the same answer", what)
		}
		if _, err := os.Stat(filepath.Join(s.home, "projects")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: stored something", what)
		}
	}
	// Every problem comes back together.
	f := with("/abs", nil)
	f["BAD.md"] = nil
	f["SPEC.md"] = big
	_, probs, _ := newStore(t).Put("example-app", "p", f, nil)
	if len(probs) != 3 {
		t.Fatalf("want three problems, got %v", probs)
	}
	// The limits themselves are accepted.
	ok := planFiles("x")
	ok["SPEC.md"] = bytes.Repeat([]byte("x"), MaxFileBytes)
	mustPut(t, newStore(t), "p", ok)
}

func TestPutRefusesBadNames(t *testing.T) {
	s := newStore(t)
	for _, name := range []string{"", "V1", "../x", ".hidden", "a/b", "v1.prev"} {
		if _, _, err := s.Put("example-app", name, planFiles("x"), nil); err == nil || !strings.Contains(err.Error(), fmt.Sprintf("%q", name)) && name != "" {
			t.Errorf("plan name %q: %v", name, err)
		}
	}
	for _, project := range []string{"", ".", "..", "a/b", ".x"} {
		if _, _, err := s.Put(project, "p", planFiles("x"), nil); err == nil {
			t.Errorf("project %q accepted", project)
		}
	}
	if _, err := os.Stat(filepath.Join(s.home, "projects")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("a refused name wrote into the store")
	}
}

func TestConcurrentPuts(t *testing.T) {
	if testing.Short() {
		t.Skip("50 rounds of two puts at once take more than a second")
	}
	for round := 0; round < 50; round++ {
		s := newStore(t)
		var wg sync.WaitGroup
		for _, mark := range []string{"a", "b"} {
			wg.Add(1)
			go func(mark string) {
				defer wg.Done()
				if _, probs, err := s.Put("example-app", "p", planFiles(mark), nil); err != nil || len(probs) > 0 {
					t.Errorf("put %s: %v %v", mark, probs, err)
				}
			}(mark)
		}
		wg.Wait()
		src, _, err := s.Get("example-app", "p")
		if err != nil {
			t.Fatal(err)
		}
		got := readAll(t, src)
		if !sameFiles(got, planFiles("a")) && !sameFiles(got, planFiles("b")) {
			t.Fatalf("round %d: a mix of the two puts: %q", round, got)
		}
		entries, _ := os.ReadDir(s.plansDir("example-app"))
		if len(entries) != 3 {
			t.Fatalf("round %d: leftovers in the store: %d entries", round, len(entries))
		}
	}
}

func TestReaderDuringPut(t *testing.T) {
	if testing.Short() {
		t.Skip("30 puts with readers beside them take about a second")
	}
	s := newStore(t)
	mustPut(t, s, "p", planFiles("old"))
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 30; i++ {
			mark := "new"
			if i%2 == 1 {
				mark = "old"
			}
			if _, probs, err := s.Put("example-app", "p", planFiles(mark), nil); err != nil || len(probs) > 0 {
				t.Errorf("put: %v %v", probs, err)
				return
			}
		}
	}()
	reads := 0
	for running := true; running; reads++ {
		select {
		case <-done:
			running = false
		default:
		}
		src, _, err := s.Get("example-app", "p")
		if err != nil {
			t.Fatalf("read during a put: %v", err)
		}
		got := readAll(t, src)
		if !sameFiles(got, planFiles("old")) && !sameFiles(got, planFiles("new")) {
			t.Fatalf("a reader saw a mix: %q", got)
		}
	}
}

func TestList(t *testing.T) {
	s := newStore(t)
	if list, err := s.List("example-app"); err != nil || len(list) != 0 {
		t.Fatalf("empty store: %v %v", list, err)
	}
	before := time.Now().Add(-2 * time.Second)
	mustPut(t, s, "b", planFiles("x"))
	mustPut(t, s, "a", planFiles("x"))
	mustPut(t, s, "a", planFiles("y"))
	if _, _, err := s.Put("other-app", "c", planFiles("x"), nil); err != nil {
		t.Fatal(err)
	}
	list, err := s.List("example-app")
	if err != nil || len(list) != 2 || list[0].Name != "a" || list[1].Name != "b" {
		t.Fatalf("list: %+v %v", list, err)
	}
	for _, in := range list {
		if in.PutAt.Before(before) || in.PutAt.After(time.Now()) || in.Packages != 2 || in.Project != "example-app" {
			t.Fatalf("info: %+v", in)
		}
	}
}

func TestRemove(t *testing.T) {
	s := newStore(t)
	if err := s.Remove("example-app", "p"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("remove from an empty store: %v", err)
	}
	mustPut(t, s, "p", planFiles("one"))
	mustPut(t, s, "p", planFiles("two"))
	mustPut(t, s, "q", planFiles("one"))
	if err := s.Remove("example-app", "p"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Get("example-app", "p"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed plan still read: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.plansDir("example-app"), "p.prev")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("the previous version stayed")
	}
	if err := s.Remove("example-app", "p"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second remove: %v", err)
	}
	if list, _ := s.List("example-app"); len(list) != 1 || list[0].Name != "q" {
		t.Fatalf("other plan touched: %+v", list)
	}
}

func writeFolder(t *testing.T, dir string, files map[string][]byte) {
	t.Helper()
	for n, b := range files {
		p := filepath.Join(dir, filepath.FromSlash(n))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func readFolder(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		b, err := os.ReadFile(p)
		out[filepath.ToSlash(rel)] = b
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestImportExport(t *testing.T) {
	s := newStore(t)
	in := filepath.Join(t.TempDir(), "v1.9")
	writeFolder(t, in, planFiles("one"))
	info, probs, err := s.Import("example-app", "v1.9", in, nil)
	if err != nil || len(probs) > 0 || info.Packages != 2 {
		t.Fatalf("import: %+v %v %v", info, probs, err)
	}
	out := filepath.Join(t.TempDir(), "new", "plan")
	if err := s.Export("example-app", "v1.9", out); err != nil {
		t.Fatal(err)
	}
	if got := readFolder(t, out); !sameFiles(got, planFiles("one")) {
		t.Fatalf("exported files differ: %q", got)
	}
	empty := t.TempDir()
	if err := s.Export("example-app", "v1.9", empty); err != nil {
		t.Fatalf("export into an empty folder: %v", err)
	}
	if err := s.Export("example-app", "v1.9", out); err == nil || !strings.Contains(err.Error(), "not empty") {
		t.Fatalf("export into a full folder: %v", err)
	}
	if err := s.Export("example-app", "nope", t.TempDir()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("export of a missing plan: %v", err)
	}
}

func TestImportRefuses(t *testing.T) {
	s := newStore(t)
	in := t.TempDir()
	files := planFiles("one")
	files["OTHER.md"] = []byte("x")
	files["SPEC.md"] = bytes.Repeat([]byte("x"), MaxFileBytes+1)
	writeFolder(t, in, files)
	if err := os.Symlink("RUN.tsv", filepath.Join(in, "README.md")); err != nil {
		t.Fatal(err)
	}
	_, probs, err := s.Import("example-app", "p", in, nil)
	if err != nil {
		t.Fatal(err)
	}
	var named []string
	for _, p := range probs {
		named = append(named, p.File)
	}
	sort.Strings(named)
	if !reflect.DeepEqual(named, []string{"OTHER.md", "README.md", "SPEC.md"}) {
		t.Fatalf("problems name %v: %v", named, probs)
	}
	if _, _, err := s.Import("example-app", "p", filepath.Join(in, "missing"), nil); err == nil {
		t.Fatal("import of a missing folder")
	}
	if _, err := os.Stat(filepath.Join(s.home, "projects")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("a refused import stored something")
	}
}

func TestOld(t *testing.T) {
	s := newStore(t)
	for _, n := range []string{"ended-long-ago", "ended-lately", "never-run", "unfinished"} {
		mustPut(t, s, n, planFiles("x"))
	}
	if _, _, err := s.Put("other-app", "ended-long-ago", planFiles("x"), nil); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	keep := 720 * time.Hour
	last := func(project, name string) (time.Time, bool) {
		switch name {
		case "ended-long-ago":
			return now.Add(-keep - time.Hour), false
		case "ended-lately":
			return now.Add(-keep + time.Hour), false
		case "unfinished":
			return now.Add(-keep * 2), true
		}
		return time.Time{}, false
	}
	var got []string
	for _, in := range s.Old(now, keep, last) {
		got = append(got, in.Project+"/"+in.Name)
	}
	sort.Strings(got)
	if !reflect.DeepEqual(got, []string{"example-app/ended-long-ago", "other-app/ended-long-ago"}) {
		t.Fatalf("old: %v", got)
	}
	if old := s.Old(now, 0, last); len(old) != 0 {
		t.Fatalf("keep 0 gave %v", old)
	}
}

// Nothing of a stored plan is written outside the store: a put, an import and a get leave the folder they were
// run from, and the folder imported from, as they were.
func TestNothingWrittenOutsideTheStore(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()
	s := Open(home)
	in := filepath.Join(work, "plan")
	writeFolder(t, in, planFiles("one"))
	if _, probs, err := s.Import("example-app", "p", in, nil); err != nil || len(probs) > 0 {
		t.Fatal(probs, err)
	}
	mustPut(t, s, "q", planFiles("two"))
	if _, _, err := s.Get("example-app", "q"); err != nil {
		t.Fatal(err)
	}
	if got := readFolder(t, work); len(got) != 5 {
		t.Fatalf("the working folder changed: %d files", len(got))
	}
	err := filepath.WalkDir(home, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !strings.HasPrefix(p, filepath.Join(home, "projects", "example-app", "plans")+string(filepath.Separator)) {
			t.Errorf("written outside the store: %s", p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}
