package fakedocker

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/dockerx"
)

// composeVersion is what `docker compose version --short` says: one that knows !override and !reset.
const composeVersion = "2.30.3"

// firstPort is below the ports Docker chooses for a container.
const firstPort = 40000

// Resource is a network or a volume of a compose project.
type Resource struct {
	Kind    string `json:"kind"` // "network" or "volume"
	Name    string `json:"name"`
	Project string `json:"project"`
	Shared  string `json:"shared,omitempty"` // the value of the label of a run's shared services
}

// publish is one published port of a service; Host 0: Docker chooses it.
type publish struct{ Host, Target int }

// service is what the stand-in reads of a compose service.
type service struct {
	Name          string
	ContainerName string
	Ports         []publish
	Volumes       [][2]string // a named volume and where it is mounted
}

// model is what the stand-in reads of compose files: the services, and the names of the networks and volumes.
type model struct {
	Services []*service
	Networks map[string]string
	Volumes  map[string]string
	Shared   map[string]string // that label's value, by the name of the network or volume
}

func (m *model) service(name string) *service {
	for _, s := range m.Services {
		if s.Name == name {
			return s
		}
	}
	return nil
}

func (m *model) names() []string {
	var out []string
	for _, s := range m.Services {
		out = append(out, s.Name)
	}
	return out
}

// composeVar is ${NAME:-default} in a compose file.
var composeVar = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?::-([^}]*))?\}`)

// read merges a compose file into m. It knows as much YAML as the tests' files and wavego's override file use: block
// mappings, lists of "host:target" ports and "volume:folder" mounts, and JSON after !override; "!reset null" takes a
// value away. Everything else is passed over.
func (m *model) read(data []byte, project string) error {
	text := composeVar.ReplaceAllStringFunc(string(data), func(v string) string {
		p := composeVar.FindStringSubmatch(v)
		if s := os.Getenv(p[1]); s != "" {
			return s
		}
		return p[2]
	})
	var top, key string
	var s *service
	for _, line := range strings.Split(text, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if item, ok := strings.CutPrefix(t, "- "); ok {
			if top != "services" || s == nil {
				continue
			}
			parts := strings.Split(strings.Trim(item, `"'`), ":")
			switch {
			case key == "ports":
				p, err := publishOf(parts)
				if err != nil {
					return fmt.Errorf("services.%s.ports: %q: %w", s.Name, item, err)
				}
				s.Ports = append(s.Ports, p)
			case key == "volumes" && len(parts) > 1 && !strings.ContainsAny(parts[0], "./"):
				s.Volumes = append(s.Volumes, [2]string{parts[0], parts[1]})
			}
			continue
		}
		k, val, ok := strings.Cut(t, ":")
		if !ok {
			return fmt.Errorf("fakedocker cannot read the compose line %q", line)
		}
		k, val = strings.Trim(k, `"'`), strings.TrimSpace(val)
		over, replaced := strings.CutPrefix(val, "!override ")
		switch indent := len(line) - len(strings.TrimLeft(line, " ")); {
		case indent == 0:
			top, s = k, nil
		case indent == 2 && top == "services":
			if s, key = m.service(k), ""; s == nil {
				s = &service{Name: k}
				m.Services = append(m.Services, s)
			}
		case indent == 2 && (top == "networks" || top == "volumes"):
			named := struct {
				Name   string
				Labels map[string]string
			}{Name: project + "_" + k}
			if replaced {
				if err := json.Unmarshal([]byte(over), &named); err != nil {
					return err
				}
			}
			if l := named.Labels[dockerx.SharedLabel]; l != "" {
				m.Shared[named.Name] = l
			}
			if top == "networks" {
				m.Networks[k] = named.Name
			} else {
				m.Volumes[k] = named.Name
			}
		case indent == 4 && s != nil:
			key = k
			switch {
			case k == "container_name" && val == "!reset null":
				s.ContainerName = ""
			case k == "container_name":
				s.ContainerName = strings.Trim(val, `"'`)
			case k == "ports" && replaced:
				var ports []struct{ Target int }
				if err := json.Unmarshal([]byte(over), &ports); err != nil {
					return err
				}
				s.Ports = nil
				for _, p := range ports {
					s.Ports = append(s.Ports, publish{Target: p.Target})
				}
			}
		}
	}
	return nil
}

// publishOf reads "target", "host:target" or "address:host:target".
func publishOf(parts []string) (p publish, err error) {
	if p.Target, err = strconv.Atoi(parts[len(parts)-1]); err == nil && len(parts) > 1 {
		p.Host, err = strconv.Atoi(parts[len(parts)-2])
	}
	return p, err
}

// load reads the compose files as project; without files, the one of dir. It returns the files too.
func load(dir, project string, files []string) (*model, []string, error) {
	if files == nil {
		for _, f := range dockerx.ComposeFiles {
			if p := filepath.Join(dir, f); exists(p) {
				files = []string{p}
				break
			}
		}
	}
	if files == nil {
		return nil, nil, errors.New("no configuration file provided: not found")
	}
	m := &model{Networks: map[string]string{"default": project + "_default"}, Volumes: map[string]string{},
		Shared: map[string]string{}}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err == nil {
			err = m.read(b, project)
		}
		if err != nil {
			return nil, nil, err
		}
	}
	return m, files, nil
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// config is the answer of `compose config --format json`, as far as the stand-in knows the files.
func (m *model) config(project string) ([]byte, error) {
	type object = map[string]any
	services, networks, volumes := object{}, object{}, object{}
	for _, s := range m.Services {
		ports, mounts := []object{}, []object{}
		for _, p := range s.Ports {
			port := object{"mode": "ingress", "target": p.Target, "protocol": "tcp"}
			if p.Host > 0 {
				port["published"] = strconv.Itoa(p.Host)
			}
			ports = append(ports, port)
		}
		for _, v := range s.Volumes {
			mounts = append(mounts, object{"type": "volume", "source": v[0], "target": v[1], "volume": object{}})
		}
		o := object{"networks": object{"default": nil}, "ports": ports, "volumes": mounts}
		if s.ContainerName != "" {
			o["container_name"] = s.ContainerName
		}
		services[s.Name] = o
	}
	for k, n := range m.Networks {
		networks[k] = object{"name": n}
	}
	for k, n := range m.Volumes {
		volumes[k] = object{"name": n}
	}
	return json.Marshal(object{"name": project, "services": services, "networks": networks, "volumes": volumes})
}

// compose answers `version --short`, `config --services`, `config --format json`, `port` and
// `up -d [--wait [--wait-timeout s]] [service...]`, after any of -p, -f and --profile. Without -f it reads the compose
// file of the working folder.
func (c call) compose(args []string) error {
	wd, err := os.Getwd()
	if err != nil {
		return err
	}
	project := dockerx.ProjectName(wd)
	var files []string
flags:
	for len(args) > 1 {
		switch args[0] {
		case "-p":
			project = args[1]
		case "-f":
			files = append(files, args[1])
		case "--profile": // the tests' files have none
		default:
			break flags
		}
		args = args[2:]
	}
	if slices.Equal(args, []string{"version", "--short"}) {
		fmt.Fprintln(c.out, composeVersion)
		return nil
	}
	if len(args) == 5 && slices.Equal(args[:3], []string{"port", "--protocol", "tcp"}) {
		return c.port(project, args[3], args[4])
	}
	if len(args) < 2 || args[0] != "config" && args[0] != "up" {
		return errUnknown
	}
	m, files, err := load(wd, project, files)
	if err != nil {
		return err
	}
	switch {
	case slices.Equal(args, []string{"config", "--services"}):
		fmt.Fprintln(c.out, strings.Join(m.names(), "\n"))
		return nil
	case slices.Equal(args, []string{"config", "--format", "json", "--no-env-resolution"}):
		b, err := m.config(project)
		if err == nil {
			fmt.Fprintln(c.out, string(b))
		}
		return err
	case args[0] == "up" && args[1] == "-d":
		return c.up(project, m, files, args[2:])
	}
	return errUnknown
}

func (c call) up(project string, m *model, files, args []string) error {
	var names []string
	wait, limit := false, time.Duration(0)
	for i := 0; i < len(args); i++ {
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
		case m.service(a) == nil:
			return fmt.Errorf("no such service: %s", a)
		default:
			names = append(names, a)
		}
	}
	if names == nil {
		names = m.names()
	}
	if err := c.start(project, m, files, names); err != nil || !wait {
		return err
	}
	return c.wait(project, names, limit)
}

// port prints where a port of a running service is published.
func (c call) port(project, name, target string) error {
	s, err := Read(c.dir)
	if err != nil {
		return err
	}
	k := s.of(project, name)
	if k == nil || !k.Running {
		return fmt.Errorf("service %q is not running", name)
	}
	host, ok := k.Ports[target]
	if !ok {
		return fmt.Errorf("no port %s/tcp for container %s", target, k.Name)
	}
	fmt.Fprintf(c.out, "127.0.0.1:%d\n", host)
	return nil
}

// of returns the container of a project's service; nil when there is none.
func (s *State) of(project, name string) *Container {
	for i := range s.Containers {
		if k := &s.Containers[i]; k.Project == project && k.Service == name {
			return k
		}
	}
	return nil
}

// bind publishes the ports of a container that starts. A fixed port that another container has is an error; one
// that Docker chooses is another at every start.
func (s *State) bind(k *Container, ports []publish) error {
	k.Ports = map[string]int{}
	for _, p := range ports {
		host := p.Host
		if host == 0 {
			s.Bound++
			host = firstPort + s.Bound
		}
		for _, o := range s.Containers {
			for _, used := range o.Ports {
				if o.Running && used == host {
					return fmt.Errorf("Error response from daemon: Bind for 0.0.0.0:%d failed: port is already allocated", host) //nolint:staticcheck // Docker's words
				}
			}
		}
		k.Ports[strconv.Itoa(p.Target)] = host
	}
	return nil
}

// start makes and starts the containers of the services that do not run, with the project's networks and volumes.
func (c call) start(project string, m *model, files, names []string) error {
	return Update(c.dir, func(s *State) error {
		s.add(Resource{"network", m.Networks["default"], project, m.Shared[m.Networks["default"]]})
		for _, n := range names {
			spec := m.service(n)
			for _, v := range spec.Volumes {
				s.add(Resource{"volume", m.Volumes[v[0]], project, m.Shared[m.Volumes[v[0]]]})
			}
			k := s.of(project, n)
			if k == nil {
				name := spec.ContainerName
				if name == "" {
					name = project + "-" + n + "-1"
				}
				if s.find(name) != nil {
					return fmt.Errorf("Error response from daemon: Conflict. The container name %q is already in use", "/"+name) //nolint:staticcheck // Docker's words
				}
				s.Made++
				s.Containers = append(s.Containers, Container{ID: fmt.Sprintf("%012x%052d", 0xd0c000000000+s.Made, 0),
					Name: name, Project: project, Service: n, Workdir: filepath.Dir(files[0]), Files: files})
				k = &s.Containers[len(s.Containers)-1]
				if err := os.MkdirAll(c.data(k.ID), 0o755); err != nil {
					return err
				}
			}
			if !k.Running {
				if err := s.bind(k, spec.Ports); err != nil {
					return err
				}
				k.Running, k.Started = true, time.Now()
				k.Starts++
				s.change("start", *k)
			}
			fmt.Fprintf(c.err, " Container %s  Started\n", k.Name)
		}
		return nil
	})
}

// add notes a network or volume that is not there yet.
func (s *State) add(r Resource) {
	if !slices.ContainsFunc(s.Resources, func(o Resource) bool { return o.Kind == r.Kind && o.Name == r.Name }) {
		s.Resources = append(s.Resources, r)
	}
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
			k := s.of(project, n)
			if k == nil || !k.Running {
				return fmt.Errorf("container %s-%s-1 exited (0)", project, n)
			}
			switch s.health(*k) {
			case "healthy":
				ready++
			case "unhealthy":
				return fmt.Errorf("container %s is unhealthy", k.Name)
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

// resources answers `network` and `volume` with `ls -q --filter label=<project label>=<project>`, with or without a second `--filter label=<shared label>=<value>`, and `rm <name...>`.
func (c call) resources(kind string, args []string) error {
	limited := len(args) == 6 && args[4] == "--filter"
	if (limited || len(args) == 4) && slices.Equal(args[:3], []string{"ls", "-q", "--filter"}) {
		project, ok := strings.CutPrefix(args[3], "label="+projectLabel+"=")
		value := ""
		if limited && ok {
			value, ok = strings.CutPrefix(args[5], "label="+dockerx.SharedLabel+"=")
		}
		if !ok {
			return errUnknown
		}
		s, err := Read(c.dir)
		if err != nil {
			return err
		}
		for _, r := range s.Resources {
			if r.Kind == kind && r.Project == project && (!limited || r.Shared == value) {
				fmt.Fprintln(c.out, r.Name)
			}
		}
		return nil
	}
	if len(args) < 2 || args[0] != "rm" {
		return errUnknown
	}
	return Update(c.dir, func(s *State) error {
		for _, name := range args[1:] {
			i := slices.IndexFunc(s.Resources, func(r Resource) bool { return r.Kind == kind && r.Name == name })
			if i < 0 {
				return fmt.Errorf("Error response from daemon: no such %s: %s", kind, name) //nolint:staticcheck // Docker's words
			}
			s.Resources = slices.Delete(s.Resources, i, i+1)
			fmt.Fprintln(c.out, name)
		}
		return nil
	})
}
