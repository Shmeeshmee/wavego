package dockerx

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const configFilesLabel = "com.docker.compose.project.config_files"

// SharedOverride is the base name of the override file a run's shared services are started with. Docker keeps the
// names of a container's compose files in a label, so this name tells such a project from every other.
const SharedOverride = "wavego-shared.compose.yaml"

// SharedLabel is on every network and volume of a run's shared services, with the compose project as its value. The
// project's own label is no proof: another compose project may have the same name.
const SharedLabel = "io.wavego.shared"

func hasSharedOverride(files string) bool {
	for _, f := range strings.Split(files, ",") {
		if filepath.Base(strings.TrimSpace(f)) == SharedOverride {
			return true
		}
	}
	return false
}

// overrideFiles are the names of an override file, in the order docker compose looks for them.
var overrideFiles = []string{"compose.override.yml", "compose.override.yaml", "docker-compose.override.yml", "docker-compose.override.yaml"}

// compose runs docker compose in dir within the time limit of a short call; a failing call is an error with the
// last line compose said.
func (d *docker) compose(dir string, args ...string) (string, error) {
	if !d.present() {
		return "", errors.New("the docker command is not on the path; install Docker with the compose plugin")
	}
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	out, stderr, code, err := d.run.Run(ctx, dir, "docker", append([]string{"compose"}, args...)...)
	if err == nil && code != 0 {
		err = fmt.Errorf("exit %d: %s", code, lastLine(stderr))
	}
	if err != nil {
		return "", fmt.Errorf("docker compose %s failed: %w", strings.Join(args, " "), err)
	}
	return out, nil
}

// ComposeConfig returns what `docker compose config --format json` makes of the compose files of dir, with the
// services of every profile. Env files are left unread where compose can do so: a run checkout has no ignored
// files, and what is in them has no place in the answer.
func (d *docker) ComposeConfig(dir string) ([]byte, error) {
	if dir == "" {
		return nil, errors.New("dockerx: no folder to read a compose file in")
	}
	args := []string{"--profile", "*", "config", "--format", "json"}
	out, err := d.compose(dir, append(args, "--no-env-resolution")...)
	if err != nil && strings.Contains(err.Error(), "unknown flag: --no-env-resolution") {
		out, err = d.compose(dir, args...)
	}
	if err != nil {
		return nil, err
	}
	return []byte(out), nil
}

// ComposeVersion returns the version of the compose plugin, without a leading v.
func (d *docker) ComposeVersion() (string, error) {
	out, err := d.compose("", "version", "--short")
	if err != nil {
		return "", err
	}
	return strings.TrimPrefix(strings.TrimSpace(out), "v"), nil
}

// composeFiles returns the files docker compose reads in dir when it is given none: those COMPOSE_FILE names, in
// the environment or in dir's .env, else the first compose file and the first override file. An -f turns that
// search off, so a call that adds a file has to name them all.
func composeFiles(dir string) ([]string, error) {
	list, sep := os.Getenv("COMPOSE_FILE"), os.Getenv("COMPOSE_PATH_SEPARATOR")
	if data, err := os.ReadFile(filepath.Join(dir, ".env")); err == nil {
		if list == "" {
			list = envValue(data, "COMPOSE_FILE")
		}
		if sep == "" {
			sep = envValue(data, "COMPOSE_PATH_SEPARATOR")
		}
	}
	if sep == "" {
		sep = string(os.PathListSeparator)
	}
	var out []string
	for _, f := range strings.Split(list, sep) {
		if f = strings.TrimSpace(f); f == "" {
			continue
		}
		if !filepath.IsAbs(f) {
			f = filepath.Join(dir, f)
		}
		out = append(out, f)
	}
	if len(out) > 0 {
		return out, nil
	}
	first := func(names []string) bool {
		for _, n := range names {
			p := filepath.Join(dir, n)
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				out = append(out, p)
				return true
			}
		}
		return false
	}
	if !first(ComposeFiles) {
		return nil, fmt.Errorf("no compose file in %s", dir)
	}
	first(overrideFiles)
	return out, nil
}

// envValue returns the last value of name in a .env file, without its quotes; "" when it has none.
func envValue(data []byte, name string) string {
	val := ""
	for _, l := range strings.Split(string(data), "\n") {
		k, v, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(l), "export "), "=")
		if ok && strings.TrimSpace(k) == name {
			val = strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return val
}

// UpProject is Up for services of the compose files of dir as project, with the override file read last.
func (d *docker) UpProject(ctx context.Context, dir, project, override string, services []string, wait time.Duration) error {
	if dir == "" || project == "" || strings.HasPrefix(project, "-") || filepath.Base(override) != SharedOverride {
		return fmt.Errorf("dockerx: UpProject needs a folder, a project and an override file named %s", SharedOverride)
	}
	files, err := composeFiles(dir)
	if err != nil {
		return err
	}
	return d.up(ctx, dir, project, append(files, override), services, wait)
}

// Port returns the port on this machine that reaches a TCP port of a running service of project.
func (d *docker) Port(project, service string, port int) (int, error) {
	if project == "" || service == "" || strings.HasPrefix(project, "-") || strings.HasPrefix(service, "-") {
		return 0, fmt.Errorf("dockerx: no port of service %q in project %q", service, project)
	}
	out, err := d.compose("", "-p", project, "port", "--protocol", "tcp", service, strconv.Itoa(port))
	if err != nil {
		return 0, err
	}
	addr := lastLine(out)
	n, err := strconv.Atoi(addr[strings.LastIndexByte(addr, ':')+1:])
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("port %d of service %s is not published; list it under ports: in the compose file", port, service)
	}
	return n, nil
}

// RemoveProject removes the containers of project with their anonymous volumes, then its networks, then its
// volumes. It goes by Docker's labels and not by `docker compose down --volumes`, which removes every volume the
// compose files name, whoever made it. A container that was started without the SharedOverride file means the
// project is somebody else's: nothing is removed then. Of the networks and volumes only those with SharedLabel go,
// so that one of a project with the same name and no containers stays.
func (d *docker) RemoveProject(project string) error {
	if project == "" {
		return errors.New("dockerx: no project to remove")
	}
	if !d.present() {
		return nil
	}
	rows, err := d.lines("ps", "-a", "--filter", filter(project), "--format", fmt.Sprintf("{{.ID}}\t{{.Label %q}}", configFilesLabel))
	if err != nil {
		return err
	}
	var ids []string
	for _, r := range rows {
		id, files, _ := strings.Cut(r, "\t")
		if !hasSharedOverride(files) {
			return fmt.Errorf("compose project %s has a container (%s) that wavego did not start; nothing was removed", project, id)
		}
		ids = append(ids, id)
	}
	if len(ids) > 0 {
		if _, err := d.lines(append([]string{"rm", "-f", "-v"}, ids...)...); err != nil {
			return err
		}
	}
	var errs []error
	for _, kind := range []string{"network", "volume"} {
		ids, err := d.lines(kind, "ls", "-q", "--filter", filter(project), "--filter", "label="+SharedLabel+"="+project)
		if err == nil && len(ids) > 0 {
			_, err = d.lines(append([]string{kind, "rm"}, ids...)...)
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}
