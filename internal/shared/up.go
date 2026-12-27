// Package shared runs the compose services that the packages of a run share.
package shared

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/dockerx"
)

// ErrOldCompose says that the compose plugin does not know the !override and !reset tags, which need 2.24: every
// package then gets its own stack.
var ErrOldCompose = errors.New("shared services need Docker Compose 2.24 or newer")

// Server is the compose project of a run's shared services.
type Server struct {
	Project  string   // wavego-<project>-<prefix>-<repository>
	Dir      string   // the run checkout, whose compose files are used
	Override string   // the override file in the run folder
	Services []string // the shared services; compose starts what they depend on with them

	d core.Docker // nil: the Docker of this machine
}

var (
	serverForm = regexp.MustCompile(`^wavego(-[a-z0-9_]+){2,}$`)
	notInName  = regexp.MustCompile(`[^a-z0-9_]+`)
)

// ServerProject is the compose project of the shared services of the run prefix in project, whose main checkout is
// repo: wavego-<project>-<prefix>-<repository>, in the characters compose allows. Compose projects are global to
// the machine's Docker, and two repositories may have the same project name and prefix, or names that come out the
// same here; <repository>, made from the main checkout's path, keeps their services apart.
func ServerProject(project, prefix, repo string) string {
	clean := func(s string) string { return strings.Trim(notInName.ReplaceAllString(strings.ToLower(s), "-"), "-") }
	sum := sha256.Sum256([]byte(filepath.Clean(repo)))
	return "wavego-" + clean(project) + "-" + clean(prefix) + "-" + hex.EncodeToString(sum[:5])
}

// CheckProject refuses a compose project that cannot be the shared services' own: another form than ServerProject
// gives, or the project of one of the checkouts, such as the main one or a package's worktree.
func CheckProject(project string, checkouts ...string) error {
	own := func(dir string) bool { return project == dockerx.ProjectName(dir) }
	if !serverForm.MatchString(project) || slices.ContainsFunc(checkouts, own) {
		return fmt.Errorf("%q is not the compose project of a run's shared services (wavego-<project>-<prefix>-<repository>)", project)
	}
	return nil
}

// RemoveServer is Server.Remove for services of which only the run is known: its project, prefix and main checkout
// repo. It refuses the compose project of each of the checkouts too.
func RemoveServer(d core.Docker, project, prefix, repo string, checkouts ...string) error {
	if repo == "" {
		return errors.New("the main checkout of the run is not known: its shared services cannot be named")
	}
	name := ServerProject(project, prefix, repo)
	if err := CheckProject(name, checkouts...); err != nil {
		return err
	}
	return d.RemoveProject(name)
}

// Prepare writes the override file for the shared services of f into runDir and returns their Server; nothing is
// started. project is what ServerProject gives. The file depends on the compose files and project alone, so
// preparing again beside a running server changes nothing. A compose that is too old is ErrOldCompose.
func Prepare(d core.Docker, f *File, checkout, runDir, project string) (*Server, error) {
	if f == nil || len(f.Shared) == 0 {
		return nil, errors.New("no shared services are named")
	}
	if err := CheckProject(project, checkout); err != nil {
		return nil, err
	}
	version, err := d.ComposeVersion()
	if err != nil {
		return nil, err
	}
	if !composeKnowsTags(version) {
		return nil, fmt.Errorf("%w; this is %q", ErrOldCompose, version)
	}
	config, err := d.ComposeConfig(checkout)
	if err != nil {
		return nil, err
	}
	data, err := overrideFor(config, f.Shared, checkout, project)
	if err != nil {
		return nil, err
	}
	s := &Server{Project: project, Dir: checkout, Override: filepath.Join(runDir, dockerx.SharedOverride),
		Services: slices.Clone(f.Shared), d: d}
	if err := writeOverride(s.Override, data); err != nil {
		return nil, fmt.Errorf("write the override file of the shared services: %w", err)
	}
	return s, nil
}

// composeKnowsTags reports whether a compose version, such as "2.24.6" or "v2.30.1-desktop.1", is 2.24 or newer.
func composeKnowsTags(version string) bool {
	major, rest, _ := strings.Cut(strings.TrimPrefix(version, "v"), ".")
	minor, _, _ := strings.Cut(rest, ".")
	a, err := strconv.Atoi(major)
	if err != nil {
		return false
	}
	b, err := strconv.Atoi(minor)
	return a > 2 || a == 2 && err == nil && b >= 24
}

// writeOverride replaces the file in one step: another process may be reading it.
func writeOverride(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".shared-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// composeModel is the part of `docker compose config --format json` that the override needs.
type composeModel struct {
	Services map[string]composeService
	Volumes  map[string]struct {
		Driver     string
		DriverOpts map[string]string `json:"driver_opts"`
	}
}

type composeService struct {
	ContainerName string `json:"container_name"`
	NetworkMode   string `json:"network_mode"`
	DependsOn     map[string]struct {
		Required *bool
	} `json:"depends_on"`
	Ports []struct {
		Target   int
		Protocol string
	}
	Networks map[string]map[string]any
	Volumes  []struct {
		Type, Source, Target string
		ReadOnly             bool `json:"read_only"`
	}
	Deploy struct {
		RestartPolicy json.RawMessage `json:"restart_policy"`
	}
}

// overrideFor makes the override file of the services and all they depend on. A value is written as JSON, which is
// YAML too, behind the tag that says how compose merges it.
//
//   - Each published port gets a free port on 127.0.0.1. Docker chooses it when the container starts, so no other
//     program can take it in between; Port asks for it.
//   - Fixed container names, restart policies and fixed addresses go.
//   - Networks and volumes are the project's own, by name, also where the compose file gives a fixed name or
//     names an external one: the owner's data and networks are never used. Each has the label by which
//     RemoveProject knows it.
func overrideFor(config []byte, shared []string, checkout, project string) ([]byte, error) {
	var m composeModel
	if err := json.Unmarshal(config, &m); err != nil {
		return nil, fmt.Errorf("read the answer of docker compose config: %w", err)
	}
	services, err := withDependencies(m, shared)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	line := func(indent int, key, tag string, value any) {
		fmt.Fprintf(&b, "%s%s:", strings.Repeat("  ", indent), jsonText(key))
		if tag != "" {
			b.WriteString(" " + tag)
		}
		if value != nil {
			b.WriteString(" " + jsonText(value))
		}
		b.WriteByte('\n')
	}
	b.WriteString("# Written by wavego from the repository's compose files: the services this run's packages share.\n")
	line(0, "services", "", nil)
	networks, volumes := map[string]bool{}, map[string]bool{}
	for _, name := range services {
		s := m.Services[name]
		if s.NetworkMode == "host" || strings.HasPrefix(s.NetworkMode, "container:") {
			return nil, fmt.Errorf("service %s cannot be shared: with network_mode %s it has no ports of its own", name, s.NetworkMode)
		}
		line(1, name, "", nil)
		line(2, "restart", "", "no")
		if s.ContainerName != "" {
			line(2, "container_name", "!reset null", nil)
		}
		if p := s.Deploy.RestartPolicy; len(p) > 0 && string(p) != "null" {
			line(2, "deploy", "", nil)
			line(3, "restart_policy", "!reset null", nil)
		}
		if len(s.Ports) > 0 {
			ports, seen := []map[string]any{}, map[string]bool{}
			for _, p := range s.Ports {
				proto := p.Protocol
				if proto == "" {
					proto = "tcp"
				}
				if key := fmt.Sprint(p.Target, "/", proto); !seen[key] {
					seen[key] = true
					ports = append(ports, map[string]any{"target": p.Target, "protocol": proto, "host_ip": "127.0.0.1"})
				}
			}
			line(2, "ports", "!override", ports)
		}
		fixed := false
		for n, attrs := range s.Networks {
			networks[n] = true
			for _, a := range []string{"ipv4_address", "ipv6_address", "link_local_ips", "mac_address"} {
				if _, ok := attrs[a]; ok {
					fixed = true
					delete(attrs, a)
				}
			}
		}
		if fixed {
			line(2, "networks", "!override", s.Networks)
		}
		var own []map[string]any
		for _, v := range s.Volumes {
			switch {
			case v.Type == "volume" && v.Source != "":
				volumes[v.Source] = true
			case v.Type == "bind" && !v.ReadOnly && foreignFolder(v.Source, checkout):
				own = append(own, map[string]any{"type": "volume", "target": v.Target})
			}
		}
		if own != nil {
			line(2, "volumes", "", own) // merged by target: each takes the place of the folder
		}
	}
	labels := map[string]string{dockerx.SharedLabel: project}
	if len(networks) > 0 {
		line(0, "networks", "", nil)
		for _, n := range slices.Sorted(maps.Keys(networks)) {
			line(1, n, "!override", map[string]any{"name": project + "_" + n, "labels": labels})
		}
	}
	if len(volumes) > 0 {
		line(0, "volumes", "", nil)
		for _, n := range slices.Sorted(maps.Keys(volumes)) {
			v := map[string]any{"name": project + "_" + n, "labels": labels}
			// Of the driver options only a tmpfs is kept: others may point at a folder or a server with data.
			if o := m.Volumes[n]; o.DriverOpts["type"] == "tmpfs" {
				v["driver_opts"] = o.DriverOpts
				if o.Driver != "" {
					v["driver"] = o.Driver
				}
			}
			line(1, n, "!override", v)
		}
	}
	return b.Bytes(), nil
}

// foreignFolder reports whether a bind mount's source is a folder outside the checkout, or would be made as one.
// A file or a socket is none.
func foreignFolder(source, checkout string) bool {
	rel, err := filepath.Rel(checkout, source)
	if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	st, err := os.Stat(source)
	return err != nil || st.IsDir()
}

func jsonText(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "null" // cannot happen: every value came from JSON or is a plain map
	}
	return string(b)
}

// withDependencies returns the shared services and every service they depend on, sorted. Compose's own answer has
// links, volumes_from and network_mode among the dependencies.
func withDependencies(m composeModel, shared []string) ([]string, error) {
	set := map[string]bool{}
	todo := slices.Clone(shared)
	for len(todo) > 0 {
		name := todo[0]
		todo = todo[1:]
		if set[name] {
			continue
		}
		s, ok := m.Services[name]
		if !ok {
			return nil, fmt.Errorf("the compose file has no service %q", name)
		}
		set[name] = true
		for dep, how := range s.DependsOn {
			if _, ok := m.Services[dep]; !ok && how.Required != nil && !*how.Required {
				continue
			}
			todo = append(todo, dep)
		}
	}
	return slices.Sorted(maps.Keys(set)), nil
}

func (s *Server) docker() core.Docker {
	if s.d == nil {
		s.d = dockerx.New()
	}
	return s.d
}

// Up starts the services with what they depend on and waits up to wait until they are healthy; services that run
// already are left as they are. The error of a service that did not get there has the last lines of its log.
func (s *Server) Up(ctx context.Context, wait time.Duration) error {
	if err := CheckProject(s.Project, s.Dir); err != nil {
		return err
	}
	return s.docker().UpProject(ctx, s.Dir, s.Project, s.Override, s.Services, wait)
}

// Port returns the port on 127.0.0.1 that reaches port of service. It changes when the container starts again: ask
// for it at each use.
func (s *Server) Port(service string, port int) (int, error) {
	return s.docker().Port(s.Project, service, port)
}

// Remove removes the project with its networks and volumes. It refuses a project whose name is not of the form
// ServerProject gives, and one that has a container started in another way.
func (s *Server) Remove() error {
	if err := CheckProject(s.Project, s.Dir); err != nil {
		return err
	}
	return s.docker().RemoveProject(s.Project)
}
