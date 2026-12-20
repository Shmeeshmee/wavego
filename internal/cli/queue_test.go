package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/mem"
	"github.com/Shmeeshmee/wavego/internal/queue"
)

func TestQueueCommand(t *testing.T) {
	home := t.TempDir()
	t.Setenv("WAVEGO_HOME", home)
	t.Setenv("WAVEGO_CONFIG", filepath.Join(home, "none.toml"))
	mi := filepath.Join(home, "meminfo")
	// 16G available, 32G total: 10G free after the 6G reserve.
	os.WriteFile(mi, []byte("MemTotal: 33554432 kB\nMemAvailable: 16777216 kB\n"), 0o644)
	t.Setenv(mem.MeminfoEnv, mi)

	var out, errb bytes.Buffer
	if code := Main("test", []string{"queue"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	if !strings.Contains(out.String(), "nothing runs or waits") || !strings.Contains(out.String(), "16G available of 32G") {
		t.Fatalf("empty queue:\n%s", out.String())
	}

	q, err := queue.Open(home, config.Default().Memory, mem.NewProbe())
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	a, _ := q.Enqueue(core.LeaseRequest{RunID: "wgo1-r1", Project: "wavego", Pkg: "1.1", Kind: core.KindPackage, Estimate: 8 << 30, RunMax: 3})
	b, _ := q.Enqueue(core.LeaseRequest{RunID: "wgo1-r1", Project: "wavego", Pkg: "1.2", Kind: core.KindPackage, Estimate: 6 << 30, RunMax: 3})
	if ok, r, err := q.TryAdmit(a); !ok || err != nil {
		t.Fatalf("a: %v %s %v", ok, r, err)
	}
	if ok, _, _ := q.TryAdmit(b); ok {
		t.Fatal("b granted")
	}
	out.Reset()
	if code := Main("test", []string{"queue"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	s := out.String()
	for _, want := range []string{"RUNNING (1)", "WAITING (1", a, b, "1.1", "1.2", "memory: needs 6G, 2G free", "sessions: 1 running of 4"} {
		if !strings.Contains(s, want) {
			t.Errorf("output lacks %q:\n%s", want, s)
		}
	}
	if strings.Index(s, a) > strings.Index(s, b) {
		t.Errorf("running lease not listed first:\n%s", s)
	}
	if !strings.Contains(s, "ESTIMATES") || !strings.Contains(s, "default") {
		t.Errorf("no estimates section for the queued project:\n%s", s)
	}

	// After a recorded peak the project's figure is learned, and the command shows it and its source.
	if err := q.Release(a, 3<<30); err != nil {
		t.Fatal(err)
	}
	q.Release(b, 0)
	out.Reset()
	if code := Main("test", []string{"queue"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	s = out.String()
	learned := config.FormatSize(q.Estimate("wavego", core.KindPackage, "stack", 0))
	for _, want := range []string{"nothing runs or waits", "ESTIMATES", "PROJECT", "wavego", "package", learned, "learned from 1 session", "3G"} {
		if !strings.Contains(s, want) {
			t.Errorf("output lacks %q:\n%s", want, s)
		}
	}
}

func TestQueueCommandShowsPause(t *testing.T) {
	home := t.TempDir()
	t.Setenv("WAVEGO_HOME", home)
	t.Setenv("WAVEGO_CONFIG", filepath.Join(home, "none.toml"))
	mi := filepath.Join(home, "meminfo")
	os.WriteFile(mi, []byte("MemTotal: 33554432 kB\nMemAvailable: 16777216 kB\n"), 0o644)
	t.Setenv(mem.MeminfoEnv, mi)

	q, err := queue.Open(home, config.Default().Memory, mem.NewProbe())
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	until := time.Now().Add(time.Hour).Truncate(time.Second)
	if err := q.Pause(until, "rate limit seen by wgo1-r1"); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if code := Main("test", []string{"queue"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	want := "paused until " + until.Local().Format(time.RFC3339)
	if s := out.String(); !strings.Contains(s, want) || !strings.Contains(s, "rate limit seen by wgo1-r1") {
		t.Fatalf("output lacks the pause (%q):\n%s", want, s)
	}
}

func TestPrintPause(t *testing.T) {
	now := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)
	var b bytes.Buffer
	printPause(&b, now.Add(15*time.Minute), "rate limit", now)
	if s := b.String(); !strings.Contains(s, "(in 15m0s): rate limit") {
		t.Fatalf("got %q", s)
	}
}

func TestQueueCommandShowsServicesAndClass(t *testing.T) {
	home := t.TempDir()
	t.Setenv("WAVEGO_HOME", home)
	t.Setenv("WAVEGO_CONFIG", filepath.Join(home, "none.toml"))
	mi := filepath.Join(home, "meminfo")
	os.WriteFile(mi, []byte("MemTotal: 33554432 kB\nMemAvailable: 16777216 kB\n"), 0o644)
	t.Setenv(mem.MeminfoEnv, mi)

	q, err := queue.Open(home, config.Default().Memory, mem.NewProbe())
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	q.Enqueue(core.LeaseRequest{RunID: "wgo1-r1", Project: "wavego", Pkg: "1.1", Kind: core.KindPackage, Estimate: 2 << 30, Class: core.ClassBare})
	q.Enqueue(core.LeaseRequest{RunID: "wgo1-r1", Project: "wavego", Pkg: "1.2", Kind: core.KindPackage, Estimate: 6 << 30, Class: "svc:db,redis"})
	var out, errb bytes.Buffer
	if code := Main("test", []string{"queue"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	s := out.String()
	for _, want := range []string{"SERVICES", "CLASS", "svc:db,redis", "db,redis", "bare", "default (memory.bare_estimate)"} {
		if !strings.Contains(s, want) {
			t.Errorf("output lacks %q:\n%s", want, s)
		}
	}
}
