package sched

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// The saved containers of a package that did not end done (v1.5 SPEC §8, INTERFACES §6).
const (
	ContainersDir  = "containers"      // in the package folder
	ContainersFile = "containers.json" // a JSON array of core.Container
	SavedLogLines  = 500               // the last lines of each container's log
)

// saveContainers writes, before a package's containers are stopped, the list of its worktree's containers
// and the last SavedLogLines lines of each one's log into <pkg dir>/containers/. A worktree without
// containers writes nothing; a failure is a warning in the log, never a failure of the package.
func (r *runner) saveContainers(id core.PackageID, wt string) {
	cs, err := r.d.Docker.Containers(wt, r.root)
	if err != nil {
		r.log.Warn("list the containers of a worktree failed", "worktree", wt, "err", err)
		return
	}
	if len(cs) == 0 {
		return
	}
	dir := filepath.Join(r.run.PkgDir(id), ContainersDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		r.log.Warn("create the containers folder failed", "dir", dir, "err", err)
		return
	}
	b, err := json.MarshalIndent(cs, "", "  ")
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, ContainersFile), b, 0o644)
	}
	if err != nil {
		r.log.Warn("write the saved containers failed", "dir", dir, "err", err)
		return
	}
	used := map[string]int{}
	for _, c := range cs {
		log, err := r.d.Docker.Logs(c.ID, SavedLogLines)
		if err != nil {
			r.log.Warn("read a container's log failed", "container", c.Name, "err", err)
			continue
		}
		name := logName(c)
		used[name]++
		if k := used[name]; k > 1 {
			name = fmt.Sprintf("%s-%d", name, k)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".log"), lastLines(log, SavedLogLines), 0o644); err != nil {
			r.log.Warn("write a container's log failed", "container", c.Name, "err", err)
		}
	}
}

// logName is the file name of a container's saved log, without .log: its compose service, else its name,
// made safe for a file name.
func logName(c core.Container) string {
	s := c.Service
	if s == "" {
		s = strings.TrimPrefix(c.Name, "/")
	}
	if s == "" {
		s = c.ID
	}
	s = strings.Map(func(ch rune) rune {
		if ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '-' || ch == '_' || ch == '.' {
			return ch
		}
		return '_'
	}, s)
	if strings.Trim(s, ".") == "" {
		s = "container"
	}
	return s
}

// lastLines returns the last n lines of b, each ending in a newline.
func lastLines(b []byte, n int) []byte {
	b = bytes.TrimRight(b, "\n")
	if len(b) == 0 {
		return nil
	}
	lines := bytes.Split(b, []byte("\n"))
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return append(bytes.Join(lines, []byte("\n")), '\n')
}
