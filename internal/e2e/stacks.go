package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/dockerx"
	"github.com/Shmeeshmee/wavego/internal/e2e/fakedocker"
)

// Stacks is the stand-in Docker of a harness (internal/e2e/fakedocker), with sessions that run commands.
type Stacks struct {
	h   *Harness
	Dir string // its state, and the files the sessions' scripts leave
}

// stacksClaude is the claude of a harness with Stacks: a session with a file <pkg>.sh in the folder of Stacks runs
// it first, in its worktree and environment and with its output in <pkg>.out, as a session runs commands with its
// Bash tool; then it is fakeclaude. A script that fails ends the session. When the session is told to end, what the
// script runs is told too.
const stacksClaude = `#!/bin/sh
s="$FAKEDOCKER_DIR/$WAVEGO_PKG.sh"
if [ -n "$WAVEGO_PKG" ] && [ -f "$s" ]; then
	trap 'trap "" TERM; kill -TERM 0; exit 143' TERM
	sh -eu "$s" >>"$FAKEDOCKER_DIR/$WAVEGO_PKG.out" 2>&1 &
	wait $! || exit 1
	trap - TERM
fi
exec "@FAKECLAUDE@" "$@"
`

// stacksAwait is the command await of the scripts: await <n> <start of a name> waits, for a minute and a half at
// most, until n files of the folder of Stacks have such a name.
const stacksAwait = `#!/bin/sh
i=0
while :; do
	n=0
	for f in "$FAKEDOCKER_DIR/$2"*; do [ -e "$f" ] && n=$((n + 1)); done
	[ "$n" -ge "$1" ] && exit 0
	i=$((i + 1))
	if [ "$i" -gt 1800 ]; then echo "await $1 $2: gave up"; exit 9; fi
	sleep 0.05
done
`

// Stacks puts the stand-in Docker first on PATH and lets sessions run scripts.
func (h *Harness) Stacks() *Stacks {
	h.T.Helper()
	d := &Stacks{h: h, Dir: filepath.Join(h.Root, "docker")}
	bin := filepath.Join(h.Root, "stacks-bin")
	h.WriteExecutable(filepath.Join(bin, "claude-stacks"), []byte(strings.Replace(stacksClaude, "@FAKECLAUDE@", h.Fakeclaude, 1)))
	h.WriteExecutable(filepath.Join(bin, "await"), []byte(stacksAwait))
	if err := os.MkdirAll(d.Dir, 0o755); err != nil {
		h.T.Fatal(err)
	}
	for i, kv := range h.Env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			h.Env[i] = "PATH=" + strings.Join([]string{filepath.Join(filepath.Dir(h.Wavego), "stacks"), bin, v}, string(os.PathListSeparator))
		}
		if strings.HasPrefix(kv, "WAVE_CLAUDE=") {
			h.Env[i] = "WAVE_CLAUDE=" + filepath.Join(bin, "claude-stacks")
		}
	}
	h.Env = append(h.Env, fakedocker.DirEnv+"="+d.Dir)
	return d
}

// Service sets how the containers of a compose service behave.
func (d *Stacks) Service(name string, s fakedocker.Service) {
	d.h.T.Helper()
	if err := fakedocker.Update(d.Dir, func(st *fakedocker.State) error { st.Services[name] = s; return nil }); err != nil {
		d.h.T.Fatal(err)
	}
}

// State is what Docker holds now; a call the stand-in did not know fails the test.
func (d *Stacks) State() *fakedocker.State {
	d.h.T.Helper()
	s, err := fakedocker.Read(d.Dir)
	if err != nil {
		d.h.T.Fatal(err)
	}
	if len(s.Unknown) > 0 {
		d.h.T.Errorf("e2e: calls the stand-in docker does not know: %q", s.Unknown)
	}
	return &s
}

// Session is the script a session of pkg runs before it is fakeclaude, in sh -eu.
func (d *Stacks) Session(pkg, script string) {
	d.h.T.Helper()
	d.h.write(filepath.Join(d.Dir, pkg+".sh"), script+"\n")
}

// Out is what the script of pkg printed so far.
func (d *Stacks) Out(pkg string) string {
	b, _ := os.ReadFile(filepath.Join(d.Dir, pkg+".out"))
	return string(b)
}

// Has says whether a script left the file name.
func (d *Stacks) Has(name string) bool {
	_, err := os.Stat(filepath.Join(d.Dir, name))
	return err == nil
}

// StackProject is the compose project of the worktree of pkg.
func StackProject(pkg string) string { return dockerx.ProjectName("repo-" + Prefix + "-" + pkg) }

// InDB is the command that runs script in the db container of pkg's worktree: it fails when that is not up and
// healthy, or is stopped before script ends.
func InDB(pkg, script string) string {
	return fmt.Sprintf("docker exec %s-db-1 sh -euc '%s'", StackProject(pkg), script)
}
