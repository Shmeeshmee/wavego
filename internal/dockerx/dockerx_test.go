package dockerx

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

const (
	mainDir = "/home/u/github.com/shop"
	wtDir   = "/home/u/github.com/shop-wgo1-1.9"
)

func found(string) (string, error)   { return "/usr/bin/docker", nil }
func missing(string) (string, error) { return "", errors.New("not found") }

// psRows is a recorded `docker ps -a --format` answer: project and working directory per container.
const psRows = "shop\t/home/u/github.com/shop\n" +
	"shop-wgo1-1-9\t/home/u/github.com/shop-wgo1-1.9\n" +
	"extra\t/home/u/github.com/shop-wgo1-1.9/deploy\n" +
	"shop\t/home/u/github.com/shop-wgo1-1.9/sub\n" +
	"other\t/home/u/github.com/shop-wgo1-1.90\n" +
	"\t\n" +
	"nolabel\t\n"

func fake() *core.FakeRunner {
	f := &core.FakeRunner{}
	f.On("docker ps -a --format", core.Response{Stdout: psRows})
	return f
}

func TestProjectName(t *testing.T) {
	for in, want := range map[string]string{
		"/x/SHOP-wgo1-1.9":   "shop-wgo1-1-9",
		"/x/shop/":           "shop",
		"wavego-wgo1-1.9.2/": "wavego-wgo1-1-9-2",
	} {
		if got := ProjectName(in); got != want {
			t.Errorf("ProjectName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestProjects(t *testing.T) {
	d := NewWith(fake(), found)
	got := d.Projects(wtDir, mainDir)
	want := []string{"extra", "shop-wgo1-1-9"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Projects = %v, want %v", got, want)
	}
}

func TestProjectsLeavesOutMainEvenWhenNameMatches(t *testing.T) {
	// The worktree folder is named like the main checkout: its folder-name project is the main one's.
	f := &core.FakeRunner{}
	f.On("docker ps -a --format", core.Response{Stdout: "shop\t/home/u/wt/shop\nshop\t/home/u/github.com/shop\n"})
	d := NewWith(f, found)
	if got := d.Projects("/home/u/wt/shop", mainDir); len(got) != 0 {
		t.Fatalf("Projects = %v, want none", got)
	}
	// A project started from the main checkout under another name is left out too.
	f2 := &core.FakeRunner{}
	f2.On("docker ps -a --format", core.Response{Stdout: "dev\t/home/u/github.com/shop\ndev\t" + wtDir + "\n"})
	if got := NewWith(f2, found).Projects(wtDir, mainDir); !reflect.DeepEqual(got, []string{"shop-wgo1-1-9"}) {
		t.Fatalf("Projects = %v, want [shop-wgo1-1-9]", got)
	}
}

func TestProjectsWhenPsFails(t *testing.T) {
	f := &core.FakeRunner{}
	f.On("docker ps", core.Response{Exit: 1, Stderr: "Cannot connect"})
	if got := NewWith(f, found).Projects(wtDir, mainDir); !reflect.DeepEqual(got, []string{"shop-wgo1-1-9"}) {
		t.Fatalf("Projects = %v, want the folder-name project only", got)
	}
}

func TestStopStopsOnlyRunning(t *testing.T) {
	f := fake()
	f.On("docker ps -q --filter label=com.docker.compose.project=extra", core.Response{Stdout: "e1\n"})
	f.On("docker ps -q --filter label=com.docker.compose.project=shop-wgo1-1-9", core.Response{Stdout: "a1\na2\n"})
	f.On("docker ps -aq", core.Response{Stdout: "should-not-be-used\n"})
	n, err := NewWith(f, found).Stop(wtDir, mainDir)
	if err != nil || n != 3 {
		t.Fatalf("Stop = %d, %v; want 3, nil", n, err)
	}
	var stops []string
	for _, l := range f.Lines() {
		if strings.HasPrefix(l, "docker stop") {
			stops = append(stops, l)
		}
		if strings.Contains(l, " rm") || strings.Contains(l, "-aq") || strings.Contains(l, "=shop ") ||
			strings.HasSuffix(l, "=shop") || strings.HasSuffix(l, "=other") {
			t.Errorf("unexpected call %q", l)
		}
	}
	if want := []string{"docker stop e1", "docker stop a1 a2"}; !reflect.DeepEqual(stops, want) {
		t.Fatalf("stops = %v, want %v", stops, want)
	}
}

func TestStopNothingRunning(t *testing.T) {
	f := fake()
	n, err := NewWith(f, found).Stop(wtDir, mainDir)
	if err != nil || n != 0 {
		t.Fatalf("Stop = %d, %v", n, err)
	}
	for _, l := range f.Lines() {
		if strings.HasPrefix(l, "docker stop") {
			t.Fatalf("stop called with nothing running: %q", l)
		}
	}
}

func TestRemoveOrderAndCounts(t *testing.T) {
	f := fake()
	lbl := "--filter label=com.docker.compose.project=shop-wgo1-1-9"
	f.On("docker ps -aq "+lbl, core.Response{Stdout: "c1\nc2\n"})
	f.On("docker network ls -q "+lbl, core.Response{Stdout: "n1\n"})
	f.On("docker volume ls -q "+lbl, core.Response{Stdout: "v1\nv2\nv3\n"})
	f.On("docker volume ls -q --filter label=com.docker.compose.project=extra", core.Response{Stdout: "v9\n"})
	c, n, v, err := NewWith(f, found).Remove(wtDir, mainDir)
	if err != nil || c != 2 || n != 1 || v != 4 {
		t.Fatalf("Remove = %d %d %d %v; want 2 1 4 nil", c, n, v, err)
	}
	var removes []string
	for _, l := range f.Lines() {
		if strings.HasPrefix(l, "docker rm") || strings.HasPrefix(l, "docker network rm") ||
			strings.HasPrefix(l, "docker volume rm") {
			removes = append(removes, l)
		}
	}
	want := []string{"docker volume rm v9", "docker rm -f c1 c2", "docker network rm n1", "docker volume rm v1 v2 v3"}
	if !reflect.DeepEqual(removes, want) {
		t.Fatalf("removes = %v, want %v", removes, want)
	}
	// Per project: containers, then networks, then volumes.
	var kinds []string
	for _, l := range f.Lines() {
		if strings.HasSuffix(l, "=shop-wgo1-1-9") {
			kinds = append(kinds, strings.Fields(l)[1])
		}
	}
	if want := []string{"ps", "network", "volume"}; !reflect.DeepEqual(kinds, want) {
		t.Fatalf("order = %v, want %v", kinds, want)
	}
}

func TestRemoveReportsErrorAndGoesOn(t *testing.T) {
	f := fake()
	lbl := "--filter label=com.docker.compose.project=shop-wgo1-1-9"
	f.On("docker ps -aq "+lbl, core.Response{Stdout: "c1\n"})
	f.On("docker rm -f", core.Response{Exit: 1, Stderr: "boom"})
	f.On("docker volume ls -q "+lbl, core.Response{Stdout: "v1\n"})
	c, _, v, err := NewWith(f, found).Remove(wtDir, mainDir)
	if err == nil || !strings.Contains(err.Error(), "boom") || c != 0 || v != 1 {
		t.Fatalf("Remove = %d _ %d %v", c, v, err)
	}
}

func TestBytes(t *testing.T) {
	f := fake()
	f.On("docker ps -q --filter label=com.docker.compose.project=shop-wgo1-1-9", core.Response{Stdout: "a1\na2\n"})
	f.On("docker stats --no-stream", core.Response{Stdout: "1.5MiB / 15.5GiB\n512B / 15.5GiB\n"})
	got := NewWith(f, found).Bytes(wtDir, mainDir)
	if want := int64(1.5*(1<<20)) + 512; got != want {
		t.Fatalf("Bytes = %d, want %d", got, want)
	}
	if l := f.Lines(); l[len(l)-1] != "docker stats --no-stream --format {{.MemUsage}} a1 a2" {
		t.Fatalf("last call = %q", l[len(l)-1])
	}
}

func TestParseSize(t *testing.T) {
	for in, want := range map[string]int64{
		"2GiB": 2 << 30, "1.5kB": 1500, " 3MB ": 3e6, "10B": 10, "x": 0, "": 0, "--": 0,
	} {
		if got := ParseSize(in); got != want {
			t.Errorf("ParseSize(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestAvailable(t *testing.T) {
	f := &core.FakeRunner{}
	if !NewWith(f, found).Available() {
		t.Fatal("Available = false with docker info answering")
	}
	f.On("docker info", core.Response{Exit: 1})
	if NewWith(f, found).Available() {
		t.Fatal("Available = true with docker info failing")
	}
}

func TestNoDocker(t *testing.T) {
	f := fake()
	d := NewWith(f, missing)
	if d.Available() {
		t.Fatal("Available = true without docker")
	}
	if p := d.Projects(wtDir, mainDir); p != nil {
		t.Fatalf("Projects = %v", p)
	}
	if n, err := d.Stop(wtDir, mainDir); n != 0 || err != nil {
		t.Fatalf("Stop = %d, %v", n, err)
	}
	if c, n, v, err := d.Remove(wtDir, mainDir); c+n+v != 0 || err != nil {
		t.Fatalf("Remove = %d %d %d %v", c, n, v, err)
	}
	if b := d.Bytes(wtDir, mainDir); b != 0 {
		t.Fatalf("Bytes = %d", b)
	}
	if l := f.Lines(); len(l) != 0 {
		t.Fatalf("docker was called: %v", l)
	}
}

func TestNewUsesPath(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	d := New()
	if d.Available() {
		t.Fatal("Available = true with an empty PATH")
	}
	if n, err := d.Stop(wtDir, mainDir); n != 0 || err != nil {
		t.Fatalf("Stop = %d, %v", n, err)
	}
}
