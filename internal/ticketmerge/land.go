package ticketmerge

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// runner executes the wavego binary; tests replace it.
var runner core.Runner = core.ExecRunner{}

// self finds the wavego binary; tests replace it.
var self = os.Executable

// runIDRe finds a run id in what `wavego land --detach` printed, as wave_land does.
var runIDRe = regexp.MustCompile(`[A-Za-z0-9][A-Za-z0-9._-]*-\d{8}-\d{6}`)

// LandArgs is the command line Land runs: `wavego land --pr <pr> --reviewed --detach`, the land wave_land
// starts for one pull request the owner has said may land (SPEC F5).
func LandArgs(pr int) []string {
	return []string{"land", "--pr", strconv.Itoa(pr), "--reviewed", "--detach"}
}

// Land starts a detached land of pull request pr in the repository repo with the owner's say-so
// (`--reviewed`), by running the wavego binary as wave_land does, and returns the land's run id. The land
// keeps every rule it has (SPEC G2): a /hold, a change request or a real CI failure still stop it.
// detachedRun is empty with a nil error when the land started but had not named its run before
// `land --detach` stopped waiting for it; the caller then finds the repository's active land.
func Land(ctx context.Context, repo string, pr int) (detachedRun string, err error) {
	if pr <= 0 {
		return "", fmt.Errorf("pr %d is not a pull request number", pr)
	}
	if repo == "" {
		return "", errors.New("no repository given for the land")
	}
	exe, err := self()
	if err != nil || exe == "" {
		exe = "wavego"
	}
	stdout, stderr, exit, err := runner.Run(ctx, repo, exe, LandArgs(pr)...)
	if err != nil {
		return "", fmt.Errorf("start the land of pull request #%d: %w", pr, err)
	}
	if exit != 0 {
		return "", fmt.Errorf("wavego land --pr %d failed (exit %d): %s", pr, exit, message(stdout, stderr))
	}
	if id := runIDRe.FindString(stdout); id != "" {
		return id, nil
	}
	return runIDRe.FindString(stderr), nil
}

// message is the last lines of what a failed land printed, on one line.
func message(stdout, stderr string) string {
	m := strings.TrimSpace(stderr)
	if m == "" {
		m = strings.TrimSpace(stdout)
	}
	if m == "" {
		return "no output"
	}
	lines := strings.Split(m, "\n")
	if len(lines) > 5 {
		lines = lines[len(lines)-5:]
	}
	return strings.Join(lines, "; ")
}
