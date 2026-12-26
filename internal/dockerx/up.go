package dockerx

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// UpLogTail is how many lines of a service's log the error of Up shows.
const UpLogTail = 20

// Up runs `docker compose up -d --wait` for services (nil: the whole compose file) in worktree, as the project
// ProjectName gives. Compose waits up to wait for the services to be healthy, or running for one without a health
// check. When it fails, the error names each service that is not ready, with the last lines of its log. Nothing is
// stopped or removed after a failure. The call has no time limit but ctx: images may have to be pulled first.
func (d *docker) Up(ctx context.Context, worktree string, services []string, wait time.Duration) error {
	if worktree == "" {
		return errors.New("dockerx: no folder to start services in")
	}
	return d.up(ctx, worktree, ProjectName(worktree), nil, services, wait)
}

// up is Up for project, with the compose files given (nil: the ones compose finds in dir).
func (d *docker) up(ctx context.Context, dir, project string, files, services []string, wait time.Duration) error {
	if services != nil && len(services) == 0 {
		return errors.New("dockerx: an empty list of services; name at least one, or pass nil for all")
	}
	for _, s := range services {
		if s == "" || strings.HasPrefix(s, "-") {
			return fmt.Errorf("dockerx: %q is not the name of a compose service", s)
		}
	}
	if !d.present() {
		return errors.New("the docker command is not on the path; install Docker with the compose plugin to start services")
	}
	secs := max(int(math.Ceil(wait.Seconds())), 1)
	args := []string{"compose", "-p", project}
	for _, f := range files {
		args = append(args, "-f", f)
	}
	args = append(args, "up", "-d", "--wait", "--wait-timeout", strconv.Itoa(secs))
	args = append(args, services...)
	out, stderr, code, err := d.run.Run(ctx, dir, "docker", args...)
	switch {
	case err == nil && code == 0:
		return nil
	case errors.Is(err, context.Canceled):
		return fmt.Errorf("starting services was cancelled: %w", err)
	case err != nil && !errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("docker compose up could not run: %w", err)
	case composeTooOld(stderr):
		return errors.New("this docker compose has no --wait or --wait-timeout, which wavego needs to start services; update the Docker Compose plugin")
	}
	said := lastLine(stderr)
	if said == "" {
		said = "exit " + strconv.Itoa(code)
	}
	if err != nil {
		said = err.Error()
	}
	names, logs := d.notReady(project, services, out+"\n"+stderr)
	if len(names) == 0 {
		return withCause(fmt.Sprintf("docker compose up failed: %s", said), err)
	}
	return withCause(fmt.Sprintf("services not ready (limit %s): %s; docker compose said: %s%s",
		time.Duration(secs)*time.Second, strings.Join(names, ", "), said, logs), err)
}

// causeError is a message of its own that still unwraps to its cause.
type causeError struct {
	msg   string
	cause error
}

func (e causeError) Error() string { return e.msg }
func (e causeError) Unwrap() error { return e.cause }

func withCause(msg string, cause error) error { return causeError{msg, cause} }

// composeTooOld reports whether docker refused the call for want of --wait, --wait-timeout or compose itself.
// A docker without the compose plugin takes -p for a flag of its own.
func composeTooOld(stderr string) bool {
	for _, s := range []string{"unknown flag: --wait", "unknown shorthand flag: 'p' in -p", "'compose' is not a docker command"} {
		if strings.Contains(stderr, s) {
			return true
		}
	}
	return false
}

// notReady returns the services of project that are not ready, each as "db (unhealthy)", and their logs. Of a list
// of services it looks at those and at every container compose spoke of, which are the ones they depend on: a
// service stopped earlier and not asked for now is no failure.
func (d *docker) notReady(project string, services []string, said string) (names []string, logs string) {
	ids, err := d.lines("ps", "-aq", "--filter", filter(project))
	if err != nil || len(ids) == 0 {
		return nil, ""
	}
	rows, err := d.lines(append([]string{"inspect", "--format", inspectFormat}, ids...)...)
	if err != nil {
		return nil, ""
	}
	asked := map[string]bool{}
	for _, s := range services {
		asked[s] = true
	}
	spoken := map[string]bool{}
	for _, w := range strings.Fields(said) {
		spoken[strings.Trim(w, `"':,.`)] = true
	}
	var b strings.Builder
	for _, row := range rows {
		c, ok := ParseInspect(row)
		if !ok || c.Project != project {
			continue
		}
		how := notReadyState(c)
		if how == "" || len(services) > 0 && !asked[c.Service] && (!spoken[c.Name] || how == "exited 0") {
			continue
		}
		names = append(names, fmt.Sprintf("%s (%s)", c.Service, how))
		log, err := d.Logs(c.ID, UpLogTail)
		text := strings.TrimRight(string(log), "\n")
		switch {
		case err != nil:
			fmt.Fprintf(&b, "\n%s: its log could not be read: %v", c.Service, err)
		case text == "":
			fmt.Fprintf(&b, "\n%s: its log is empty", c.Service)
		default:
			fmt.Fprintf(&b, "\n%s, the end of its log:\n%s", c.Service, text)
		}
	}
	return names, b.String()
}

// notReadyState says what keeps a container from being ready: its health, or its state when it does not run; ""
// when it is ready.
func notReadyState(c core.Container) string {
	switch {
	case c.State == "exited":
		return "exited " + strconv.Itoa(c.ExitCode)
	case c.State != "running":
		return c.State
	case c.Health != "" && c.Health != "healthy":
		return c.Health
	}
	return ""
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	return strings.TrimSpace(s[strings.LastIndexByte(s, '\n')+1:])
}

// StopServices stops the running containers of the worktree's projects and keeps them with their data, so that Up
// starts the same ones again.
func (d *docker) StopServices(worktree, mainCheckout string) error {
	_, err := d.Stop(worktree, mainCheckout)
	return err
}

// ServicesBytes is the memory in use by the running containers of the worktree's projects; 0 when unknown.
func (d *docker) ServicesBytes(worktree, mainCheckout string) int64 {
	return d.Bytes(worktree, mainCheckout)
}
