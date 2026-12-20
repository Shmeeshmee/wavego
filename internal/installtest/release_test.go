package installtest

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// testVersion is the version the tests give make release.
const testVersion = "v0.0.0-test"

// archives are the two release archives make release writes.
var archives = []string{"wavego_linux_amd64.tar.gz", "wavego_linux_arm64.tar.gz"}

// fullSet skips a test under -short: it runs make release, which builds wavego for two architectures.
func fullSet(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("builds the release archives: in the full set only (make check-full), skipped with -short")
	}
}

// root is the top of the repository: the test runs in internal/installtest.
func root(t *testing.T) string {
	t.Helper()
	r, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(r, "go.mod")); err != nil {
		t.Fatalf("no go.mod at %s: %v", r, err)
	}
	return r
}

var (
	releaseOnce sync.Once
	releaseDir  string
	releaseErr  error
	scratch     string
)

func TestMain(m *testing.M) {
	code := m.Run()
	if scratch != "" {
		os.RemoveAll(scratch)
	}
	os.Exit(code)
}

// goEnv keeps the build cache and module cache of the go command while HOME points elsewhere, and keeps the
// go command off the network.
func goEnv(t *testing.T) []string {
	t.Helper()
	out, err := exec.Command("go", "env", "GOCACHE", "GOMODCACHE", "GOPATH").Output()
	if err != nil {
		t.Fatalf("go env: %v", err)
	}
	v := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(v) != 3 {
		t.Fatalf("go env printed %q", out)
	}
	return []string{"GOCACHE=" + v[0], "GOMODCACHE=" + v[1], "GOPATH=" + v[2], "GOPROXY=off"}
}

// env is the environment of a command the tests run: the given variables over the test's own, with HOME and
// WAVEGO_HOME in temporary folders.
func env(t *testing.T, home string, extra ...string) []string {
	t.Helper()
	drop := map[string]bool{"HOME": true, "WAVEGO_HOME": true}
	for _, e := range extra {
		k, _, _ := strings.Cut(e, "=")
		drop[k] = true
	}
	var out []string
	for _, e := range os.Environ() {
		k, _, _ := strings.Cut(e, "=")
		if !drop[k] && !strings.HasPrefix(k, "WAVEGO_") {
			out = append(out, e)
		}
	}
	out = append(out, "HOME="+home, "WAVEGO_HOME="+filepath.Join(home, "wavego"))
	return append(out, extra...)
}

// release runs `make release VERSION=v0.0.0-test DIST=<temporary folder>` once for the whole test binary and
// returns the folder.
func release(t *testing.T) string {
	t.Helper()
	fullSet(t)
	for _, tool := range []string{"make", "tar", "sha256sum"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not installed: make release needs it", tool)
		}
	}
	r := root(t)
	releaseOnce.Do(func() {
		scratch, releaseErr = os.MkdirTemp("", "wavego-installtest-")
		if releaseErr != nil {
			return
		}
		releaseDir = filepath.Join(scratch, "dist")
		home := filepath.Join(scratch, "home")
		if releaseErr = os.MkdirAll(home, 0o755); releaseErr != nil {
			return
		}
		cmd := exec.Command("make", "release", "VERSION="+testVersion, "DIST="+releaseDir)
		cmd.Dir = r
		cmd.Env = env(t, home, goEnv(t)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			releaseErr = fmt.Errorf("make release: %v\n%s", err, out)
		}
	})
	if releaseErr != nil {
		t.Fatal(releaseErr)
	}
	return releaseDir
}

// untar returns the regular files of a .tar.gz archive by name, and their modes.
func untar(t *testing.T, path string) (map[string][]byte, map[string]os.FileMode) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	files, modes := map[string][]byte{}, map[string]os.FileMode{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		files[h.Name] = b
		modes[h.Name] = h.FileInfo().Mode()
	}
	return files, modes
}

// TestReleaseArchives: each archive holds wavego, LICENSE and README.md at the top and nothing else, the
// binary for the host's architecture prints the given version, and LICENSE and README.md are the
// repository's.
func TestReleaseArchives(t *testing.T) {
	dist := release(t)
	r := root(t)
	license, _ := os.ReadFile(filepath.Join(r, "LICENSE"))
	readme, _ := os.ReadFile(filepath.Join(r, "README.md"))
	for _, name := range archives {
		files, modes := untar(t, filepath.Join(dist, name))
		if len(files) != 3 || files["wavego"] == nil || files["LICENSE"] == nil || files["README.md"] == nil {
			var got []string
			for n := range files {
				got = append(got, n)
			}
			t.Fatalf("%s holds %q, want wavego, LICENSE and README.md", name, got)
		}
		if !bytes.Equal(files["LICENSE"], license) || !bytes.Equal(files["README.md"], readme) {
			t.Errorf("%s: LICENSE or README.md differs from the repository's", name)
		}
		if modes["wavego"]&0o111 == 0 {
			t.Errorf("%s: wavego is not executable (%v)", name, modes["wavego"])
		}
		if runtime.GOOS != "linux" || !strings.HasSuffix(name, "_"+runtime.GOARCH+".tar.gz") {
			continue
		}
		bin := filepath.Join(t.TempDir(), "wavego")
		if err := os.WriteFile(bin, files["wavego"], 0o755); err != nil {
			t.Fatal(err)
		}
		home := t.TempDir()
		cmd := exec.Command(bin, "version")
		cmd.Env = env(t, home)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s version: %v\n%s", name, err, out)
		}
		if !strings.HasPrefix(string(out), "wavego "+testVersion+" ") {
			t.Errorf("%s: wavego version printed %q, want the version %s", name, out, testVersion)
		}
	}
}

// TestReleaseSums: SHA256SUMS has one line per archive in sha256sum format, each matching the archive, and
// dist holds the copy of install.sh.
func TestReleaseSums(t *testing.T) {
	dist := release(t)
	b, err := os.ReadFile(filepath.Join(dist, "SHA256SUMS"))
	if err != nil {
		t.Fatal(err)
	}
	line := regexp.MustCompile(`^([0-9a-f]{64})  (\S+)$`)
	seen := map[string]bool{}
	for _, l := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		m := line.FindStringSubmatch(l)
		if m == nil {
			t.Fatalf("SHA256SUMS line %q is not in sha256sum format", l)
		}
		data, err := os.ReadFile(filepath.Join(dist, m[2]))
		if err != nil {
			t.Fatalf("SHA256SUMS names %s: %v", m[2], err)
		}
		sum := sha256.Sum256(data)
		if got := hex.EncodeToString(sum[:]); got != m[1] {
			t.Errorf("%s: SHA256SUMS says %s, the file is %s", m[2], m[1], got)
		}
		seen[m[2]] = true
	}
	for _, a := range archives {
		if !seen[a] {
			t.Errorf("SHA256SUMS has no line for %s", a)
		}
	}
	if len(seen) != len(archives) {
		t.Errorf("SHA256SUMS names %d files, want %d", len(seen), len(archives))
	}
	want, _ := os.ReadFile(filepath.Join(root(t), "install.sh"))
	got, err := os.ReadFile(filepath.Join(dist, "install.sh"))
	if err != nil || !bytes.Equal(got, want) {
		t.Errorf("dist/install.sh is not a copy of install.sh (%v)", err)
	}
	entries, _ := os.ReadDir(dist)
	if len(entries) != 4 {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("dist holds %q, want the two archives, SHA256SUMS and install.sh", names)
	}
}

// TestReleaseNeedsVersion: make release without VERSION stops with its usage and builds nothing.
func TestReleaseNeedsVersion(t *testing.T) {
	fullSet(t)
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("make not installed")
	}
	dist := filepath.Join(t.TempDir(), "dist")
	cmd := exec.Command("make", "release", "DIST="+dist)
	cmd.Dir = root(t)
	e := env(t, t.TempDir())
	cmd.Env = e[:0:0]
	for _, v := range e {
		if !strings.HasPrefix(v, "VERSION=") {
			cmd.Env = append(cmd.Env, v)
		}
	}
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "usage: make release VERSION=") {
		t.Fatalf("make release without VERSION: %v\n%s", err, out)
	}
	if _, err := os.Stat(dist); !os.IsNotExist(err) {
		t.Errorf("make release without VERSION made %s", dist)
	}
}
