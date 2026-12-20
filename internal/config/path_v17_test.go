package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestInlineSizesAreEditableWithBounds(t *testing.T) {
	byKey := map[string]Setting{}
	for _, s := range Settings(Default()) {
		byKey[s.Key] = s
	}
	for key, want := range map[string][3]string{"run.inline_file": {"0", "1M", "12K"}, "run.inline_total": {"0", "4M", "60K"}} {
		s := byKey[key]
		if !s.Editable || s.Group != GroupSessions || s.Kind != "size" || s.Min != want[0] || s.Max != want[1] || s.Default != want[2] {
			t.Errorf("%s = %+v, want editable in %q from %s to %s, default %s", key, s, GroupSessions, want[0], want[1], want[2])
		}
	}
	for _, ok := range [][2]string{{"run.inline_file", "0"}, {"run.inline_file", "1M"}, {"run.inline_file", "20K"}, {"run.inline_total", "4M"}, {"run.inline_total", "0"}} {
		if err := Validate(ok[0], ok[1], 1<<30); err != nil {
			t.Errorf("Validate(%s, %s) = %v", ok[0], ok[1], err)
		}
	}
	for _, bad := range [][2]string{{"run.inline_file", "2M"}, {"run.inline_file", "lots"}, {"run.inline_total", "5M"}} {
		if err := Validate(bad[0], bad[1], 1<<30); err == nil || !strings.HasSuffix(err.Error(), ".") {
			t.Errorf("Validate(%s, %s) = %v, want a sentence", bad[0], bad[1], err)
		}
	}
}

func TestRunPathIsReadOnlyWithItsCommand(t *testing.T) {
	c := Default()
	c.Run.Path = []string{"/opt/go/bin", "/home/user/bin"}
	for _, s := range Settings(c) {
		if s.Key != "run.path" {
			continue
		}
		if s.Editable || s.Group != GroupReadOnly || !strings.Contains(s.How, "wavego path add") || s.Value != "/opt/go/bin, /home/user/bin" {
			t.Fatalf("run.path = %+v", s)
		}
		err := Validate("run.path", "/opt/go/bin", 0)
		if err == nil || !strings.Contains(err.Error(), "wavego path add") {
			t.Fatalf("Validate(run.path) = %v, want the command that changes it", err)
		}
		return
	}
	t.Fatal("run.path is not listed")
}

func TestSetWritesAListAndKeepsTheRest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	orig := "# my settings\n[run]\n# folders\npath = [\n  \"/opt/old\",\n] # tools\nmax = 3\n\n[memory]\nreserve = \"6G\" # keep\n"
	if err := os.WriteFile(path, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Set(path, map[string]string{"run.path": ListValue([]string{"/opt/go/bin", `/home/user/a "b"`})}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	want := strings.Replace(orig, "[\n  \"/opt/old\",\n]", `["/opt/go/bin", "/home/user/a \"b\""]`, 1)
	if string(b) != want {
		t.Fatalf("file =\n%s\nwant\n%s", b, want)
	}
	c, err := LoadFile(path)
	if err != nil || !slices.Equal(c.Run.Path, []string{"/opt/go/bin", `/home/user/a "b"`}) {
		t.Fatalf("loaded %v, %v", c.Run.Path, err)
	}
	if err := Set(path, map[string]string{"run.path": ListValue(nil)}); err != nil {
		t.Fatal(err)
	}
	if c, err := LoadFile(path); err != nil || len(c.Run.Path) != 0 {
		t.Fatalf("after emptying: %v, %v", c.Run.Path, err)
	}
	if err := Set(path, map[string]string{"run.path": ListValue([]string{"bin"})}); err == nil {
		t.Fatal("a relative folder was written")
	}
	if err := Set(path, map[string]string{"run.path": "/opt/go/bin"}); err == nil {
		t.Fatal("a bare string was taken for a list")
	}
}
