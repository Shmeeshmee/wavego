package fakedocker

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/shared"
)

// The shared services of a run start beside the stack of the checkout, which has the fixed port and container name of
// the compose file, and go without touching it. A second stack with the fixed port does not start.
func TestSharedBesideAStack(t *testing.T) {
	dir, wt, d := world(t)
	compose := "services:\n  db:\n    image: db:1\n    container_name: app-db\n    ports:\n      - \"127.0.0.1:${DB_PORT:-5432}:5432\"\n" +
		"    volumes:\n      - data:/data\nvolumes:\n  data:\n"
	if err := os.WriteFile(filepath.Join(wt, "compose.yaml"), []byte(compose), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := d.Up(ctx, wt, nil, time.Second); err != nil {
		t.Fatal(err)
	}
	if p, err := d.Port("example-app-1-1", "db", 5432); err != nil || p != 5432 {
		t.Fatalf("port %d %v, want the file's", p, err)
	}
	const project = "wavego-app-e2e"
	srv, err := shared.Prepare(d, &shared.File{Shared: []string{"db"}}, wt, t.TempDir(), project)
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Up(ctx, time.Second); err != nil {
		t.Fatal(err)
	}
	if p, err := srv.Port("db", 5432); err != nil || p <= firstPort {
		t.Errorf("port %d %v, want one that Docker chose", p, err)
	}
	s := read(t, dir)
	if k := s.of(project, "db"); k == nil || k.Name != project+"-db-1" || len(s.Resources) != 4 {
		t.Errorf("container %+v, resources %+v; want its own name, networks and volumes", k, s.Resources)
	}
	other := filepath.Join(filepath.Dir(wt), "example-app-1.2")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	fixed := strings.Replace(compose, "    container_name: app-db\n", "", 1)
	if err := os.WriteFile(filepath.Join(other, "compose.yaml"), []byte(fixed), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := d.Up(ctx, other, nil, time.Second); err == nil || !strings.Contains(err.Error(), "port is already allocated") {
		t.Errorf("a second stack on the port: %v", err)
	}
	t.Setenv("DB_PORT", "5433")
	if err := d.Up(ctx, other, nil, time.Second); err != nil {
		t.Errorf("on a port of its own: %v", err)
	}

	if err := srv.Remove(); err != nil {
		t.Fatal(err)
	}
	s = read(t, dir)
	if s.of(project, "db") != nil || s.of("example-app-1-1", "db") == nil {
		t.Errorf("after the remove: %+v", s.Containers)
	}
	for _, r := range s.Resources {
		if r.Project == project {
			t.Errorf("left: %+v", r)
		}
	}
	if _, err := srv.Port("db", 5432); err == nil {
		t.Error("a port of a removed service")
	}
}
