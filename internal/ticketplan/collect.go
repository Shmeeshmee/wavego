package ticketplan

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/mcp"
	"github.com/Shmeeshmee/wavego/internal/plan"
	"github.com/Shmeeshmee/wavego/internal/planstore"
)

// Sizes are the values of ticket.json's size.
var Sizes = []string{"small", "medium", "large"}

// ticketJSON is ticket.json as the session writes it (SPEC §3 S3).
type ticketJSON struct {
	Ready     *bool    `json:"ready"`
	Summary   string   `json:"summary"`
	Questions []string `json:"questions"`
	Files     []string `json:"files"`
	Size      string   `json:"size"`
}

// Collect reads what a planning session wrote into out: ticket.json, and for a ready ticket the plan, which it
// stores as issue-<n> in project's plan store with the headers of SPEC §3 S4. Everything wrong comes back as
// Problems, and then Ready is false and nothing is stored. It is CollectIssue for GitHub issue n.
func Collect(home, project, out string, n int, base, title string) Result {
	return CollectIssue(home, project, out, core.Issue{Number: n, Title: title}, base)
}

// CollectIssue is Collect for the issue is: a Jira issue's plan (is.Key set) gets "# jira: <key> <url>" in
// place of "# issue: <n>" (v2.15 SPEC J4).
func CollectIssue(home, project, out string, is core.Issue, base string) Result {
	n := is.Number
	b, err := os.ReadFile(filepath.Join(out, TicketFile))
	if errors.Is(err, fs.ErrNotExist) {
		return Result{Problems: []string{"the planning session wrote no " + TicketFile}}
	}
	if err != nil {
		return Result{Problems: []string{TicketFile + ": " + err.Error()}}
	}
	r, problems := ParseTicket(b)
	if len(problems) > 0 || !r.Ready {
		r.Problems = problems
		return r
	}

	removeScratch(out)
	files, problems := planFiles(out)
	if len(problems) > 0 {
		r.Ready, r.Problems = false, problems
		return r
	}
	files[readmeFile] = withSummary(files[readmeFile], r.Summary)
	if run, ok := files[plan.RunFile]; ok {
		files[plan.RunFile] = IssueHeaders(run, is, base)
	}
	name := PlanName(n)
	_, bad, err := planstore.Open(home).Put(project, name, files, Check)
	if err != nil {
		r.Ready, r.Problems = false, []string{"store the plan " + name + ": " + err.Error()}
		return r
	}
	for _, p := range bad {
		r.Problems = append(r.Problems, problemText(p))
	}
	if len(r.Problems) == 0 {
		r.PlanName = name
	} else {
		r.Ready = false
	}
	return r
}

// ParseTicket reads ticket.json and says what is wrong with it.
func ParseTicket(b []byte) (Result, []string) {
	var t ticketJSON
	if err := json.Unmarshal(b, &t); err != nil {
		return Result{}, []string{TicketFile + " is not valid JSON: " + err.Error()}
	}
	r := Result{Summary: strings.TrimSpace(t.Summary), Questions: nonEmpty(t.Questions), Files: nonEmpty(t.Files),
		Size: strings.ToLower(strings.TrimSpace(t.Size))}
	var problems []string
	if t.Ready == nil {
		problems = append(problems, TicketFile+` has no "ready"; it must be true or false`)
	} else {
		r.Ready = *t.Ready
	}
	if r.Size != "" && !contains(Sizes, r.Size) {
		problems = append(problems, fmt.Sprintf("%s: size %q is not one of %s", TicketFile, r.Size, strings.Join(Sizes, ", ")))
	}
	switch {
	case t.Ready == nil:
	case !r.Ready && len(r.Questions) == 0:
		problems = append(problems, TicketFile+` says "ready": false but asks no question`)
	case r.Ready && r.Summary == "":
		problems = append(problems, TicketFile+` says "ready": true but has no summary`)
	case r.Ready && r.Size == "":
		problems = append(problems, TicketFile+` says "ready": true but has no size`)
	}
	if len(problems) > 0 {
		r.Ready = false
	}
	return r, problems
}

// Check is the check a ticket's plan passes before it is stored: mcp.CheckPlan, and at most MaxPackages
// packages. CheckPlan's warnings do not stop it.
func Check(src core.PlanSource) []planstore.Problem {
	problems, _ := mcp.CheckPlan(src)
	if p, err := plan.Load(src); err == nil && len(p.Packages) > MaxPackages {
		problems = append(problems, planstore.Problem{File: plan.RunFile, Message: fmt.Sprintf(
			"the plan has %d packages; a ticket's plan has at most %d, so the issue should be split into several", len(p.Packages), MaxPackages)})
	}
	return problems
}

// fixedKeys are the RUN.tsv headers wavego sets for a ticket's plan, whatever the session wrote.
var fixedKeys = map[string]bool{"prefix": true, "base": true, "issue": true, "jira": true, "pr": true}

var headerLine = regexp.MustCompile(`^#\s*([A-Za-z][A-Za-z0-9-]*)\s*:`)

// Headers returns run with the headers of SPEC §3 S4 in front: "# prefix: i<n>", "# base: <base>", "# issue:
// <n>", "# pr: plan", and "# title:" from the issue when the session wrote none. The session's own lines for
// those keys are dropped. It is IssueHeaders for GitHub issue n.
func Headers(run []byte, n int, base, title string) []byte {
	return IssueHeaders(run, core.Issue{Number: n, Title: title}, base)
}

// IssueHeaders is Headers for the issue is: for a Jira issue (is.Key set) "# jira: <key> <url>" stands where
// "# issue: <n>" stands for a GitHub issue, and a plan never gets both (v2.15 SPEC J4). The session's own
// "# issue:" and "# jira:" lines are dropped either way.
func IssueHeaders(run []byte, is core.Issue, base string) []byte {
	n, title := is.Number, is.Title
	var keep []string
	hasTitle := false
	for _, line := range strings.Split(strings.TrimPrefix(string(run), "\ufeff"), "\n") {
		if m := headerLine.FindStringSubmatch(strings.TrimRight(line, "\r")); m != nil {
			key := strings.ToLower(m[1])
			if fixedKeys[key] {
				continue
			}
			hasTitle = hasTitle || key == "title"
		}
		keep = append(keep, line)
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, "# prefix: %s\n", Prefix(n))
	if !hasTitle {
		if t := oneLine(title); t != "" {
			fmt.Fprintf(&b, "# title: %s\n", t)
		}
	}
	if key := strings.TrimSpace(is.Key); key != "" {
		fmt.Fprintf(&b, "# base: %s\n# jira: %s\n# pr: %s\n", base, strings.TrimSpace(key+" "+oneLine(is.URL)), core.PRPlan)
	} else {
		fmt.Fprintf(&b, "# base: %s\n# issue: %s\n# pr: %s\n", base, strconv.Itoa(n), core.PRPlan)
	}
	b.WriteString(strings.Join(keep, "\n"))
	return b.Bytes()
}

// readmeFile is the plan's README.md, whose first line plan.Issue gives as the pull request's summary.
const readmeFile = "README.md"

// withSummary returns readme with ticket.json's summary as its first line (SPEC v2.8 §5 C1), unless that line
// already is the summary.
func withSummary(readme []byte, summary string) []byte {
	summary = oneLine(summary)
	text := strings.TrimPrefix(string(readme), "\ufeff")
	for _, line := range strings.Split(text, "\n") {
		if l := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#")); l != "" {
			if l == summary {
				return readme
			}
			break
		}
	}
	if strings.TrimSpace(text) == "" {
		return []byte(summary + "\n")
	}
	return []byte(summary + "\n\n" + text)
}

// scratchExts are the endings of the scratch, temporary and backup files a planning session may leave in out.
var scratchExts = []string{".tmp", ".temp", ".bak", ".orig", ".swp", ".swo", "~"}

// IsScratch reports whether the base name of a file in out is a scratch file rather than plan content: a
// dot-file or a file in a dot-folder, or a name with one of scratchExts. No name a plan may hold is one.
func IsScratch(name string) bool {
	for _, seg := range strings.Split(filepath.ToSlash(name), "/") {
		if strings.HasPrefix(seg, ".") && seg != "." && seg != ".." {
			return true
		}
	}
	lower := strings.ToLower(filepath.Base(name))
	for _, ext := range scratchExts {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return false
}

// removeScratch removes the scratch files a planning session left in out, at any depth, before the plan is
// read and checked: its tools can write a file but not delete one, so a placeholder it wrote would otherwise
// block the ticket. Every other file is still checked against the names a plan may hold. It returns the slash
// names it removed.
func removeScratch(out string) []string {
	var gone []string
	_ = filepath.WalkDir(out, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || p == out {
			return nil
		}
		if rel, _ := filepath.Rel(out, p); IsScratch(rel) && os.Remove(p) == nil {
			gone = append(gone, filepath.ToSlash(rel))
		}
		return nil
	})
	return gone
}

// planFiles reads the plan files in out: every regular file but ticket.json, by slash name.
func planFiles(out string) (map[string][]byte, []string) {
	files := map[string][]byte{}
	var problems []string
	err := filepath.WalkDir(out, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(out, p)
		rel = filepath.ToSlash(rel)
		if rel == TicketFile {
			return nil
		}
		if !d.Type().IsRegular() {
			problems = append(problems, rel+": not a regular file")
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		files[rel] = b
		return nil
	})
	if err != nil {
		problems = append(problems, "read the plan: "+err.Error())
	}
	sort.Strings(problems)
	return files, problems
}

func problemText(p planstore.Problem) string {
	if p.File == "" {
		return p.Message
	}
	return p.File + ": " + p.Message
}

func nonEmpty(in []string) []string {
	var out []string
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
