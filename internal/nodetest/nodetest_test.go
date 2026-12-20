package nodetest

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeNode writes an executable shell script named node into dir/rel and returns its path.
func fakeNode(t *testing.T, dir, rel string) string {
	t.Helper()
	p := filepath.Join(dir, rel, "node")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("#!/bin/sh\necho fake\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// isolate leaves no node to find: an empty PATH, no NVM_DIR, a home of its own and no fixed folder.
func isolate(t *testing.T) (home string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("PATH", t.TempDir())
	t.Setenv("NVM_DIR", "")
	t.Setenv("HOME", home)
	t.Setenv(SkipEnv, "")
	old := fixedDirs
	fixedDirs = nil
	t.Cleanup(func() { fixedDirs = old })
	return home
}

func TestFindOnPath(t *testing.T) {
	isolate(t)
	bin := t.TempDir()
	want := fakeNode(t, bin, "")
	t.Setenv("PATH", bin)
	if got := find(); got != want {
		t.Errorf("find() = %q, want %q", got, want)
	}
}

func TestFindUnderNVMHighest(t *testing.T) {
	isolate(t)
	nvm := t.TempDir()
	fakeNode(t, nvm, "versions/node/v18.0.0/bin")
	want := fakeNode(t, nvm, "versions/node/v22.1.0/bin")
	fakeNode(t, nvm, "versions/node/v9.9.9/bin")
	if err := os.MkdirAll(filepath.Join(nvm, "versions/node/v99.0.0/bin"), 0o755); err != nil { // no node in it
		t.Fatal(err)
	}
	t.Setenv("NVM_DIR", nvm)
	if got := find(); got != want {
		t.Errorf("find() = %q, want %q", got, want)
	}
}

func TestFindUnderHomeNVMAndFixed(t *testing.T) {
	home := isolate(t)
	want := fakeNode(t, home, ".nvm/versions/node/v20.3.1/bin")
	if got := find(); got != want {
		t.Errorf("find() under ~/.nvm = %q, want %q", got, want)
	}
	if err := os.RemoveAll(filepath.Join(home, ".nvm")); err != nil {
		t.Fatal(err)
	}
	fixed := t.TempDir()
	fixedDirs = []string{t.TempDir(), fixed}
	if want := fakeNode(t, fixed, ""); find() != want {
		t.Errorf("find() in the fixed folders = %q, want %q", find(), want)
	}
}

// fakeTB records the one Fatal or Skip that Path calls and stops, as the testing package does.
type fakeTB struct {
	testing.TB
	fatal, skip string
}

func (f *fakeTB) Helper()                      {}
func (f *fakeTB) Fatal(args ...any)            { f.fatal = fmt.Sprint(args...); runtime.Goexit() }
func (f *fakeTB) Skip(args ...any)             { f.skip = fmt.Sprint(args...); runtime.Goexit() }
func (f *fakeTB) Fatalf(s string, args ...any) { f.Fatal(fmt.Sprintf(s, args...)) }

func callPath() (*fakeTB, string) {
	f := &fakeTB{}
	var got string
	done := make(chan struct{})
	go func() { defer close(done); got = Path(f) }()
	<-done
	return f, got
}

func TestMissingNodeFails(t *testing.T) {
	isolate(t)
	f, got := callPath()
	if f.fatal != Missing || f.skip != "" || got != "" {
		t.Errorf("Path with no node: fatal %q, skip %q, got %q; want the fatal %q", f.fatal, f.skip, got, Missing)
	}
	const n2 = "node not found on PATH or under nvm; install node or set WAVEGO_SKIP_NODE=1 to skip the script tests"
	if Missing != n2 {
		t.Errorf("the message is %q, want SPEC's %q", Missing, n2)
	}
}

func TestMissingNodeSkips(t *testing.T) {
	isolate(t)
	t.Setenv(SkipEnv, "1")
	f, _ := callPath()
	if f.skip != Missing || f.fatal != "" {
		t.Errorf("Path with WAVEGO_SKIP_NODE=1: skip %q, fatal %q; want the skip %q", f.skip, f.fatal, Missing)
	}
}

func TestArgvBounds(t *testing.T) {
	plain := argv("/x/node", false, []string{"-e", "1"})
	if !slices.Equal(plain, []string{"/x/node", "--max-old-space-size=256", "-e", "1"}) {
		t.Errorf("uncapped argv %q", plain)
	}
	capped := strings.Join(argv("/x/node", true, []string{"f.js"}), " ")
	for _, w := range []string{"systemd-run --user --scope", "-p MemoryMax=1073741824", "-p MemorySwapMax=0",
		"-- /x/node --max-old-space-size=256 f.js"} {
		if !strings.Contains(capped, w) {
			t.Errorf("capped argv %q lacks %q", capped, w)
		}
	}
	if strings.Contains(capped, "stack-size") {
		t.Errorf("the stack size is left alone: %q", capped)
	}
}

func TestRunPrintsStdout(t *testing.T) {
	out, err := Run(t, t.TempDir(), "-e", `console.log(process.cwd() !== '' ? 'ok' : 'no'); console.error('to stderr')`)
	if err != nil || out != "ok\n" {
		t.Fatalf("Run: %q, %v", out, err)
	}
	_, err = Run(t, "", "-e", `console.error('broken here'); process.exit(3)`)
	if err == nil || !strings.Contains(err.Error(), "broken here") {
		t.Errorf("a failing script's error should carry its stderr: %v", err)
	}
}

// TestRunawayStopped: a script whose array grows forever fails cleanly, well within the timeout, under the
// heap limit and the 1G scope when one can be made.
func TestRunawayStopped(t *testing.T) {
	node := Path(t)
	t.Logf("node %s; memory scope available: %v", node, scopeOK())
	start := time.Now()
	out, err := run(node, "", scopeOK(), []string{"-e", `const a = []; for (;;) { a.push(new Array(1e5).fill(a.length)); }`})
	took := time.Since(start)
	if err == nil {
		t.Fatalf("the runaway script ended without an error:\n%.400s", out)
	}
	if took >= Timeout {
		t.Errorf("the runaway took %s, not stopped within %s: %v", took, Timeout, err)
	}
	t.Logf("stopped in %s: %.200v", took, err)
}

// root is the repository's root: the folder above holding go.mod.
func root(t *testing.T) string {
	t.Helper()
	d, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(d, "go.mod")); err == nil {
			return d
		}
		up := filepath.Dir(d)
		if up == d {
			t.Fatal("no go.mod above the package")
		}
		d = up
	}
}

// scan returns "file:line: text" for every line of the repository's _test.go and .js test files under
// internal/ that matches re, outside this package.
func scan(t *testing.T, re *regexp.Regexp, jsToo bool) []string {
	t.Helper()
	r := root(t)
	self, _ := filepath.Abs(".")
	var hits []string
	err := filepath.WalkDir(filepath.Join(r, "internal"), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p == self {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		test := strings.HasSuffix(name, "_test.go") || (jsToo && strings.HasSuffix(name, ".js") &&
			(strings.Contains(p, string(filepath.Separator)+"testdata"+string(filepath.Separator)) || strings.HasSuffix(name, "_test.js")))
		if !test {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(b), "\n") {
			if re.MatchString(line) {
				rel, _ := filepath.Rel(r, p)
				hits = append(hits, fmt.Sprintf("%s:%d: %s", rel, i+1, strings.TrimSpace(line)))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return hits
}

// TestNoNodeOutsideHelper: no test starts node but through this package (N1).
func TestNoNodeOutsideHelper(t *testing.T) {
	q := `"` + "node" + `"`
	re := regexp.MustCompile(`LookPath\(\s*` + q + `\s*\)|exec\.Command(Context)?\(\s*(ctx,\s*)?(node\b|` + q + `)`)
	if hits := scan(t, re, false); len(hits) > 0 {
		t.Errorf("node started outside internal/nodetest:\n%s", strings.Join(hits, "\n"))
	}
	if !re.MatchString(`n, _ := exec.LookPath(`+q+`)`) || !re.MatchString(`exec.Command(node, "-e", s)`) {
		t.Error("the pattern misses a plain node call")
	}
}

// strictOnElement matches assert's strictEqual or deepStrictEqual with a bare element as either of its two
// first arguments: el, node, doc or a name ending in El (N4).
var strictOnElement = regexp.MustCompile(`[sS]trictEqual` + `\(\s*(?:[^,()]*,\s*)?(?:el|node|doc|[A-Za-z_$][A-Za-z0-9_$]*El)\s*[,)]`)

// TestNoStrictEqualOnElements: scripts compare elements with === inside assert.ok (N4).
func TestNoStrictEqualOnElements(t *testing.T) {
	if hits := scan(t, strictOnElement, true); len(hits) > 0 {
		t.Errorf("compare elements with assert.ok(a === b), not strictEqual:\n%s", strings.Join(hits, "\n"))
	}
	for s, want := range map[string]bool{
		"assert.strictEqual(el, other);":                   true,
		"assert.deepStrictEqual(doc.activeElement, btnEl)": true,
		"assert.strictEqual(x, node)":                      true,
		"assert.strictEqual(el.textContent, 'a')":          false,
		"assert.strictEqual(fb.label('a'), 'a')":           false,
		"assert.ok(doc.activeElement === btnEl)":           false,
	} {
		if strictOnElement.MatchString(s) != want {
			t.Errorf("the N4 pattern on %q: %v, want %v", s, !want, want)
		}
	}
}
