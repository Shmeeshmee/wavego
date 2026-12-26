package dockerx

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

const sharedProject = "wavego-shop-wgo1"

func TestProjectsLeavesOutTheSharedServices(t *testing.T) {
	f := &core.FakeRunner{}
	f.On("docker ps -a --format", core.Response{Stdout: sharedProject + "\t" + wtDir + "\t" + wtDir + "/compose.yml,/runs/r1/" + SharedOverride + "\n" +
		"extra\t" + wtDir + "\t" + wtDir + "/compose.yml\n"})
	if got := NewWith(f, found).Projects(wtDir, mainDir); !reflect.DeepEqual(got, []string{"extra", "shop-wgo1-1-9"}) {
		t.Fatalf("Projects = %v", got)
	}
}

func TestComposeConfig(t *testing.T) {
	const line = "docker compose --profile * config --format json"
	f := &core.FakeRunner{}
	f.On(line, core.Response{Stdout: "{}"})
	got, err := NewWith(f, found).ComposeConfig(wtDir)
	if err != nil || string(got) != "{}" || !slices.Equal(f.Lines(), []string{line + " --no-env-resolution"}) || f.Calls()[0].Dir != wtDir {
		t.Fatalf("ComposeConfig = %q, %v after %+v", got, err, f.Calls())
	}
	// An older compose does not know the last flag.
	f.On(line+" --no-env-resolution", core.Response{Exit: 16, Stderr: "unknown flag: --no-env-resolution\n"})
	if got, err := NewWith(f, found).ComposeConfig(wtDir); err != nil || string(got) != "{}" || f.Lines()[2] != line {
		t.Fatalf("older: %q, %v after %v", got, err, f.Lines())
	}
	f.On(line, core.Response{Exit: 15, Stderr: "warn\nservices.db is not right\n"})
	if _, err := NewWith(f, found).ComposeConfig(wtDir); err == nil || !strings.Contains(err.Error(), "exit 15: services.db is not right") {
		t.Fatalf("a broken file: %v", err)
	}
	if _, err := NewWith(f, missing).ComposeConfig(wtDir); err == nil {
		t.Fatal("no error without docker")
	}
	if _, err := NewWith(f, found).ComposeConfig(""); err == nil {
		t.Fatal("no error without a folder")
	}
}

func TestComposeVersion(t *testing.T) {
	f := &core.FakeRunner{}
	f.On("docker compose version --short", core.Response{Stdout: "v2.24.6\n"})
	if v, err := NewWith(f, found).ComposeVersion(); v != "2.24.6" || err != nil {
		t.Fatalf("ComposeVersion = %q, %v", v, err)
	}
}

func TestComposeFiles(t *testing.T) {
	t.Setenv("COMPOSE_FILE", "")
	t.Setenv("COMPOSE_PATH_SEPARATOR", "")
	dir := t.TempDir()
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want ...string) {
		t.Helper()
		for i := range want {
			if !filepath.IsAbs(want[i]) {
				want[i] = filepath.Join(dir, want[i])
			}
		}
		if got, err := composeFiles(dir); err != nil || !slices.Equal(got, want) {
			t.Errorf("composeFiles = %v, %v; want %v", got, err, want)
		}
	}
	if _, err := composeFiles(dir); err == nil {
		t.Error("no error without a compose file")
	}
	write("docker-compose.yaml", "")
	write("docker-compose.yml", "")
	check("docker-compose.yml")
	write("docker-compose.override.yml", "")
	check("docker-compose.yml", "docker-compose.override.yml")
	write(".env", "A=1\nexport COMPOSE_FILE=\"a.yml:sub/b.yml\"\n")
	check("a.yml", "sub/b.yml")
	t.Setenv("COMPOSE_PATH_SEPARATOR", ",")
	t.Setenv("COMPOSE_FILE", "c.yml,/etc/d.yml")
	check("c.yml", "/etc/d.yml")
}

func TestUpProject(t *testing.T) {
	t.Setenv("COMPOSE_FILE", "")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "compose.yml"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	override := "/runs/r1/" + SharedOverride
	f := &core.FakeRunner{}
	d := NewWith(f, found)
	if err := d.UpProject(context.Background(), dir, sharedProject, override, []string{"db"}, time.Minute); err != nil {
		t.Fatal(err)
	}
	want := "docker compose -p " + sharedProject + " -f " + dir + "/compose.yml -f " + override + " up -d --wait --wait-timeout 60 db"
	if c := f.Calls(); len(c) != 1 || c[0].Line() != want || c[0].Dir != dir {
		t.Fatalf("ran %+v, want %q", c, want)
	}
	// Its failure names the services of its own project.
	f.On("docker compose", core.Response{Exit: 1, Stderr: "container is unhealthy\n"})
	f.On("docker ps -aq --filter label=com.docker.compose.project="+sharedProject, core.Response{Stdout: "aaaa\n"})
	f.On("docker inspect", core.Response{Stdout: strings.ReplaceAll(strings.SplitAfter(upRows, "\n")[0], "shop-wgo1-1-9", sharedProject)})
	f.On("docker logs", core.Response{Stderr: "2026-12-05T08:00:01Z FATAL: no space left\n"})
	err := d.UpProject(context.Background(), dir, sharedProject, override, []string{"db"}, time.Minute)
	if err == nil || !strings.Contains(err.Error(), "db (unhealthy)") || !strings.Contains(err.Error(), "FATAL: no space left") {
		t.Fatalf("unhealthy: %v", err)
	}
	n := len(f.Lines())
	for _, a := range [][3]string{{"", sharedProject, override}, {dir, "", override}, {dir, "-x", override}, {dir, sharedProject, "/runs/other.yaml"}, {t.TempDir(), sharedProject, override}} {
		if err := d.UpProject(context.Background(), a[0], a[1], a[2], []string{"db"}, time.Minute); err == nil {
			t.Errorf("UpProject(%q) did not fail", a)
		}
	}
	if len(f.Lines()) != n {
		t.Errorf("a refused call ran docker: %v", f.Lines()[n:])
	}
}

func TestPort(t *testing.T) {
	const line = "docker compose -p " + sharedProject + " port --protocol tcp db 5432"
	for out, want := range map[string]int{"127.0.0.1:49153\n": 49153, "[::]:49154": 49154, ":0\n": 0, "": 0} {
		f := &core.FakeRunner{}
		f.On(line, core.Response{Stdout: out})
		if got, err := NewWith(f, found).Port(sharedProject, "db", 5432); got != want || (err == nil) != (want > 0) {
			t.Errorf("%q: Port = %d, %v; want %d", out, got, err, want)
		}
	}
	f := &core.FakeRunner{}
	f.On(line, core.Response{Exit: 1, Stderr: "service \"db\" is not running\n"})
	if _, err := NewWith(f, found).Port(sharedProject, "db", 5432); err == nil || !strings.Contains(err.Error(), "is not running") {
		t.Errorf("not running: %v", err)
	}
	if _, err := NewWith(f, found).Port(sharedProject, "--all", 1); err == nil || len(f.Lines()) != 1 {
		t.Errorf("a flag as a service: %v", err)
	}
}

func TestRemoveProject(t *testing.T) {
	ours := "\t/w/compose.yml,/runs/r1/" + SharedOverride + "\n"
	f := &core.FakeRunner{}
	f.On("docker ps -a", core.Response{Stdout: "c1" + ours + "c2\t/w/compose.yml\n"})
	if err := NewWith(f, found).RemoveProject(sharedProject); err == nil || !strings.Contains(err.Error(), "c2") || len(f.Lines()) != 1 {
		t.Fatalf("a foreign container: %v after %v", err, f.Lines())
	}
	// Containers that cannot be removed keep the networks and volumes they use.
	f = &core.FakeRunner{}
	f.On("docker ps -a", core.Response{Stdout: "c1" + ours + "c2" + ours})
	f.On("docker rm", core.Response{Exit: 1, Stderr: "boom"})
	if err := NewWith(f, found).RemoveProject(sharedProject); err == nil || f.Lines()[len(f.Lines())-1] != "docker rm -f -v c1 c2" {
		t.Fatalf("a failed rm: %v after %v", err, f.Lines())
	}
	// Nothing left, nothing to do.
	f = &core.FakeRunner{}
	if err := NewWith(f, found).RemoveProject(sharedProject); err != nil || len(f.Lines()) != 3 {
		t.Fatalf("nothing left: %v after %v", err, f.Lines())
	}
	// A network or volume without wavego's own label is somebody else's.
	for _, l := range f.Lines()[1:] {
		if !strings.HasSuffix(l, "--filter label=io.wavego.shared="+sharedProject) {
			t.Errorf("not limited to what wavego made: %s", l)
		}
	}
	if err := NewWith(f, found).RemoveProject(""); err == nil {
		t.Fatal("an empty name was not refused")
	}
}
