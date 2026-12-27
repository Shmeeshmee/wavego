package shared

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/dockerx"
)

const (
	testProject = "wavego-example-app-ab1"
	configLine  = "docker compose --profile * config --format json --no-env-resolution"
)

// upFake is a docker that answers with a recorded `docker compose config`: db and cache are to be shared, db
// depends on certs, cache on netns; web and tools are not needed.
func upFake(t *testing.T, version string) (*core.FakeRunner, core.Docker) {
	t.Helper()
	data, err := os.ReadFile("testdata/compose-config.json")
	if err != nil {
		t.Fatal(err)
	}
	f := &core.FakeRunner{}
	f.On("docker compose version --short", core.Response{Stdout: version + "\n"})
	f.On(configLine, core.Response{Stdout: string(data)})
	return f, dockerx.NewWith(f, func(string) (string, error) { return "/usr/bin/docker", nil })
}

func upCheckout(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "example-app-ab1-run")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "compose.yml"), []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COMPOSE_FILE", "")
	t.Setenv("COMPOSE_PATH_SEPARATOR", "")
	return dir
}

const wantOverride = `# Written by wavego from the repository's compose files: the services this run's packages share.
"services":
  "cache":
    "restart": "no"
    "ports": !override [{"host_ip":"127.0.0.1","protocol":"tcp","target":6379}]
  "certs":
    "restart": "no"
  "db":
    "restart": "no"
    "container_name": !reset null
    "ports": !override [{"host_ip":"127.0.0.1","protocol":"tcp","target":5432},{"host_ip":"127.0.0.1","protocol":"tcp","target":9187}]
    "networks": !override {"back":{"aliases":["database"]}}
    "volumes": [{"target":"/backup","type":"volume"}]
  "netns":
    "restart": "no"
    "deploy":
      "restart_policy": !reset null
"networks":
  "back": !override {"labels":{"io.wavego.shared":"wavego-example-app-ab1"},"name":"wavego-example-app-ab1_back"}
  "default": !override {"labels":{"io.wavego.shared":"wavego-example-app-ab1"},"name":"wavego-example-app-ab1_default"}
"volumes":
  "certs": !override {"labels":{"io.wavego.shared":"wavego-example-app-ab1"},"name":"wavego-example-app-ab1_certs"}
  "data": !override {"labels":{"io.wavego.shared":"wavego-example-app-ab1"},"name":"wavego-example-app-ab1_data"}
  "ram": !override {"driver_opts":{"device":"tmpfs","type":"tmpfs"},"labels":{"io.wavego.shared":"wavego-example-app-ab1"},"name":"wavego-example-app-ab1_ram"}
`

func TestPrepareAndTheCallsOfAServer(t *testing.T) {
	f, d := upFake(t, "2.24.6")
	checkout, runDir := upCheckout(t), t.TempDir()
	s, err := Prepare(d, &File{Shared: []string{"db", "cache"}}, checkout, runDir, testProject)
	if err != nil {
		t.Fatal(err)
	}
	if s.Project != testProject || s.Dir != checkout || s.Override != filepath.Join(runDir, dockerx.SharedOverride) ||
		!slices.Equal(s.Services, []string{"db", "cache"}) {
		t.Errorf("Server = %+v", s)
	}
	got, err := os.ReadFile(s.Override)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != wantOverride {
		t.Errorf("override:\n%s\nwant:\n%s", got, wantOverride)
	}
	// A second time, beside a running server, the file stays the same.
	if _, err := Prepare(d, &File{Shared: []string{"db", "cache"}}, checkout, runDir, testProject); err != nil {
		t.Fatal(err)
	}
	if again, _ := os.ReadFile(s.Override); string(again) != wantOverride {
		t.Errorf("prepared again:\n%s", again)
	}
	if left, _ := os.ReadDir(runDir); len(left) != 1 {
		t.Errorf("files in the run folder: %v", left)
	}

	f.On("docker compose -p "+testProject+" port", core.Response{Stdout: "127.0.0.1:49153\n"})
	f.On("docker ps -a", core.Response{Stdout: "c1\t" + checkout + "/compose.yml," + s.Override + "\n"})
	f.On("docker network ls", core.Response{Stdout: "n1\n"})
	f.On("docker volume ls", core.Response{Stdout: "v1\nv2\n"})
	before := len(f.Lines())
	if err := s.Up(context.Background(), 90*time.Second); err != nil {
		t.Fatal(err)
	}
	if p, err := s.Port("db", 5432); p != 49153 || err != nil {
		t.Errorf("Port = %d, %v", p, err)
	}
	if err := s.Remove(); err != nil {
		t.Fatal(err)
	}
	label := "--filter label=com.docker.compose.project=" + testProject
	ours := label + " --filter label=" + dockerx.SharedLabel + "=" + testProject
	want := []string{
		"docker compose version --short", configLine, "docker compose version --short", configLine,
		"docker compose -p " + testProject + " -f " + checkout + "/compose.yml -f " + s.Override + " up -d --wait --wait-timeout 90 db cache",
		"docker compose -p " + testProject + " port --protocol tcp db 5432",
		"docker ps -a " + label + " --format {{.ID}}\t{{.Label \"com.docker.compose.project.config_files\"}}",
		"docker rm -f -v c1",
		"docker network ls -q " + ours, "docker network rm n1",
		"docker volume ls -q " + ours, "docker volume rm v1 v2",
	}
	if got := f.Lines(); !slices.Equal(got, want) {
		t.Errorf("calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if c := f.Calls(); c[1].Dir != checkout || c[before].Dir != checkout {
		t.Errorf("config ran in %s, up in %s, want %s", c[1].Dir, c[before].Dir, checkout)
	}
}

func TestPrepareVersionLimit(t *testing.T) {
	for v, ok := range map[string]bool{"2.24.0": true, "v2.24.6-desktop.1": true, "2.30.3+ds1": true, "5.8.1": true,
		"2.23.3": false, "v2.9.0": false, "1.29.2": false, "": false, "dev": false} {
		f, d := upFake(t, v)
		runDir := t.TempDir()
		_, err := Prepare(d, &File{Shared: []string{"db"}}, upCheckout(t), runDir, testProject)
		if ok && err != nil || !ok && !errors.Is(err, ErrOldCompose) {
			t.Errorf("%q: %v", v, err)
		}
		if left, _ := os.ReadDir(runDir); !ok && (len(left) != 0 || len(f.Lines()) != 1) {
			t.Errorf("%q: files %v, calls %v", v, left, f.Lines())
		}
	}
	f, d := upFake(t, "")
	f.On("docker compose version", core.Response{Exit: 1, Stderr: "boom"})
	if _, err := Prepare(d, &File{Shared: []string{"db"}}, upCheckout(t), t.TempDir(), testProject); err == nil || errors.Is(err, ErrOldCompose) {
		t.Errorf("a failing version call: %v", err)
	}
}

func TestPrepareRefuses(t *testing.T) {
	_, d := upFake(t, "2.24.6")
	checkout := upCheckout(t)
	for _, c := range []struct {
		f             *File
		project, want string
	}{
		{nil, testProject, "no shared services"},
		{&File{}, testProject, "no shared services"},
		{&File{Shared: []string{"mail"}}, testProject, `no service "mail"`},
		{&File{Shared: []string{"db"}}, "example-app", "not the compose project"},
	} {
		if _, err := Prepare(d, c.f, checkout, t.TempDir(), c.project); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v in %s: %v, want %q", c.f, c.project, err, c.want)
		}
	}
	for _, mode := range []string{"host", "container:abc"} {
		_, err := overrideFor([]byte(`{"services":{"db":{"network_mode":"`+mode+`"}}}`), []string{"db"}, checkout, testProject)
		if err == nil || !strings.Contains(err.Error(), "network_mode "+mode) {
			t.Errorf("%s: %v", mode, err)
		}
	}
}

func TestOverrideOptionalDependencyAndForeignFolders(t *testing.T) {
	root := t.TempDir()
	checkout, data, file := filepath.Join(root, "run"), filepath.Join(root, "data"), filepath.Join(root, "file")
	if err := os.Mkdir(data, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	bind := func(source, target string) string {
		return `{"type":"bind","source":"` + source + `","target":"` + target + `"}`
	}
	got, err := overrideFor([]byte(`{"services":{"db":{"depends_on":{"gone":{"required":false}},"volumes":[`+
		bind(data, "/data")+","+bind(file, "/file")+","+bind(checkout+"/init", "/init")+","+bind(checkout+"-old", "/old")+
		`]}}}`), []string{"db"}, checkout, testProject)
	if err != nil {
		t.Fatal(err)
	}
	if want := `    "volumes": [{"target":"/data","type":"volume"},{"target":"/old","type":"volume"}]` + "\n"; !strings.Contains(string(got), want) {
		t.Errorf("got\n%s\nwant in it\n%s", got, want)
	}
	if _, err := overrideFor([]byte(`{"services":{"db":{"depends_on":{"gone":{"required":true}}}}}`), []string{"db"}, checkout, testProject); err == nil {
		t.Error("a missing dependency is no error")
	}
}

func TestRemoveRefusesOtherProjects(t *testing.T) {
	dir := "/work/wavego-ab1-run"
	for _, p := range []string{"", "example-app", "example-app-ab1-1-2", "wavego", "wavego-ab1", "wavego-ab1-run",
		"wavego--ab1", "wavego-example-app-ab1 x", "Wavego-example-app-ab1", "-wavego-example-app-ab1"} {
		f, d := upFake(t, "2.24.6")
		s := &Server{Project: p, Dir: dir, Override: "/run/" + dockerx.SharedOverride, Services: []string{"db"}, d: d}
		if s.Remove() == nil || s.Up(context.Background(), time.Second) == nil || len(f.Lines()) != 0 {
			t.Errorf("%q was not refused; calls %v", p, f.Lines())
		}
	}
	// The name fits, as a worktree's of a repository called wavego does, but the containers were started otherwise.
	f, d := upFake(t, "2.24.6")
	f.On("docker ps -a", core.Response{Stdout: "c1\t/work/wavego-ab1-1.2/compose.yml\n"})
	s := &Server{Project: "wavego-ab1-1-2", Dir: dir, Override: "/run/" + dockerx.SharedOverride, d: d}
	if err := s.Remove(); err == nil || len(f.Lines()) != 1 {
		t.Errorf("Remove = %v after %v", err, f.Lines())
	}
}

// What the supervisor, a rollback and gc remove has the name made from the run alone, and is neither the main
// checkout's project nor a worktree's, also where such a folder has a name of the same form.
func TestRemoveServerRefusesCheckouts(t *testing.T) {
	const repo = "/work/example-app"
	for name, c := range map[string]struct{ project, prefix string }{
		"main checkout": {"example-app", "ab1"},
		"worktree":      {"ab1", "1"},
		"dotted":        {"ab1-1", "2"},
		"no prefix":     {"example-app", ""},
		"no project":    {"", "ab1"},
	} {
		f, d := upFake(t, "2.24.6")
		checkout := "/work/" + ServerProject(c.project, c.prefix, repo)
		if name == "dotted" {
			checkout = "/work/W" + strings.Replace(ServerProject(c.project, c.prefix, repo)[1:], "-2-", ".2-", 1)
		}
		if err := RemoveServer(d, c.project, c.prefix, repo, "/work/other", checkout); err == nil || len(f.Lines()) != 0 {
			t.Errorf("%s: %v after %v", name, err, f.Lines())
		}
	}
	f, d := upFake(t, "2.24.6")
	if err := RemoveServer(d, "example-app", "ab1", "", repo); err == nil || len(f.Lines()) != 0 {
		t.Errorf("no main checkout: %v after %v", err, f.Lines())
	}
	want := ServerProject("example-app", "ab1", repo)
	if err := RemoveServer(d, "example-app", "ab1", repo, repo, "/work/example-app-ab1-1.2"); err != nil {
		t.Fatal(err)
	}
	for _, l := range f.Lines() {
		if !strings.Contains(l, "label=com.docker.compose.project="+want+" ") && !strings.HasSuffix(l, "="+want) {
			t.Errorf("a call for another project: %s", l)
		}
	}
	if len(f.Lines()) != 3 {
		t.Errorf("calls %v", f.Lines())
	}
}

func TestServerProject(t *testing.T) {
	const repo = "/work/example-app"
	for _, c := range [][3]string{{"example-app", "ab1", "wavego-example-app-ab1-"}, {"Example.App_2", "AB1", "wavego-example-app_2-ab1-"},
		{"-x--y.", "p", "wavego-x-y-p-"}} {
		got := ServerProject(c[0], c[1], repo)
		if !strings.HasPrefix(got, c[2]) || len(got) != len(c[2])+10 || CheckProject(got, "/work/example-app-ab1-run") != nil {
			t.Errorf("ServerProject(%q, %q) = %q, want %s<repository>", c[0], c[1], got, c[2])
		}
	}
	if a, b := ServerProject("example-app", "ab1", repo), ServerProject("example-app", "ab1", repo+"/"); a != b {
		t.Errorf("one checkout has two names: %s and %s", a, b)
	}
}

// Two repositories with the same name, or names that come out the same, and the same prefix have shared services
// of their own: one run neither joins nor removes the other's.
func TestServerProjectOfTwoRepositories(t *testing.T) {
	for _, c := range [][4]string{
		{"example-app", "/work/a/example-app", "example-app", "/work/b/example-app"},
		{"example.app", "/work/example.app", "example-app", "/work/example-app"},
	} {
		a, b := ServerProject(c[0], "ab1", c[1]), ServerProject(c[2], "ab1", c[3])
		if a == b {
			t.Errorf("%s and %s share the compose project %s", c[1], c[3], a)
		}
		f, d := upFake(t, "2.24.6")
		if err := RemoveServer(d, c[2], "ab1", c[3], c[3]); err != nil {
			t.Fatal(err)
		}
		for _, l := range f.Lines() {
			if strings.Contains(l, a) {
				t.Errorf("removing the services of %s touched those of %s: %s", c[3], c[1], l)
			}
		}
	}
}
