// Package jira lets a repository take its tickets from a Jira Cloud project (v2.15): a core.IssueForge over the
// Jira Cloud REST API v3, the token, and the check of the site, the account and the projects.
package jira

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// TokenEnv is the environment variable that holds the API token; it wins over the token file.
const TokenEnv = "WAVEGO_JIRA_TOKEN"

// Timeout is the time limit of one call to Jira.
const Timeout = 30 * time.Second

// Config is what the client of one Jira project needs.
type Config struct {
	Site, Email, Token, Project, Done string
	Trusted                           []string
	HTTP                              *http.Client // nil: a client with the 30s timeout
}

// CheckResult is what Check found: the token's account and the project's name.
type CheckResult struct{ AccountID, Name, ProjectName string }

// errNotBuilt is what the stubs return until the client is built.
var errNotBuilt = errors.New("jira: not built yet")

// New returns the forge of one Jira project (SPEC J3); gh, the repository's GitHub forge, serves DiffStat.
func New(c Config, gh core.IssueForge) (core.IssueForge, error) {
	return nil, errNotBuilt
}

// Check asks Jira for the token's account and, when c.Project is set, that project (SPEC J6).
func Check(ctx context.Context, c Config) (CheckResult, error) {
	return CheckResult{}, errNotBuilt
}

// Token returns the API token: the variable WAVEGO_JIRA_TOKEN when set (env nil reads the process's
// environment), else the content of file. A file that group or others may read is refused with the chmod
// that fixes it. No error holds the token.
func Token(env func(string) string, file string) (string, error) {
	if env == nil {
		env = os.Getenv
	}
	if t := strings.TrimSpace(env(TokenEnv)); t != "" {
		return t, nil
	}
	if file == "" {
		return "", fmt.Errorf("jira: no token: set %s, or run wavego tickets jira login", TokenEnv)
	}
	fi, err := os.Stat(file)
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("jira: no token: %s does not exist; run wavego tickets jira login, or set %s", file, TokenEnv)
	}
	if err != nil {
		return "", fmt.Errorf("jira: read the token file: %w", err)
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("jira: the token file %s is not a regular file", file)
	}
	if perm := fi.Mode().Perm(); perm&0o077 != 0 {
		return "", fmt.Errorf("jira: the token file %s may be read by others (mode %04o); run chmod 600 %s", file, perm, file)
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return "", fmt.Errorf("jira: read the token file: %w", err)
	}
	t := strings.TrimSpace(string(b))
	if t == "" {
		return "", fmt.Errorf("jira: the token file %s is empty; run wavego tickets jira login", file)
	}
	return t, nil
}
