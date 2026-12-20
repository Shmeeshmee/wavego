package installtest

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// unameStub writes a uname on PATH that reports Linux and the given machine, and returns its folder.
func unameStub(t *testing.T, machine string) string {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\ncase \"$1\" in\n-s) echo Linux ;;\n-m) echo " + machine + " ;;\n*) echo Linux ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(dir, "uname"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// hostMachine is what uname -m prints on the host for its Go architecture.
func hostMachine(t *testing.T) string {
	t.Helper()
	switch runtime.GOARCH {
	case "amd64":
		return "x86_64"
	case "arm64":
		return "aarch64"
	}
	t.Skipf("no release archive for %s", runtime.GOARCH)
	return ""
}

// serve serves the files of dir, with the given replacements, and records the paths asked for.
func serve(t *testing.T, dir string, replace map[string][]byte) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		if b, ok := replace[name]; ok {
			w.Write(b)
			return
		}
		if strings.Contains(name, "/") || name == "" {
			http.NotFound(w, r)
			return
		}
		http.ServeFile(w, r, filepath.Join(dir, name))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// install runs install.sh of the repository with sh, the uname stub first on PATH, and returns its output and
// error.
func install(t *testing.T, stub, base, dir string) (string, error) {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	if _, err := exec.LookPath("curl"); err != nil {
		if _, err := exec.LookPath("wget"); err != nil {
			t.Skip("neither curl nor wget installed: install.sh needs one")
		}
	}
	cmd := exec.Command("sh", filepath.Join(root(t), "install.sh"))
	cmd.Env = env(t, t.TempDir(),
		"PATH="+stub+string(os.PathListSeparator)+os.Getenv("PATH"),
		"WAVEGO_INSTALL_BASE="+base,
		"WAVEGO_INSTALL_DIR="+dir,
		"WAVEGO_VERSION="+testVersion)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// TestInstall: install.sh downloads the archive for the host's architecture, checks it against SHA256SUMS
// and installs a working wavego with mode 0755, then names the version, warns that the folder is not on PATH
// and gives the next step.
func TestInstall(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("install.sh installs Linux binaries")
	}
	dist := release(t)
	stub := unameStub(t, hostMachine(t))
	srv := serve(t, dist, nil)
	dir := filepath.Join(t.TempDir(), "bin")
	out, err := install(t, stub, srv.URL, dir)
	if err != nil {
		t.Fatalf("install.sh: %v\n%s", err, out)
	}
	bin := filepath.Join(dir, "wavego")
	fi, err := os.Stat(bin)
	if err != nil {
		t.Fatalf("nothing installed: %v\n%s", err, out)
	}
	if fi.Mode().Perm() != 0o755 {
		t.Errorf("installed with mode %v, want 0755", fi.Mode().Perm())
	}
	cmd := exec.Command(bin, "version")
	cmd.Env = env(t, t.TempDir())
	v, err := cmd.CombinedOutput()
	if err != nil || !strings.HasPrefix(string(v), "wavego "+testVersion+" ") {
		t.Fatalf("installed wavego version: %v %q", err, v)
	}
	for _, want := range []string{"wavego " + testVersion, "is not on PATH", "wavego setup"} {
		if !strings.Contains(out, want) {
			t.Errorf("install.sh output lacks %q:\n%s", want, out)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("install folder holds %d files, want wavego alone", len(entries))
	}

	// A second run replaces the binary in place.
	if out, err := install(t, stub, srv.URL, dir); err != nil {
		t.Fatalf("second install.sh: %v\n%s", err, out)
	}
}

// TestInstallWrongChecksum: an archive that does not match SHA256SUMS makes install.sh exit 1 and install
// nothing.
func TestInstallWrongChecksum(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("install.sh installs Linux binaries")
	}
	dist := release(t)
	machine := hostMachine(t)
	name := "wavego_linux_" + runtime.GOARCH + ".tar.gz"
	bad := strings.Repeat("0", 64) + "  " + name + "\n"
	srv := serve(t, dist, map[string][]byte{"SHA256SUMS": []byte(bad)})
	dir := filepath.Join(t.TempDir(), "bin")
	out, err := install(t, unameStub(t, machine), srv.URL, dir)
	if code := exitCode(err); code != 1 {
		t.Fatalf("install.sh with a wrong checksum: exit %d (%v), want 1\n%s", code, err, out)
	}
	if !strings.Contains(out, "checksum mismatch") {
		t.Errorf("output does not name the mismatch:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(dir, "wavego")); !os.IsNotExist(err) {
		t.Errorf("wavego installed despite the mismatch (%v)", err)
	}
}

// TestInstallUnknownArchitecture: a machine other than x86_64/amd64 or aarch64/arm64 makes install.sh exit 1
// naming it, before any download.
func TestInstallUnknownArchitecture(t *testing.T) {
	fullSet(t)
	asked := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = true
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	dir := filepath.Join(t.TempDir(), "bin")
	out, err := install(t, unameStub(t, "mips64"), srv.URL, dir)
	if code := exitCode(err); code != 1 {
		t.Fatalf("install.sh on mips64: exit %d (%v), want 1\n%s", code, err, out)
	}
	if !strings.Contains(out, "mips64") {
		t.Errorf("output does not name the architecture:\n%s", out)
	}
	if asked {
		t.Error("install.sh downloaded something for an unknown architecture")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("install.sh made the install folder (%v)", err)
	}
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	if e, ok := err.(*exec.ExitError); ok {
		return e.ExitCode()
	}
	return -1
}
