package e2e

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

// FakeDockerID is the id of the one container the fake docker of FakeDocker knows.
const FakeDockerID = "c0ffee00000000000000000000000000000000000000000000000000000000d1"

// fakeDockerScript stands in for the docker command: the compose project %[2]s has one database container,
// service db, until `docker stop`, after which the container is gone. Its log has a fatal line on stderr.
// Every call is appended to %[1]s/calls.
const fakeDockerScript = `#!/bin/sh
dir=%[1]q
proj=%[2]q
id=%[3]q
echo "$*" >> "$dir/calls"
gone() { [ -e "$dir/stopped" ]; }
case "$1" in
info) echo 27.3.1 ;;
ps)
  for a in "$@"; do
    if [ "$a" = "label=com.docker.compose.project=$proj" ] && ! gone; then echo "$id"; fi
  done ;;
inspect)
  gone || printf '%%s\t/%%s-db-1\tdb\t%%s\tpostgres:16\trunning\tunhealthy\t3\t0\t2026-12-05T10:00:00.000000000Z\n' "$id" "$proj" "$proj" ;;
stats)
  gone && exit 0
  case "$*" in
  *.ID*) printf '%%s\t128MiB / 62.5GiB\n' "$id" ;;
  *) echo '128MiB / 62.5GiB' ;;
  esac ;;
logs)
  printf '2026-12-05T10:00:00.000000000Z database system is starting up\n'
  printf '2026-12-05T10:00:01.000000000Z FATAL:  password authentication failed for user "app"\n' >&2
  printf '2026-12-05T10:00:02.000000000Z database system is shut down\n' ;;
stop) touch "$dir/stopped"; shift; for a in "$@"; do echo "$a"; done ;;
esac
exit 0
`

// FakeDocker puts a docker command first on PATH whose only container belongs to the compose project of the
// worktree of pkg (see fakeDockerScript), and returns the folder holding its calls and state.
func (h *Harness) FakeDocker(pkg string) string {
	h.T.Helper()
	dir := filepath.Join(h.Root, "fake-docker")
	project := strings.ReplaceAll(strings.ToLower("repo-"+Prefix+"-"+pkg), ".", "-")
	h.WriteExecutable(filepath.Join(dir, "docker"), []byte(fmt.Sprintf(fakeDockerScript, dir, project, FakeDockerID)))
	for i, kv := range h.Env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			h.Env[i] = "PATH=" + dir + string(os.PathListSeparator) + v
		}
	}
	return dir
}

var servingLine = regexp.MustCompile(`serving (http://\S+?)/? \(`)

// Serve starts `wavego serve` on a free loopback port with the harness's environment and returns the page's
// address without the trailing slash. The server is interrupted and waited for when the test ends.
func (h *Harness) Serve() string {
	h.T.Helper()
	base, stop := h.StartServe()
	h.T.Cleanup(stop)
	return base
}

// StartServe starts `wavego serve` like Serve and returns its address and a function that interrupts it and
// waits for it to exit, for a test that starts the page again. Calling stop more than once does nothing.
func (h *Harness) StartServe() (base string, stop func()) {
	h.T.Helper()
	cmd := exec.Command(h.Wavego, "serve", "--addr", "127.0.0.1:0")
	cmd.Dir = h.Repo
	cmd.Env = h.Env
	out, err := cmd.StdoutPipe()
	if err != nil {
		h.T.Fatal(err)
	}
	var errb strings.Builder
	cmd.Stderr = &errb
	if err := cmd.Start(); err != nil {
		h.T.Fatalf("e2e: wavego serve: %v", err)
	}
	var once sync.Once
	stop = func() {
		once.Do(func() {
			_ = cmd.Process.Signal(syscall.SIGINT)
			done := make(chan struct{})
			go func() { _ = cmd.Wait(); close(done) }()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				_ = cmd.Process.Kill()
				<-done
			}
		})
	}
	addr := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(out)
		for sc.Scan() {
			if m := servingLine.FindStringSubmatch(sc.Text()); m != nil {
				addr <- m[1]
				break
			}
		}
		_, _ = io.Copy(io.Discard, out)
	}()
	select {
	case a := <-addr:
		return strings.TrimSuffix(a, "/"), stop
	case <-time.After(30 * time.Second):
		stop()
		h.T.Fatalf("e2e: wavego serve printed no address; stderr:\n%s", errb.String())
		return "", stop
	}
}

// Get fetches url (redirects followed) and returns the status, the response and the body.
func Get(t interface {
	Helper()
	Fatalf(string, ...any)
}, url string) (int, *http.Response, string) {
	t.Helper()
	c := &http.Client{Timeout: 30 * time.Second}
	resp, err := c.Get(url)
	if err != nil {
		t.Fatalf("e2e: GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("e2e: GET %s: %v", url, err)
	}
	return resp.StatusCode, resp, string(b)
}
