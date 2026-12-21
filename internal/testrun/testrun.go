// Package testrun runs the tests of a repository's .wavego/TESTS.md (v2.23): one headless session per area
// against the app running locally or on staging, whose findings become issues or Jira tickets.
//
// A test run is a run of kind core.RunKindTest, prefix core.TestPrefix, with one batch whose packages are the
// areas it tests; its sessions are of kind core.KindTest.
package testrun

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
)

// FileName is where a repository keeps its test plan, relative to its root.
const FileName = ".wavego/TESTS.md"

// The kinds of area (T1).
const (
	KindAPI     = "api"
	KindBrowser = "browser"
)

// The values of browser-runs (T1); BrowserEveryDeploy is the default.
const (
	BrowserEveryDeploy = "every-deploy"
	BrowserOnDemand    = "on demand"
)

// Where a test run runs (T2).
const (
	WhereLocal   = "local"
	WhereStaging = "staging"
)

// The severities of a finding (T2).
const (
	SeverityHigh   = "high"
	SeverityMedium = "medium"
	SeverityLow    = "low"
)

// Severities lists the severities a finding may have, the highest first.
var Severities = []string{SeverityHigh, SeverityMedium, SeverityLow}

// FindingsFile is the name of the file each session writes its findings to, in the folder its brief names.
const FindingsFile = "findings.json"

// Area is one "## <area>" section of TESTS.md: its name, its kind (api or browser) and its free text.
type Area struct{ Name, Kind, Text string }

// File is a parsed TESTS.md: its header lines and its areas, in the order of the file.
type File struct {
	Staging, Local, LocalStart, Browser, BrowserRuns, Seed string
	Accounts                                               []string // names of environment variables, never values
	Areas                                                  []Area
}

// Finding is one entry of a session's findings.json (T2).
type Finding struct {
	Title    string   `json:"title"`
	Area     string   `json:"area"`
	Severity string   `json:"severity"` // high | medium | low
	Steps    []string `json:"steps"`
	Expected string   `json:"expected"`
	Actual   string   `json:"actual"`
	Evidence []string `json:"evidence"` // paths of screenshots or logs, relative to the findings' folder
}

// Link is what a test run follows, each part when known: the deploy run, the land run, the flow and the plan
// run.
type Link struct{ Deploy, Land, Flow, PlanRun string }

// Options are what starts a test run.
type Options struct {
	Where  string   // "local" | "staging"
	Areas  []string // empty: by the rules of T2
	Commit string   // the commit under test; "": the head of the default branch
	Since  string   // the previous tested or deployed commit, for the change under test
	After  Link     // what it follows
	Detach bool     // run in the background
}

// Filed is what became of one finding: the issue or ticket's URL, Again when an open one with the same marker
// got a comment instead, Err when it could not be filed (a warning, never a failure).
type Filed struct {
	Finding Finding
	URL     string
	Again   bool
	Err     string
}

// Deps are what a test run works with; the command line builds them and tests pass fakes.
type Deps struct {
	Cfg      config.Config
	Repo     core.Repo
	Store    core.Store
	Queue    core.Queue
	Launcher core.Launcher
	Leaser   core.Leaser
	Issues   core.IssueForge // the repository's forge, for GitHub issues
	Jira     core.IssueForge // the v2.15 Jira client of the repository's project; nil when it is not mapped
	Pub      core.Publisher
	Clock    core.Clock
	Runner   core.Runner
	Out      io.Writer
}

// ErrNotBuilt is what a stub of this package returns until the package of v2.23 that builds it is merged.
//
// Parse, Load, Start and FileFindings are variables so that the package building one sets it from an init of
// its own file (`func init() { Start = start }`) without touching this one, and so that tests of the others
// can fake it.
var ErrNotBuilt = errors.New("testrun: not built yet")

// Parse reads the text of a TESTS.md and returns its problems: an unknown key, an area with no kind, a
// credential value, browser areas with no browser command (T1). Package 1.1.
var Parse = func(data []byte) (File, []string) {
	return File{}, []string{ErrNotBuilt.Error()}
}

// Load reads FileName of the repository at repoRoot; false when there is no file. Package 1.1.
var Load = func(repoRoot string) (File, bool, []string) {
	return File{}, false, nil
}

// Start starts a test run and returns its id (T2). Package 1.2.
var Start = func(ctx context.Context, d Deps, o Options) (runID string, err error) {
	return "", ErrNotBuilt
}

// FileFindings files the findings of run runID as issues or Jira tickets, up to tests.max_findings (T3).
// Package 1.3. (INTERFACES §2 calls it File, which is also the name of the type above; Go allows one.)
var FileFindings = func(ctx context.Context, d Deps, runID string, fs []Finding) []Filed {
	out := make([]Filed, len(fs))
	for i, f := range fs {
		out[i] = Filed{Finding: f, Err: ErrNotBuilt.Error()}
	}
	return out
}

// ReadFindings reads a session's findings.json: a JSON array of findings. An empty file is no findings. A file
// that is not such an array, or a finding with no title, an unknown severity or evidence outside the file's
// folder, is refused with the file named. The severity is returned in lower case.
func ReadFindings(file string) ([]Finding, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return []Finding{}, nil
	}
	var fs []Finding
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&fs); err != nil {
		return nil, fmt.Errorf("%s: not a JSON array of findings: %w", file, err)
	}
	if dec.More() {
		return nil, fmt.Errorf("%s: text after the array of findings", file)
	}
	if fs == nil {
		fs = []Finding{}
	}
	for i := range fs {
		f := &fs[i]
		n := i + 1
		if strings.TrimSpace(f.Title) == "" {
			return nil, fmt.Errorf("%s: finding %d has no title", file, n)
		}
		f.Severity = strings.ToLower(strings.TrimSpace(f.Severity))
		if !slices.Contains(Severities, f.Severity) {
			return nil, fmt.Errorf("%s: finding %d %q: severity %q is not one of %s", file, n, f.Title, f.Severity, strings.Join(Severities, ", "))
		}
		for _, e := range f.Evidence {
			if !inFolder(e) {
				return nil, fmt.Errorf("%s: finding %d %q: evidence %q is not a path inside the findings' folder", file, n, f.Title, e)
			}
		}
	}
	return fs, nil
}

// inFolder reports whether p is a relative path that stays inside its folder.
func inFolder(p string) bool {
	if p == "" || strings.ContainsRune(p, '\\') || strings.ContainsRune(p, 0) {
		return false
	}
	c := path.Clean(p)
	return !path.IsAbs(c) && c != "." && c != ".." && !strings.HasPrefix(c, "../")
}

// Fingerprint is the finding's marker (T3): the hex sha256 of its area and title, both in lower case with
// their runs of white space made one space, so the same finding found again has the same fingerprint.
func Fingerprint(f Finding) string {
	sum := sha256.Sum256([]byte(normalise(f.Area) + "\n" + normalise(f.Title)))
	return hex.EncodeToString(sum[:])
}

// normalise lowers s and makes each run of white space one space, trimmed.
func normalise(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

// Marker is the line an issue's body carries for finding f: `<!-- wavego-test: <fingerprint> -->`.
func Marker(f Finding) string { return "<!-- wavego-test: " + Fingerprint(f) + " -->" }
