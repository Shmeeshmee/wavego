package shared

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

const example = `# What the packages of a run can share.
# shared: db cache

# env: DATABASE_URL=postgres://app:app@127.0.0.1:{port:db:5432}/{name}
# env: CACHE_URL=redis://127.0.0.1:{port:cache:6379}
# env: CACHE_PREFIX={name}:
# create: scripts/test-db.sh create {name}
# drop: scripts/test-db.sh drop {name}
# prepare: scripts/test-db.sh template
`

var composed = []string{"cache", "db", "web"}

func TestParseEveryKey(t *testing.T) {
	want := File{
		Shared: []string{"db", "cache"},
		Env: []string{"DATABASE_URL=postgres://app:app@127.0.0.1:{port:db:5432}/{name}",
			"CACHE_URL=redis://127.0.0.1:{port:cache:6379}", "CACHE_PREFIX={name}:"},
		Create: "scripts/test-db.sh create {name}", Drop: "scripts/test-db.sh drop {name}", Prepare: "scripts/test-db.sh template",
		compose: composed,
	}
	for what, text := range map[string]string{
		"as written":   example,
		"CRLF and BOM": "\ufeff" + strings.ReplaceAll(example, "\n", "\r\n"),
	} {
		f, err := Parse([]byte(text), composed)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if !reflect.DeepEqual(*f, want) {
			t.Errorf("%s:\n%+v, want\n%+v", what, *f, want)
		}
	}
}

func TestParseAccepts(t *testing.T) {
	for _, text := range []string{
		"", "# only a comment\n",
		"# env: U={port:db:1}\n# shared: db\n", // the order is free
		"#shared:db,cache;db\n",
		"# shared: db\n# env: J={\"a\": 1}\n# env: EMPTY=\n",
		"# shared: db\n# create: f() { echo ${name} $HOME; }; f {name}\n",
	} {
		if _, err := Parse([]byte(text), composed); err != nil {
			t.Errorf("%q: %v", text, err)
		}
	}
	if f, err := Parse([]byte("# shared: other\n"), nil); err != nil || !reflect.DeepEqual(f.Shared, []string{"other"}) {
		t.Errorf("compose services not known: %+v %v", f, err)
	}
}

func TestParseErrorsNameTheLine(t *testing.T) {
	for _, c := range []struct{ text, line, has string }{
		{"\n# shard: db\n", "line 2", `unknown key "shard"`},
		{"# shared: db\nenv: A=1\n", "line 2", "does not start with #"},
		{"# shared:\n", "line 1", "no value"},
		{"# shared: ,\n", "line 1", "no service"},
		{"# shared: db mail\n", "line 1", `unknown service "mail"`},
		{"# shared: all\n", "line 1", `"all"`},
		{"# shared: own:db\n", "line 1", `"own:db"`},
		{"# shared: db\n# shared: cache\n", "line 2", "the first is on line 1"},
		{"# shared: db\n# env: A\n", "line 2", "NAME=value"},
		{"# shared: db\n# env: A-B=1\n", "line 2", "NAME=value"},
		{"# shared: db\n# env: A=1\n# env: A=2\n", "line 3", "a second env A (the first is on line 2)"},
		{"# shared: db\n# env: A={nam}\n", "line 2", "unknown placeholder {nam}"},
		{"# shared: db\n# env: A={name:x}\n", "line 2", "unknown placeholder {name:x}"},
		{"# shared: db\n# env: A={port:db}\n", "line 2", "{port:db}: not a port"},
		{"# shared: db\n# env: A={port:db:x}\n", "line 2", "not a port"},
		{"# shared: db\n# env: A={port:db:70000}\n", "line 2", "not a port"},
		{"# env: A={port:web:80}\n# shared: db\n", "line 1", `"web", which is not shared`},
		{"# shared: db\n# create: make {pkg}\n", "line 2", "unknown placeholder {pkg}"},
		{"# shared: db\n# drop: a\n# drop: b\n", "line 3", "the first is on line 2"},
		{"# shared: db\n# drop: x {port:db:5432}\n", "line 2", "only works in an env line"},
		{"# shared: db\n# prepare: x {name}\n", "line 2", "once for the whole run"},
		{"# a comment\n# env: A=1\n# create: x\n", "line 2", "# shared:"},
	} {
		_, err := Parse([]byte(c.text), composed)
		if err == nil || !strings.HasPrefix(err.Error(), c.line+":") || !strings.Contains(err.Error(), c.has) {
			t.Errorf("%q: %v, want %s and %q", c.text, err, c.line, c.has)
		}
	}
}

func TestName(t *testing.T) {
	for _, c := range []struct {
		prefix string
		pkg    core.PackageID
		want   string
	}{
		{"x1", "1.1", "wgo_x1_1_1"},
		{"x1", "1.10", "wgo_x1_1_10"},
		{"x1", "11", "wgo_x1_11"},
		{"My-App", "1.1", "wgo_my_app_1_1"},
	} {
		if got := Name(c.prefix, c.pkg); got != c.want {
			t.Errorf("Name(%q, %q) = %q, want %q", c.prefix, c.pkg, got, c.want)
		}
	}
	form := regexp.MustCompile(`^wgo_[a-z0-9_]{1,44}$`)
	long := strings.Repeat("long-prefix-", 8)
	for _, prefix := range []string{"x1", "", "x'; $(id)", strings.Repeat("p", 40), long, long + "b"} {
		seen := map[string]core.PackageID{}
		for _, pkg := range []core.PackageID{"1.1", "1.10", "11", "1-1", "1_1", "a", "A", "é", "è", "$x", "join-1", "batch-1",
			core.PackageID(strings.Repeat("9", 60)), core.PackageID(strings.Repeat("9", 61))} {
			got := Name(prefix, pkg)
			if !form.MatchString(got) {
				t.Errorf("Name(%q, %q) = %q", prefix, pkg, got)
			}
			if other, ok := seen[got]; ok {
				t.Errorf("prefix %q: %q and %q are both %q", prefix, other, pkg, got)
			}
			seen[got] = pkg
			if again := Name(prefix, pkg); again != got {
				t.Errorf("Name(%q, %q) changes: %q, %q", prefix, pkg, got, again)
			}
		}
	}
	if Name(long, "1.1") == Name(long+"b", "1.1") {
		t.Error("two long prefixes that are cut give one name")
	}
}

func TestVars(t *testing.T) {
	f, err := Parse([]byte(example+"# env: AUTH=$SHARED_TEST_USER:${SHARED_TEST_PASS}@{name} costs 5$\n"), composed)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHARED_TEST_USER", "app")
	t.Setenv("SHARED_TEST_PASS", "{name}$HOME") // not read again
	port := func(service string, port int) (int, error) {
		return map[string]int{"db:5432": 41001, "cache:6379": 41002}[fmt.Sprintf("%s:%d", service, port)], nil
	}
	got, err := f.Vars("wgo_x1_1_1", port)
	want := []string{"DATABASE_URL=postgres://app:app@127.0.0.1:41001/wgo_x1_1_1", "CACHE_URL=redis://127.0.0.1:41002",
		"CACHE_PREFIX=wgo_x1_1_1:", "AUTH=app:{name}$HOME@wgo_x1_1_1 costs 5$"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%q %v, want %q", got, err, want)
	}

	down := errors.New("not up")
	if _, err := f.Vars("n", func(string, int) (int, error) { return 0, down }); !errors.Is(err, down) ||
		!strings.Contains(err.Error(), "DATABASE_URL") {
		t.Errorf("port error: %v", err)
	}
	os.Unsetenv("SHARED_TEST_PASS") // t.Setenv puts it back
	if _, err := f.Vars("n", port); err == nil || !strings.Contains(err.Error(), "env AUTH uses $SHARED_TEST_PASS") {
		t.Errorf("variable that is not set: %v", err)
	}
}

func TestCommand(t *testing.T) {
	f := &File{Create: "scripts/db.sh create {name} $USER ${name} && echo {name}"}
	if got := f.Command(f.Create, "wgo_x1_1_1"); got != "scripts/db.sh create wgo_x1_1_1 $USER ${name} && echo wgo_x1_1_1" {
		t.Error(got)
	}
}

func TestUses(t *testing.T) {
	f, err := Parse([]byte("# shared: db cache\n"), []string{"cache", "db", "mail", "web"})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ services, shared, own string }{
		{"", "", ""},
		{"none", "", ""},
		{"db", "db", ""},
		{"web db cache", "cache db", "web"},
		{"own:db", "", "db"},
		{"own:db cache", "cache", "db"},
		{"db own:db", "", "db"},
		{"all", "cache db", "mail web"},
		{"all own:db", "cache", "db mail web"},
	} {
		shared, own := f.Uses(strings.Fields(c.services))
		if strings.Join(shared, " ") != c.shared || strings.Join(own, " ") != c.own {
			t.Errorf("%q: shared %q own %q, want %q and %q", c.services, shared, own, c.shared, c.own)
		}
	}
}

func TestLoad(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir()) // no docker: the compose file is read as text
	root := t.TempDir()
	if f, err := Load(root); f != nil || err != nil {
		t.Fatalf("no file: %+v %v", f, err)
	}
	write := func(name, text string) {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(Path, example)
	if _, err := Load(root); err == nil || !strings.Contains(err.Error(), "services.conf: line 2") {
		t.Fatalf("no compose file: %v", err)
	}
	write("compose.yaml", "services:\n  db:\n    image: a\n  cache:\n    image: b\n  web:\n    image: c\n")
	f, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if shared, own := f.Uses([]string{"all"}); !reflect.DeepEqual(shared, []string{"cache", "db"}) || !reflect.DeepEqual(own, []string{"web"}) {
		t.Fatalf("all: %q %q", shared, own)
	}
}
