package dockerx

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

func TestServices(t *testing.T) {
	f := fake()
	f.OnFunc("docker ps -a --filter", func(c core.Call) core.Response {
		switch {
		case strings.Contains(c.Line(), "project=extra"):
			return core.Response{Stdout: "worker\n"}
		case strings.Contains(c.Line(), "project=shop-wgo1-1-9"):
			return core.Response{Stdout: "db\nredis\ndb\n"}
		}
		return core.Response{}
	})
	got, err := NewWith(f, found).Services(wtDir, mainDir)
	if err != nil || !reflect.DeepEqual(got, []string{"db", "redis", "worker"}) {
		t.Fatalf("Services = %v, %v", got, err)
	}
	if got, err := NewWith(f, missing).Services(wtDir, mainDir); got != nil || err != nil {
		t.Fatalf("without docker: %v %v", got, err)
	}
}

func TestServicesError(t *testing.T) {
	f := fake()
	f.On("docker ps -a --filter", core.Response{Exit: 1, Stderr: "boom"})
	if _, err := NewWith(f, found).Services(wtDir, mainDir); err == nil {
		t.Fatal("no error")
	}
}

const composeYAML = `# the stack
name: shop
services:
  # the database
  db:
    image: postgres
    ports:
      - "5432:5432"
  "web":
    build: .
    environment:
      services: not-a-service
  redis: {image: redis}
volumes:
  data:
`

func TestParseComposeServices(t *testing.T) {
	if got := ParseComposeServices([]byte(composeYAML)); !reflect.DeepEqual(got, []string{"db", "web", "redis"}) {
		t.Fatalf("got %v", got)
	}
}

func TestComposeServices(t *testing.T) {
	dir := t.TempDir()
	d := NewWith(&core.FakeRunner{}, missing)
	if got, err := d.ComposeServices(dir); got != nil || err != nil {
		t.Fatalf("no compose file: %v %v", got, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(composeYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "compose.override.yaml"), []byte("services:\n  mail:\n    image: m\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Without docker the file and its override are read.
	if got, err := d.ComposeServices(dir); err != nil || !reflect.DeepEqual(got, []string{"db", "mail", "redis", "web"}) {
		t.Fatalf("parsed: %v %v", got, err)
	}
	// With docker its answer counts, run in dir.
	f := &core.FakeRunner{}
	f.On("docker compose config --services", core.Response{Stdout: "web\ndb\n"})
	got, err := NewWith(f, found).ComposeServices(dir)
	if err != nil || !reflect.DeepEqual(got, []string{"db", "web"}) {
		t.Fatalf("docker: %v %v", got, err)
	}
	if c := f.Calls(); len(c) != 1 || c[0].Dir != dir {
		t.Fatalf("calls %+v", c)
	}
	// docker failing falls back to the file.
	f2 := &core.FakeRunner{}
	f2.On("docker compose config", core.Response{Exit: 1, Stderr: "variable not set"})
	if got, _ := NewWith(f2, found).ComposeServices(dir); len(got) != 4 {
		t.Fatalf("fallback: %v", got)
	}
}
