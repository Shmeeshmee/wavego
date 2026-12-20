package dockerx

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// Tails of a container's log: what Logs reads when asked for nothing, and the most it ever reads.
const (
	DefaultTail = 300
	MaxTail     = 2000
)

// inspectFormat prints one tab-separated line per container: id, name, service, project, image, state,
// health, restarts, exit code, start time.
var inspectFormat = strings.Join([]string{
	"{{.Id}}",
	"{{.Name}}",
	fmt.Sprintf("{{index .Config.Labels %q}}", serviceLabel),
	fmt.Sprintf("{{index .Config.Labels %q}}", projectLabel),
	"{{.Config.Image}}",
	"{{.State.Status}}",
	"{{if .State.Health}}{{.State.Health.Status}}{{end}}",
	"{{.RestartCount}}",
	"{{.State.ExitCode}}",
	"{{.State.StartedAt}}",
}, "\t")

// Containers lists the containers, running or stopped, of the compose projects of a worktree (the main
// checkout's never among them), sorted by project, service and name. Without the docker command it answers
// nothing and no error.
func (d *docker) Containers(worktree, mainCheckout string) ([]core.Container, error) {
	if !d.present() || worktree == "" {
		return nil, nil
	}
	projects := d.Projects(worktree, mainCheckout)
	ours := map[string]bool{}
	var ids []string
	var errs []error
	for _, p := range projects {
		ours[p] = true
		got, err := d.lines("ps", "-aq", "--filter", filter(p))
		if err != nil {
			errs = append(errs, err)
			continue
		}
		ids = append(ids, got...)
	}
	if len(ids) == 0 {
		return nil, errors.Join(errs...)
	}
	rows, err := d.lines(append([]string{"inspect", "--format", inspectFormat}, ids...)...)
	if err != nil {
		return nil, errors.Join(append(errs, err)...)
	}
	seen := map[string]bool{}
	var out []core.Container
	var running []string
	for _, row := range rows {
		c, ok := ParseInspect(row)
		// The filter asked Docker for these projects only; a row of any other project is still left out.
		if !ok || !ours[c.Project] || seen[c.ID] {
			continue
		}
		seen[c.ID] = true
		out = append(out, c)
		if c.State == "running" {
			running = append(running, c.ID)
		}
	}
	if len(running) > 0 {
		mem, err := d.lines(append([]string{"stats", "--no-stream", "--format", "{{.ID}}\t{{.MemUsage}}"}, running...)...)
		if err != nil {
			errs = append(errs, err)
		}
		for _, r := range mem {
			id, usage, _ := strings.Cut(r, "\t")
			used, _, _ := strings.Cut(usage, "/")
			id = strings.TrimSpace(id)
			for i := range out {
				if id != "" && strings.HasPrefix(out[i].ID, id) {
					out[i].MemBytes = ParseSize(used)
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Project != b.Project {
			return a.Project < b.Project
		}
		if a.Service != b.Service {
			return a.Service < b.Service
		}
		return a.Name < b.Name
	})
	return out, errors.Join(errs...)
}

// ParseInspect reads one line of the inspect format above; false when it has not the ten fields or no id.
func ParseInspect(row string) (core.Container, bool) {
	f := strings.Split(row, "\t")
	if len(f) != 10 || strings.TrimSpace(f[0]) == "" {
		return core.Container{}, false
	}
	for i := range f {
		f[i] = strings.TrimSpace(f[i])
		if f[i] == "<no value>" {
			f[i] = ""
		}
	}
	c := core.Container{
		ID: f[0], Name: strings.TrimPrefix(f[1], "/"), Service: f[2], Project: f[3], Image: f[4],
		State: f[5], Health: f[6],
	}
	c.Restarts, _ = strconv.Atoi(f[7])
	c.ExitCode, _ = strconv.Atoi(f[8])
	if t, err := time.Parse(time.RFC3339Nano, f[9]); err == nil && t.Year() > 1 {
		c.StartedAt = t.UTC()
	}
	return c, true
}

// ClampTail is the tail Logs reads for a request of n lines: DefaultTail for none, at most MaxTail.
func ClampTail(n int) int {
	switch {
	case n <= 0:
		return DefaultTail
	case n > MaxTail:
		return MaxTail
	}
	return n
}

// Logs returns the last tail lines of a container's log (DefaultTail when tail is 0, never more than MaxTail),
// its output and error streams put back in the order Docker recorded them.
func (d *docker) Logs(containerID string, tail int) ([]byte, error) {
	if containerID == "" || strings.HasPrefix(containerID, "-") || strings.ContainsAny(containerID, " \t\n/") {
		return nil, fmt.Errorf("dockerx: %q is not a container id", containerID)
	}
	if !d.present() {
		return nil, errors.New("dockerx: the docker command is not on the path")
	}
	tail = ClampTail(tail)
	out, stderr, code, err := d.docker("logs", "--timestamps", "--tail", strconv.Itoa(tail), containerID)
	if err == nil && code != 0 {
		err = fmt.Errorf("exit %d: %s", code, strings.TrimSpace(stderr))
	}
	if err != nil {
		return nil, fmt.Errorf("docker logs %s failed (%v); check that the Docker daemon is running", containerID, err)
	}
	return MergeLogs(out, stderr, tail), nil
}

type stamped struct {
	t    time.Time
	text string
}

func splitStamped(s string) []stamped {
	var out []stamped
	for _, l := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if l == "" {
			continue
		}
		ts, rest, ok := strings.Cut(l, " ")
		t, err := time.Parse(time.RFC3339Nano, ts)
		if !ok || err != nil {
			// A line without a time stamp goes with the line before it.
			var prev time.Time
			if len(out) > 0 {
				prev = out[len(out)-1].t
			}
			out = append(out, stamped{prev, l})
			continue
		}
		out = append(out, stamped{t, rest})
	}
	return out
}

// MergeLogs puts the output and error streams of `docker logs --timestamps` back into one log in time order,
// drops the time stamps and keeps the last tail lines.
func MergeLogs(stdout, stderr string, tail int) []byte {
	all := append(splitStamped(stdout), splitStamped(stderr)...)
	sort.SliceStable(all, func(i, j int) bool { return all[i].t.Before(all[j].t) })
	if tail > 0 && len(all) > tail {
		all = all[len(all)-tail:]
	}
	var b strings.Builder
	for _, l := range all {
		b.WriteString(l.text)
		b.WriteByte('\n')
	}
	return []byte(b.String())
}
