package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/dockerx"
	"github.com/Shmeeshmee/wavego/internal/shared"
)

const sharedConfig = `{"services":{"db":{"image":"postgres:16","ports":[{"target":5432}]}}}`

func put(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

// v2.35 SPEC H5: doctor checks the file, the Compose version and the commands.
func TestDoctorShared(t *testing.T) {
	const conf = "# shared: db\n# create: scripts/db.sh create {name}\n# drop: dropper {name}\n"
	for name, c := range map[string]struct {
		conf    string
		version string
		mod     func(*testing.T, *doctorEnv)
		level   string
		want    string
	}{
		"ok":          {conf: conf, version: "2.24.6", level: levelOK, want: "the packages of a run share db; found the commands of create, drop"},
		"no commands": {conf: "# shared: db\n", version: "2.24.6", level: levelOK, want: "it has no commands"},
		"bad line":    {conf: "# shared: db\n# colour: red\n", level: levelFailed, want: ".wavego/services.conf: line 2: unknown key"},
		"bad service": {conf: "# shared: cache\n", level: levelFailed, want: `unknown service "cache"`},
		"nothing":     {conf: "# only a note\n", level: levelWarning, want: "shares nothing"},
		"old compose": {conf: conf, version: "2.23.0", level: levelWarning, want: "need Docker Compose 2.24 or newer"},
		"no script": {conf: conf, version: "2.24.6", level: levelFailed, want: "the create command needs scripts/db.sh",
			mod: func(t *testing.T, e *doctorEnv) {
				if err := os.Remove(filepath.Join(e.Dir, "scripts/db.sh")); err != nil {
					t.Fatal(err)
				}
			}},
		"no program": {conf: conf, version: "2.24.6", level: levelFailed, want: "the drop command needs dropper",
			mod: func(_ *testing.T, e *doctorEnv) {
				e.LookPath = func(n string) (string, error) {
					if n == "dropper" {
						return "", errors.New("not found")
					}
					return "/usr/bin/" + n, nil
				}
			}},
		"session mode": {conf: conf, level: levelWarning, want: "containers.mode = session",
			mod: func(_ *testing.T, e *doctorEnv) { e.Cfg.Containers.Mode = "session" }},
		"no docker": {conf: conf, level: levelWarning, want: "Docker does not answer",
			mod: func(_ *testing.T, e *doctorEnv) { e.Docker = func() bool { return false } }},
	} {
		t.Run(name, func(t *testing.T) {
			env, r := okEnv(t)
			r.On("docker compose version", core.Response{Stdout: c.version + "\n"})
			r.On("docker compose --profile", core.Response{Stdout: sharedConfig})
			r.On("docker compose config --services", core.Response{Stdout: "db\n"})
			put(t, filepath.Join(env.Dir, "compose.yaml"), "services:\n  db:\n    image: postgres:16\n", 0o644)
			put(t, filepath.Join(env.Dir, ".wavego/services.conf"), c.conf, 0o644)
			put(t, filepath.Join(env.Dir, "scripts/db.sh"), "#!/bin/sh\n", 0o755)
			if c.mod != nil {
				c.mod(t, &env)
			}
			if l := lineOf(t, doctor(env), "shared"); l.Level != c.level || !strings.Contains(l.Text, c.want) {
				t.Errorf("got %+v\nwant %s %s", l, c.level, c.want)
			}
		})
	}
	env, _ := okEnv(t)
	for _, l := range doctor(env) {
		if l.Item == "shared" {
			t.Errorf("a line without the file: %+v", l)
		}
	}
}

func TestMissingProgram(t *testing.T) {
	root := t.TempDir()
	put(t, filepath.Join(root, "run.sh"), "", 0o755)
	put(t, filepath.Join(root, "plain.sh"), "", 0o644)
	look := func(n string) (string, error) {
		if n == "sh" || n == "make" {
			return "/bin/" + n, nil
		}
		return "", errors.New("not found")
	}
	for line, want := range map[string]string{
		"./run.sh create {name}": "", "./plain.sh": "./plain.sh", "sh plain.sh {name}": "", "sh gone.sh": "gone.sh",
		"A=1 make db": "", "psql -c x": "psql", "$TOOL create": "", "cd x && y": "", "sh -c 'x'": "", "(psql)": "",
	} {
		if got := missingProgram(root, line, look); got != want {
			t.Errorf("%s: %q, want %q", line, got, want)
		}
	}
}

func TestInitServices(t *testing.T) {
	dir := doctorRepoDir(t, "feat/x")
	put(t, filepath.Join(dir, "sub", "a"), "", 0o644)
	t.Chdir(filepath.Join(dir, "sub"))
	r := &core.FakeRunner{}
	r.On("docker compose --profile", core.Response{Stdout: sharedConfig})
	old := initDocker
	initDocker = func() core.Docker {
		return dockerx.NewWith(r, func(n string) (string, error) { return "/usr/bin/" + n, nil })
	}
	t.Cleanup(func() { initDocker = old })

	for _, args := range [][]string{{"init"}, {"init", "docs/demo", "--services"}, {"init", "--services", "--title", "T"}} {
		if _, _, code := run(t, args...); code != core.ExitUsage {
			t.Errorf("%v: exit %d", args, code)
		}
	}
	out, errOut, code := run(t, "init", "--services")
	if code != 0 || !strings.Contains(out, "It shares db.") || !strings.Contains(out, "scripts/test-services.sh") {
		t.Fatalf("exit %d: %s%s", code, out, errOut)
	}
	data, err := os.ReadFile(filepath.Join(dir, ".wavego", "services.conf")) // the root, not the folder it ran in
	if err != nil {
		t.Fatal(err)
	}
	if _, err := shared.Parse(data, []string{"db"}); err != nil {
		t.Errorf("%v\n%s", err, data)
	}
	if _, errOut, code := run(t, "init", "--services"); code == 0 || !strings.Contains(errOut, "already exists") {
		t.Errorf("second: exit %d: %s", code, errOut)
	}
}
