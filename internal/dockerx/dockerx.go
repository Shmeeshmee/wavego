// Package dockerx starts, finds, stops and removes the compose projects of a worktree.
package dockerx

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

const (
	projectLabel = "com.docker.compose.project"
	workdirLabel = "com.docker.compose.project.working_dir"
	callTimeout  = 2 * time.Minute
)

// New returns the Docker of this machine, run through the docker command on the path.
func New() core.Docker { return NewWith(core.ExecRunner{}, exec.LookPath) }

// NewWith returns a Docker that runs docker through r and finds it with lookPath; tests pass fakes.
func NewWith(r core.Runner, lookPath func(string) (string, error)) core.Docker {
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	return &docker{run: r, lookPath: lookPath}
}

type docker struct {
	run      core.Runner
	lookPath func(string) (string, error)
}

// ProjectName is the compose project named after a folder: its base name, lowercased, dots turned into dashes.
func ProjectName(dir string) string {
	return strings.ReplaceAll(strings.ToLower(filepath.Base(filepath.Clean(dir))), ".", "-")
}

// Available reports whether the docker command is on the path and its daemon answers.
func (d *docker) Available() bool {
	if _, err := d.lookPath("docker"); err != nil {
		return false
	}
	_, _, code, err := d.docker("info", "--format", "{{.ServerVersion}}")
	return err == nil && code == 0
}

func (d *docker) present() bool {
	_, err := d.lookPath("docker")
	return err == nil
}

func (d *docker) docker(args ...string) (string, string, int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	return d.run.Run(ctx, "", "docker", args...)
}

// lines runs docker and returns its non-empty output lines; a failing call is an error.
func (d *docker) lines(args ...string) ([]string, error) {
	out, stderr, code, err := d.docker(args...)
	if err == nil && code != 0 {
		err = fmt.Errorf("exit %d: %s", code, strings.TrimSpace(stderr))
	}
	if err != nil {
		return nil, fmt.Errorf("docker %s failed (%v); check that the Docker daemon is running", strings.Join(args, " "), err)
	}
	var res []string
	for _, l := range strings.Split(out, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			res = append(res, l)
		}
	}
	return res, nil
}

// Projects returns the compose projects of worktree: the one named after its folder, plus every project whose
// containers Docker recorded as started from the worktree or a folder inside it. The main checkout's project,
// by name or by recorded folder, is never in the list, and neither is a run's shared services project, which is
// started from the run checkout and has a life of its own (UpProject, RemoveProject).
func (d *docker) Projects(worktree, mainCheckout string) []string {
	if !d.present() || worktree == "" {
		return nil
	}
	wt := filepath.Clean(worktree)
	mainP, mainDir := "", ""
	if mainCheckout != "" {
		mainDir = filepath.Clean(mainCheckout)
		mainP = ProjectName(mainDir)
	}
	set := map[string]bool{ProjectName(wt): true}
	ofMain, ofRun := map[string]bool{}, map[string]bool{}
	format := fmt.Sprintf("{{.Label %q}}\t{{.Label %q}}\t{{.Label %q}}", projectLabel, workdirLabel, configFilesLabel)
	rows, _ := d.lines("ps", "-a", "--format", format)
	for _, row := range rows {
		proj, rest, _ := strings.Cut(row, "\t")
		dir, files, _ := strings.Cut(rest, "\t")
		proj, dir = strings.TrimSpace(proj), strings.TrimSpace(dir)
		if proj == "" || dir == "" {
			continue
		}
		if hasSharedOverride(files) {
			ofRun[proj] = true
		}
		dir = filepath.Clean(dir)
		if mainDir != "" && dir == mainDir {
			ofMain[proj] = true
		}
		if dir == wt || strings.HasPrefix(dir, wt+string(filepath.Separator)) {
			set[proj] = true
		}
	}
	var out []string
	for p := range set {
		if p == "" || p == mainP || ofMain[p] || ofRun[p] {
			continue
		}
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

func filter(project string) string { return "label=" + projectLabel + "=" + project }

// Stop stops the running containers of the worktree's projects; it never removes anything.
func (d *docker) Stop(worktree, mainCheckout string) (int, error) {
	if !d.present() {
		return 0, nil
	}
	count := 0
	var errs []error
	for _, p := range d.Projects(worktree, mainCheckout) {
		ids, err := d.lines("ps", "-q", "--filter", filter(p))
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if len(ids) == 0 {
			continue
		}
		if _, err := d.lines(append([]string{"stop"}, ids...)...); err != nil {
			errs = append(errs, err)
			continue
		}
		count += len(ids)
	}
	return count, errors.Join(errs...)
}

// Remove removes the containers, then the networks, then the volumes of the worktree's projects, by label.
func (d *docker) Remove(worktree, mainCheckout string) (int, int, int, error) {
	if !d.present() {
		return 0, 0, 0, nil
	}
	var c, n, v int
	var errs []error
	step := func(list, remove []string, p string) int {
		ids, err := d.lines(append(list, "--filter", filter(p))...)
		if err != nil {
			errs = append(errs, err)
			return 0
		}
		if len(ids) == 0 {
			return 0
		}
		if _, err := d.lines(append(remove, ids...)...); err != nil {
			errs = append(errs, err)
			return 0
		}
		return len(ids)
	}
	for _, p := range d.Projects(worktree, mainCheckout) {
		c += step([]string{"ps", "-aq"}, []string{"rm", "-f"}, p)
		n += step([]string{"network", "ls", "-q"}, []string{"network", "rm"}, p)
		v += step([]string{"volume", "ls", "-q"}, []string{"volume", "rm"}, p)
	}
	return c, n, v, errors.Join(errs...)
}

// Bytes returns the memory in use by the running containers of the worktree's projects; 0 when unknown.
func (d *docker) Bytes(worktree, mainCheckout string) int64 {
	if !d.present() {
		return 0
	}
	var ids []string
	for _, p := range d.Projects(worktree, mainCheckout) {
		got, err := d.lines("ps", "-q", "--filter", filter(p))
		if err == nil {
			ids = append(ids, got...)
		}
	}
	if len(ids) == 0 {
		return 0
	}
	rows, err := d.lines(append([]string{"stats", "--no-stream", "--format", "{{.MemUsage}}"}, ids...)...)
	if err != nil {
		return 0
	}
	var total int64
	for _, r := range rows {
		used, _, _ := strings.Cut(r, "/")
		total += ParseSize(used)
	}
	return total
}

var units = []struct {
	suffix string
	mult   float64
}{
	{"KiB", 1 << 10}, {"MiB", 1 << 20}, {"GiB", 1 << 30}, {"TiB", 1 << 40},
	{"kB", 1e3}, {"KB", 1e3}, {"MB", 1e6}, {"GB", 1e9}, {"TB", 1e12}, {"B", 1},
}

// ParseSize reads a size as docker stats prints it ("12.5MiB", "1.2GB", "512B"); 0 when it cannot.
func ParseSize(s string) int64 {
	s = strings.TrimSpace(s)
	for _, u := range units {
		if num, ok := strings.CutSuffix(s, u.suffix); ok {
			f, err := strconv.ParseFloat(strings.TrimSpace(num), 64)
			if err != nil || f < 0 {
				return 0
			}
			return int64(f * u.mult)
		}
	}
	return 0
}

const serviceLabel = "com.docker.compose.service"

// Services returns the compose services that have a container, running or stopped, in the worktree's
// projects: the services a session started there. Sorted, each once; nil without the docker command.
func (d *docker) Services(worktree, mainCheckout string) ([]string, error) {
	if !d.present() {
		return nil, nil
	}
	set := map[string]bool{}
	var errs []error
	for _, p := range d.Projects(worktree, mainCheckout) {
		rows, err := d.lines("ps", "-a", "--filter", filter(p), "--format", fmt.Sprintf("{{.Label %q}}", serviceLabel))
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, r := range rows {
			set[r] = true
		}
	}
	return sortedKeys(set), errors.Join(errs...)
}

// ComposeFiles are the names of a compose file, in the order docker compose looks for them.
var ComposeFiles = []string{"compose.yaml", "compose.yml", "docker-compose.yml", "docker-compose.yaml"}

// ComposeServices returns the service names of the compose file in dir, sorted; nil when dir has none. It
// asks `docker compose config --services`, which also reads the override file and includes; without the
// docker command, or when that fails, it reads the top-level services: of the file and its override itself.
func (d *docker) ComposeServices(dir string) ([]string, error) {
	file := ""
	for _, f := range ComposeFiles {
		if st, err := os.Stat(filepath.Join(dir, f)); err == nil && !st.IsDir() {
			file = f
			break
		}
	}
	if file == "" {
		return nil, nil
	}
	if d.present() {
		ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
		out, _, code, err := d.run.Run(ctx, dir, "docker", "compose", "config", "--services")
		cancel()
		if err == nil && code == 0 {
			set := map[string]bool{}
			for _, l := range strings.Split(out, "\n") {
				if l = strings.TrimSpace(l); l != "" {
					set[l] = true
				}
			}
			if len(set) > 0 {
				return sortedKeys(set), nil
			}
		}
	}
	set := map[string]bool{}
	ext := filepath.Ext(file)
	for _, f := range []string{file, strings.TrimSuffix(file, ext) + ".override" + ext} {
		data, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			if f == file {
				return nil, fmt.Errorf("read %s: %w", filepath.Join(dir, f), err)
			}
			continue
		}
		for _, s := range ParseComposeServices(data) {
			set[s] = true
		}
	}
	out := sortedKeys(set)
	if out == nil {
		out = []string{}
	}
	return out, nil
}

// ParseComposeServices returns the keys of the top-level services: mapping of a compose file, in file order.
// It reads only as much YAML as that needs: block mappings, comments and quoted keys.
func ParseComposeServices(data []byte) []string {
	var out []string
	in, indent := false, -1
	for _, raw := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		line := strings.TrimRight(raw, " \t")
		t := strings.TrimLeft(line, " ")
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		lead := len(line) - len(t)
		if lead == 0 {
			key, _, _ := strings.Cut(t, ":")
			in = strings.Trim(strings.TrimSpace(key), `"'`) == "services" && strings.Contains(t, ":")
			indent = -1
			continue
		}
		if !in {
			continue
		}
		if indent < 0 {
			indent = lead
		}
		if lead != indent || strings.HasPrefix(t, "- ") {
			continue
		}
		key, _, ok := strings.Cut(t, ":")
		if !ok {
			continue
		}
		if key = strings.Trim(strings.TrimSpace(key), `"'`); key != "" {
			out = append(out, key)
		}
	}
	return out
}

func sortedKeys(set map[string]bool) []string {
	var out []string
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
