package core

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strings"
	"sync"
)

// Runner runs an external tool (git, docker, gh); tests replace it with FakeRunner.
type Runner interface {
	// Run runs name with args in dir. exit is the tool's exit status; err is set only when it could not run.
	Run(ctx context.Context, dir, name string, args ...string) (stdout, stderr string, exit int, err error)
}

// ExecRunner runs tools with os/exec.
type ExecRunner struct {
	Env []string // added to the environment of every tool; may be empty
}

// Run runs the tool and waits for it.
func (r ExecRunner) Run(ctx context.Context, dir, name string, args ...string) (string, string, int, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	if len(r.Env) > 0 {
		cmd.Env = append(cmd.Environ(), r.Env...)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ctx.Err() != nil {
			return out.String(), errb.String(), ee.ExitCode(), ctx.Err()
		}
		return out.String(), errb.String(), ee.ExitCode(), nil
	}
	if err != nil {
		return out.String(), errb.String(), -1, err
	}
	return out.String(), errb.String(), 0, nil
}

// Call is one recorded call of a FakeRunner.
type Call struct {
	Dir  string
	Name string
	Args []string
}

// Line returns the call as one command line: name and args joined by spaces.
func (c Call) Line() string { return strings.TrimSpace(c.Name + " " + strings.Join(c.Args, " ")) }

// Response is what a FakeRunner returns for a matching call.
type Response struct {
	Stdout, Stderr string
	Exit           int
	Err            error
}

// FakeRunner records every call and answers from rules; a call no rule matches succeeds with no output.
type FakeRunner struct {
	mu    sync.Mutex
	calls []Call
	rules []fakeRule
}

type fakeRule struct {
	prefix string
	resp   func(Call) Response
}

// On answers every call whose command line starts with prefix (such as "git rev-parse") with resp.
// Later rules win over earlier ones.
func (f *FakeRunner) On(prefix string, resp Response) {
	f.OnFunc(prefix, func(Call) Response { return resp })
}

// OnFunc answers every call whose command line starts with prefix with what fn returns.
func (f *FakeRunner) OnFunc(prefix string, fn func(Call) Response) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rules = append(f.rules, fakeRule{prefix: prefix, resp: fn})
}

// Run records the call and answers it.
func (f *FakeRunner) Run(ctx context.Context, dir, name string, args ...string) (string, string, int, error) {
	c := Call{Dir: dir, Name: name, Args: append([]string(nil), args...)}
	f.mu.Lock()
	f.calls = append(f.calls, c)
	var fn func(Call) Response
	line := c.Line()
	for i := len(f.rules) - 1; i >= 0; i-- {
		if strings.HasPrefix(line, f.rules[i].prefix) {
			fn = f.rules[i].resp
			break
		}
	}
	f.mu.Unlock()
	if fn == nil {
		return "", "", 0, nil
	}
	r := fn(c)
	return r.Stdout, r.Stderr, r.Exit, r.Err
}

// Calls returns a copy of every call so far, in order.
func (f *FakeRunner) Calls() []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Call(nil), f.calls...)
}

// Lines returns every call so far as a command line.
func (f *FakeRunner) Lines() []string {
	var out []string
	for _, c := range f.Calls() {
		out = append(out, c.Line())
	}
	return out
}
