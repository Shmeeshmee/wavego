// Package fakedocker stands in for the docker command in the end-to-end tests: it answers the calls wavego and a
// session make (ps, inspect, stats, logs, stop, rm, exec, compose up and compose config) from containers it keeps in
// a file, $FAKEDOCKER_DIR/state.json. Nothing runs behind a container; a service can be slow to get healthy, or
// never be. A call it does not know fails and is recorded, so that a test notices it.
package fakedocker

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"text/template"
	"time"

	"github.com/Shmeeshmee/wavego/internal/dockerx"
)

// DirEnv names the folder of the state.
const DirEnv = "FAKEDOCKER_DIR"

// DataEnv names, for a command run by `docker exec`, the folder of the container's data: made with the container,
// kept when it is stopped, and removed with it.
const DataEnv = "FAKEDOCKER_DATA"

// The labels docker compose puts on a container.
const (
	projectLabel = "com.docker.compose.project"
	workdirLabel = "com.docker.compose.project.working_dir"
	serviceLabel = "com.docker.compose.service"
)

// poll is how often a waiting `compose up` looks again.
const poll = 20 * time.Millisecond

// Service is how the containers of a compose service behave.
type Service struct {
	ReadyMS   int      `json:"ready_ms,omitempty"`  // from the start until the health check gives its result
	Unhealthy bool     `json:"unhealthy,omitempty"` // which is then "unhealthy"
	MemMB     int      `json:"mem_mb,omitempty"`    // memory in use while it runs
	Log       []string `json:"log,omitempty"`       // the lines of its log
}

// Container is one container.
type Container struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Project string    `json:"project"`
	Service string    `json:"service"`
	Workdir string    `json:"workdir"`
	Running bool      `json:"running"`
	Started time.Time `json:"started"`
	Starts  int       `json:"starts"` // how often it was started
}

// Change is one change of a container: Op is "start", "stop" or "remove".
type Change struct {
	Op      string `json:"op"`
	Project string `json:"project"`
	Service string `json:"service"`
	ID      string `json:"id"`
	Up      int    `json:"up"` // the projects with a running container after it
}

// State is the content of the file.
type State struct {
	Services   map[string]Service `json:"services"` // by service name; one that is not here is healthy at once
	Containers []Container        `json:"containers"`
	Changes    []Change           `json:"changes"`
	Unknown    []string           `json:"unknown"` // the calls it could not answer
	Made       int                `json:"made"`    // containers made so far, for their ids
}

// Up is the projects with a running container, sorted.
func (s *State) Up() []string {
	var out []string
	for _, c := range s.Containers {
		if c.Running && !slices.Contains(out, c.Project) {
			out = append(out, c.Project)
		}
	}
	slices.Sort(out)
	return out
}

// MostUp is the most projects that ever had a running container at once.
func (s *State) MostUp() int {
	most := 0
	for _, c := range s.Changes {
		most = max(most, c.Up)
	}
	return most
}

func (s *State) change(op string, c Container) {
	s.Changes = append(s.Changes, Change{Op: op, Project: c.Project, Service: c.Service, ID: c.ID, Up: len(s.Up())})
}

// find returns the container with the id, the start of it, or the name; nil when there is none.
func (s *State) find(ref string) *Container {
	for i := range s.Containers {
		if c := &s.Containers[i]; ref != "" && (c.Name == ref || strings.HasPrefix(c.ID, ref)) {
			return c
		}
	}
	return nil
}

// health is what the health check of c says now; "" when c does not run.
func (s *State) health(c Container) string {
	b := s.Services[c.Service]
	switch {
	case !c.Running:
		return ""
	case time.Since(c.Started) < time.Duration(b.ReadyMS)*time.Millisecond:
		return "starting"
	case b.Unhealthy:
		return "unhealthy"
	}
	return "healthy"
}

func file(dir string) string { return filepath.Join(dir, "state.json") }

// Update changes the state in dir with fn, one process at a time; an error of fn leaves it as it was.
func Update(dir string, fn func(*State) error) error {
	lock, err := os.OpenFile(filepath.Join(dir, "state.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer lock.Close()
	for {
		if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		return err
	}
	s, err := Read(dir)
	if err != nil {
		return err
	}
	if err := fn(&s); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := file(dir) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, file(dir))
}

// Read reads the state in dir; a missing file is no containers.
func Read(dir string) (State, error) {
	s := State{Services: map[string]Service{}}
	b, err := os.ReadFile(file(dir))
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(b, &s)
}

// call is one run of the command.
type call struct {
	dir      string
	out, err io.Writer
}

// errUnknown is the answer to a call this docker does not know.
var errUnknown = errors.New("fakedocker does not know this call")

// Main runs one docker call and returns its exit status.
func Main(argv []string, stdout, stderr io.Writer) int {
	c := call{dir: os.Getenv(DirEnv), out: stdout, err: stderr}
	if c.dir == "" {
		fmt.Fprintf(stderr, "fakedocker: $%s is not set\n", DirEnv)
		return 1
	}
	code, err := c.run(argv)
	if errors.Is(err, errUnknown) {
		_ = Update(c.dir, func(s *State) error {
			s.Unknown = append(s.Unknown, strings.Join(argv, " "))
			return nil
		})
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return max(code, 1)
	}
	return code
}

func (c call) run(argv []string) (int, error) {
	if len(argv) == 0 {
		return 1, errUnknown
	}
	switch cmd, rest := argv[0], argv[1:]; cmd {
	case "info":
		fmt.Fprintln(c.out, "27.3.1")
		return 0, nil
	case "network", "volume":
		if len(rest) > 0 && rest[0] == "ls" {
			return 0, nil // it makes none
		}
	case "ps":
		return 0, c.ps(rest)
	case "inspect":
		return 0, c.inspect(rest)
	case "stats":
		return 0, c.stats(rest)
	case "logs":
		return 0, c.logs(rest)
	case "stop":
		return 0, c.each(rest, "stop")
	case "rm":
		if len(rest) > 0 && rest[0] == "-f" {
			return 0, c.each(rest[1:], "remove")
		}
	case "exec":
		return c.exec(rest)
	case "compose":
		return 0, c.compose(rest)
	}
	return 1, errUnknown
}

// row is a container as the --format of ps and stats sees it.
type row struct {
	ID, MemUsage string
	labels       map[string]string
}

// Label is the value of a label.
func (r row) Label(name string) string { return r.labels[name] }

func labels(k Container) map[string]string {
	return map[string]string{projectLabel: k.Project, workdirLabel: k.Workdir, serviceLabel: k.Service}
}

// print writes one line per row in the format.
func (c call) print(format string, rows ...any) error {
	t, err := template.New("format").Parse(format)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if err := t.Execute(c.out, r); err != nil {
			return err
		}
		fmt.Fprintln(c.out)
	}
	return nil
}

func (c call) ps(args []string) error {
	all, format := false, "{{.ID}}"
	want := map[string]string{}
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "-q":
		case a == "-a", a == "-aq":
			all = true
		case a == "--format" && i+1 < len(args):
			i++
			format = args[i]
		case a == "--filter" && i+1 < len(args):
			i++
			label, ok := strings.CutPrefix(args[i], "label=")
			name, value, eq := strings.Cut(label, "=")
			if !ok || !eq {
				return errUnknown
			}
			want[name] = value
		default:
			return errUnknown
		}
	}
	s, err := Read(c.dir)
	if err != nil {
		return err
	}
	var rows []any
next:
	for _, k := range s.Containers {
		if !k.Running && !all {
			continue
		}
		ls := labels(k)
		for name, value := range want {
			if ls[name] != value {
				continue next
			}
		}
		rows = append(rows, row{ID: k.ID[:12], labels: ls})
	}
	return c.print(format, rows...)
}

// The shape of `docker inspect` that its --format reads.
type (
	inspected struct {
		Id, Name     string //nolint:revive // Docker's name
		RestartCount int
		Config       inspectedConfig
		State        inspectedState
	}
	inspectedConfig struct {
		Image  string
		Labels map[string]string
	}
	inspectedState struct {
		Status    string
		Health    *inspectedHealth
		ExitCode  int
		StartedAt string
	}
	inspectedHealth struct{ Status string }
)

func (c call) inspect(args []string) error {
	if len(args) < 3 || args[0] != "--format" {
		return errUnknown
	}
	s, err := Read(c.dir)
	if err != nil {
		return err
	}
	var rows []any
	for _, id := range args[2:] {
		k := s.find(id)
		if k == nil {
			return fmt.Errorf("Error: No such object: %s", id) //nolint:staticcheck // Docker's words
		}
		st := inspectedState{Status: "exited", StartedAt: k.Started.UTC().Format(time.RFC3339Nano)}
		if k.Running {
			st.Status = "running"
			st.Health = &inspectedHealth{s.health(*k)}
		}
		rows = append(rows, inspected{Id: k.ID, Name: "/" + k.Name, State: st,
			Config: inspectedConfig{Image: k.Service + ":1", Labels: labels(*k)}})
	}
	return c.print(args[1], rows...)
}

func (c call) stats(args []string) error {
	if len(args) < 4 || args[0] != "--no-stream" || args[1] != "--format" {
		return errUnknown
	}
	s, err := Read(c.dir)
	if err != nil {
		return err
	}
	var rows []any
	for _, id := range args[3:] {
		k := s.find(id)
		if k == nil {
			return fmt.Errorf("Error response from daemon: No such container: %s", id) //nolint:staticcheck // Docker's words
		}
		mb := 0
		if k.Running {
			mb = s.Services[k.Service].MemMB
		}
		rows = append(rows, row{ID: k.ID[:12], MemUsage: fmt.Sprintf("%dMiB / 62.5GiB", mb), labels: labels(*k)})
	}
	return c.print(args[2], rows...)
}

func (c call) logs(args []string) error {
	if len(args) != 4 || args[0] != "--timestamps" || args[1] != "--tail" {
		return errUnknown
	}
	s, err := Read(c.dir)
	if err != nil {
		return err
	}
	k := s.find(args[3])
	if k == nil {
		return fmt.Errorf("Error response from daemon: No such container: %s", args[3]) //nolint:staticcheck // Docker's words
	}
	tail, err := strconv.Atoi(args[2])
	if err != nil {
		return err
	}
	lines := s.Services[k.Service].Log
	for i, l := range lines {
		if i >= len(lines)-tail {
			fmt.Fprintf(c.out, "%s %s\n", k.Started.Add(time.Duration(i)*time.Millisecond).UTC().Format(time.RFC3339Nano), l)
		}
	}
	return nil
}

func (c call) data(id string) string { return filepath.Join(c.dir, "data", id) }

// each stops or removes the containers and prints what it was given, as docker does.
func (c call) each(refs []string, op string) error {
	return Update(c.dir, func(s *State) error {
		for _, ref := range refs {
			k := s.find(ref)
			if k == nil {
				return fmt.Errorf("Error response from daemon: No such container: %s", ref) //nolint:staticcheck // Docker's words
			}
			was := *k
			if was.Running {
				k.Running = false
				s.change("stop", was)
			}
			if op == "remove" {
				s.Containers = slices.DeleteFunc(s.Containers, func(o Container) bool { return o.ID == was.ID })
				s.change("remove", was)
				if err := os.RemoveAll(c.data(was.ID)); err != nil {
					return err
				}
			}
			fmt.Fprintln(c.out, ref)
		}
		return nil
	})
}

// exec runs the command on this machine, with $FAKEDOCKER_DATA. The container must be healthy before it, and still
// the same start of it after it: a stack stopped under a running test fails that test, as it would with Docker.
func (c call) exec(args []string) (int, error) {
	if len(args) < 2 || strings.HasPrefix(args[0], "-") {
		return 1, errUnknown
	}
	s, err := Read(c.dir)
	if err != nil {
		return 1, err
	}
	k := s.find(args[0])
	if k == nil {
		return 1, fmt.Errorf("Error response from daemon: No such container: %s", args[0]) //nolint:staticcheck // Docker's words
	}
	if h := s.health(*k); h != "healthy" {
		return 1, fmt.Errorf("container %s is not ready (running %v, health %q)", k.Name, k.Running, h)
	}
	was := *k
	cmd := exec.Command(args[1], args[2:]...)
	cmd.Stdout, cmd.Stderr = c.out, c.err
	cmd.Env = append(os.Environ(), DataEnv+"="+c.data(was.ID))
	err = cmd.Run()
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) {
		return 126, err
	}
	if s, rerr := Read(c.dir); rerr != nil {
		return 1, rerr
	} else if now := s.find(was.ID); now == nil || !now.Running || now.Starts != was.Starts {
		return 137, fmt.Errorf("container %s was stopped while the command ran", was.Name)
	}
	if ee != nil {
		return max(ee.ExitCode(), 1), nil
	}
	return 0, nil
}

// compose answers `config --services` and `[-p project] up -d [--wait [--wait-timeout s]] [service...]` for the
// compose file of the working folder.
func (c call) compose(args []string) error {
	wd, err := os.Getwd()
	if err != nil {
		return err
	}
	project := dockerx.ProjectName(wd)
	if len(args) > 1 && args[0] == "-p" {
		project, args = args[1], args[2:]
	}
	known, err := services(wd)
	if err != nil {
		return err
	}
	if slices.Equal(args, []string{"config", "--services"}) {
		fmt.Fprintln(c.out, strings.Join(known, "\n"))
		return nil
	}
	if len(args) < 2 || args[0] != "up" || args[1] != "-d" {
		return errUnknown
	}
	var names []string
	wait, limit := false, time.Duration(0)
	for i := 2; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--wait":
			wait = true
		case a == "--wait-timeout" && i+1 < len(args):
			i++
			secs, err := strconv.Atoi(args[i])
			if err != nil {
				return err
			}
			limit = time.Duration(secs) * time.Second
		case strings.HasPrefix(a, "-"):
			return errUnknown
		case !slices.Contains(known, a):
			return fmt.Errorf("no such service: %s", a)
		default:
			names = append(names, a)
		}
	}
	if names == nil {
		names = known
	}
	if err := c.start(project, wd, names); err != nil || !wait {
		return err
	}
	return c.wait(project, names, limit)
}

// services is the services of the compose file in dir.
func services(dir string) ([]string, error) {
	for _, f := range dockerx.ComposeFiles {
		if b, err := os.ReadFile(filepath.Join(dir, f)); err == nil {
			return dockerx.ParseComposeServices(b), nil
		}
	}
	return nil, errors.New("no configuration file provided: not found")
}

// start makes and starts the containers of the services that do not run.
func (c call) start(project, dir string, names []string) error {
	return Update(c.dir, func(s *State) error {
		for _, n := range names {
			name := project + "-" + n + "-1"
			k := s.find(name)
			if k == nil {
				s.Made++
				s.Containers = append(s.Containers, Container{ID: fmt.Sprintf("%012x%052d", 0xd0c000000000+s.Made, 0),
					Name: name, Project: project, Service: n, Workdir: dir})
				k = &s.Containers[len(s.Containers)-1]
				if err := os.MkdirAll(c.data(k.ID), 0o755); err != nil {
					return err
				}
			}
			if !k.Running {
				k.Running, k.Started = true, time.Now()
				k.Starts++
				s.change("start", *k)
			}
			fmt.Fprintf(c.err, " Container %s  Started\n", name)
		}
		return nil
	})
}

// wait waits until the services are healthy, at most limit (0: without one).
func (c call) wait(project string, names []string, limit time.Duration) error {
	for begun := time.Now(); ; time.Sleep(poll) {
		s, err := Read(c.dir)
		if err != nil {
			return err
		}
		ready := 0
		for _, n := range names {
			name := project + "-" + n + "-1"
			k := s.find(name)
			if k == nil || !k.Running {
				return fmt.Errorf("container %s exited (0)", name)
			}
			switch s.health(*k) {
			case "healthy":
				ready++
			case "unhealthy":
				return fmt.Errorf("container %s is unhealthy", name)
			}
		}
		if ready == len(names) {
			return nil
		}
		if limit > 0 && time.Since(begun) >= limit {
			return fmt.Errorf("application not healthy after %s", limit)
		}
	}
}
