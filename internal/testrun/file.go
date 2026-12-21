package testrun

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Shmeeshmee/wavego/internal/core"
)

func init() { FileFindings = fileFindings }

// TitlePrefix starts the title of every issue or ticket a finding becomes (T3).
const TitlePrefix = "[test] "

// EvidenceCut is how much of one log file a finding's issue shows inline (T3): its last 8 KB.
const EvidenceCut = 8 << 10

// bodyBudget is how many bytes of logs one issue body shows inline in all; the logs past it are only named, so
// that the body stays under GitHub's limit of 65536 characters.
const bodyBudget = 48 << 10

// The keys of a test run's run.json options that File reads: where it ran, the commit under test and what the
// run follows (Link). The package that starts test runs writes them; where and commit are also read from the
// run's test.started event when the options lack them.
const (
	OptWhere        = "where"
	OptCommit       = "commit"
	OptAfterDeploy  = "after_deploy"
	OptAfterLand    = "after_land"
	OptAfterFlow    = "after_flow"
	OptAfterPlanRun = "after_plan_run"
)

// LedgerFile is where File remembers the issues and tickets it filed, by forge and fingerprint, so that a
// finding found again finds its open issue: <home>/projects/<project>/tests/filed.json. The forges have no
// search by body text, and an issue without the ticket label is in no list.
const LedgerFile = "filed.json"

// FindingsDir is the folder of run r whose findings.json holds the findings of area, where the paths of their
// evidence start. It is a variable so that the package that starts test runs can name another folder.
var FindingsDir = func(r core.Run, area string) string {
	if !safeName(area) {
		return ""
	}
	return r.PkgDir(AreaPkg(area))
}

// runInfo is what an issue body tells of the run a finding came from.
type runInfo struct {
	ID, Where, Commit string
	After             Link
	Page              string // the wavego page's address, "" when serve.addr is not set
}

// ledgerEntry is one filed issue or ticket.
type ledgerEntry struct {
	Number int    `json:"number"`
	Key    string `json:"key,omitempty"`
	URL    string `json:"url"`
	Area   string `json:"area"`
	Title  string `json:"title"`
}

// fileFindings is FileFindings: each finding, in order, up to tests.max_findings of them, becomes a GitHub
// issue or, on a repository mapped to a Jira project, a Jira ticket; one whose open issue (same marker) is
// already there gets a comment instead. The findings past the cap come back with neither URL nor Err: they
// are listed on the page only. A failure is the finding's Err and a warning on d.Out, never more.
func fileFindings(ctx context.Context, d Deps, runID string, fs []Finding) []Filed {
	out := make([]Filed, len(fs))
	for i, f := range fs {
		out[i].Finding = f
	}
	if len(fs) == 0 {
		return out
	}
	var run core.Run
	if d.Store != nil {
		if r, err := d.Store.OpenRun(runID); err == nil {
			run = r
		} else {
			warn(d, "the test run %s: %v; its findings are filed without its details", runID, err)
		}
	}
	info := readRunInfo(run, runID)
	if d.Cfg.Serve.Addr != "" {
		info.Page = "http://" + d.Cfg.Serve.Addr
	}
	forge, source := d.Issues, core.TicketSourceGitHub
	if d.Jira != nil {
		forge, source = d.Jira, core.TicketSourceJira
	}
	var labels []string
	if d.Cfg.Tests.Tickets && d.Cfg.Tickets.Label != "" {
		labels = []string{d.Cfg.Tickets.Label}
	}
	ledgerPath := ""
	if run != nil {
		ledgerPath = filepath.Join(filepath.Dir(filepath.Dir(run.Dir())), "tests", LedgerFile)
	}
	ledger := readLedger(ledgerPath)
	var labeled []core.Issue // the open issues with the ticket label, read once when the findings get it
	labeledRead := false
	seen := map[string]int{} // fingerprint -> index in out of the finding filed in this run
	limit := d.Cfg.Tests.MaxFindings
	done := 0
	for i, f := range fs {
		fp := Fingerprint(f)
		if j, ok := seen[fp]; ok {
			// The same finding twice in one run: it is the issue the first became.
			out[i].URL, out[i].Again, out[i].Err = out[j].URL, true, out[j].Err
			continue
		}
		if forge == nil {
			out[i].Err = "not filed: the repository has no forge to file issues on"
			warn(d, "finding %q of %s: %s", f.Title, f.Area, out[i].Err)
			continue
		}
		if done >= limit {
			continue
		}
		if err := ctx.Err(); err != nil {
			out[i].Err = "not filed: " + err.Error()
			continue
		}
		done++
		seen[fp] = i
		marker := Marker(f)
		var open *core.Issue
		if e, ok := ledger[source+":"+fp]; ok {
			if iss, err := forge.Issue(e.Number); err == nil && iss.State == core.IssueOpen && strings.Contains(iss.Body, marker) {
				open = &iss
			}
		}
		if open == nil && len(labels) > 0 {
			if !labeledRead {
				labeledRead = true
				list, err := forge.LabeledIssues(labels[0])
				if err != nil {
					warn(d, "the open issues labelled %q: %v; a finding already filed may be filed again", labels[0], err)
				}
				labeled = list
			}
			for k := range labeled {
				if strings.Contains(labeled[k].Body, marker) {
					open = &labeled[k]
					break
				}
			}
		}
		if open != nil {
			url := open.URL
			if err := forge.CommentIssue(open.Number, seenAgain(info)); err != nil {
				out[i].Err = fmt.Sprintf("comment on %s: %v", ref(*open), err)
				warn(d, "finding %q of %s: %s", f.Title, f.Area, out[i].Err)
				continue
			}
			out[i].URL, out[i].Again = url, true
			emitFiled(d, run, f.Area, Fingerprint(f), url, true)
			continue
		}
		iss, err := forge.CreateIssue(TitlePrefix+oneLine(f.Title), body(f, info, evidenceDir(run, f.Area)), labels)
		if err != nil {
			out[i].Err = "create the issue: " + err.Error()
			warn(d, "finding %q of %s: %s", f.Title, f.Area, out[i].Err)
			continue
		}
		out[i].URL = iss.URL
		emitFiled(d, run, f.Area, Fingerprint(f), iss.URL, false)
		ledger[source+":"+fp] = ledgerEntry{Number: iss.Number, Key: iss.Key, URL: iss.URL, Area: f.Area, Title: f.Title}
		if err := writeLedger(ledgerPath, ledger); err != nil {
			warn(d, "remember the issue %s: %v; the finding may be filed again next time", ref(iss), err)
		}
	}
	return out
}

// body is the text of the issue a finding becomes (T3): area, where it ran, the commit, steps, expected,
// actual, the evidence (logs inline, the last EvidenceCut bytes of each; screenshots named) read from dir, the
// links to the run and what it followed, and the marker.
func body(f Finding, info runInfo, dir string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "A wavego test run found this.\n\n")
	fmt.Fprintf(&b, "- Area: %s\n", orNone(f.Area))
	if f.Severity != "" {
		fmt.Fprintf(&b, "- Severity: %s\n", f.Severity)
	}
	fmt.Fprintf(&b, "- Where: %s\n", orNone(info.Where))
	fmt.Fprintf(&b, "- Commit: %s\n", orNone(info.Commit))
	if len(f.Steps) > 0 {
		b.WriteString("\n### Steps\n\n")
		for i, s := range f.Steps {
			fmt.Fprintf(&b, "%d. %s\n", i+1, oneLine(s))
		}
	}
	fmt.Fprintf(&b, "\n### Expected\n\n%s\n", orNone(strings.TrimSpace(f.Expected)))
	fmt.Fprintf(&b, "\n### Actual\n\n%s\n", orNone(strings.TrimSpace(f.Actual)))
	if len(f.Evidence) > 0 {
		b.WriteString("\n### Evidence\n\n")
		budget := bodyBudget
		var shots []string
		for _, e := range f.Evidence {
			if isImage(e) {
				shots = append(shots, e)
				continue
			}
			text, cut, ok := readLog(dir, e)
			switch {
			case !ok:
				fmt.Fprintf(&b, "- `%s`: not readable as text; it is on the wavego page of this test run.\n", e)
			case len(text) > budget:
				fmt.Fprintf(&b, "- `%s`: on the wavego page of this test run (this issue shows enough logs already).\n", e)
			default:
				budget -= len(text)
				note := ""
				if cut > 0 {
					note = fmt.Sprintf(" (its last %d KB; %d bytes before them cut)", EvidenceCut>>10, cut)
				}
				fence := fenceFor(text)
				fmt.Fprintf(&b, "`%s`%s:\n\n%stext\n%s\n%s\n\n", e, note, fence, strings.TrimRight(text, "\n"), fence)
			}
		}
		for _, s := range shots {
			fmt.Fprintf(&b, "- Screenshot `%s`: shown on the wavego page of this test run.\n", s)
		}
	}
	b.WriteString("\n### Links\n\n")
	fmt.Fprintf(&b, "- Test run: %s\n", info.link("/tests/", info.ID))
	if info.After.Deploy != "" {
		fmt.Fprintf(&b, "- Deploy run: %s\n", info.link("/runs/", info.After.Deploy))
	}
	if info.After.Land != "" {
		fmt.Fprintf(&b, "- Land: %s\n", info.link("/runs/", info.After.Land))
	}
	if info.After.Flow != "" {
		if info.Page != "" {
			fmt.Fprintf(&b, "- Flow: %s (%s/flows)\n", info.After.Flow, info.Page)
		} else {
			fmt.Fprintf(&b, "- Flow: %s\n", info.After.Flow)
		}
	}
	if info.After.PlanRun != "" {
		fmt.Fprintf(&b, "- Plan run: %s\n", info.link("/runs/", info.After.PlanRun))
	}
	fmt.Fprintf(&b, "\n%s\n", Marker(f))
	return b.String()
}

// link is id with its address on the wavego page when the page's address is known.
func (r runInfo) link(prefix, id string) string {
	if id == "" {
		return "unknown"
	}
	if r.Page == "" {
		return id
	}
	return fmt.Sprintf("[%s](%s%s%s)", id, r.Page, prefix, id)
}

// seenAgain is the comment an open issue gets when its finding is found again (T3).
func seenAgain(info runInfo) string {
	return fmt.Sprintf("Seen again in %s at %s", orNone(info.ID), orNone(info.Commit))
}

// readRunInfo reads where the run ran, its commit and what it follows from its run.json options, and where
// and the commit from its test.started event when the options lack them.
func readRunInfo(run core.Run, id string) runInfo {
	info := runInfo{ID: id}
	if run == nil {
		return info
	}
	var rf struct {
		Options map[string]string `json:"options"`
	}
	if b, err := os.ReadFile(filepath.Join(run.Dir(), "run.json")); err == nil {
		_ = json.Unmarshal(b, &rf)
	}
	o := rf.Options
	info.Where, info.Commit = o[OptWhere], o[OptCommit]
	info.After = Link{Deploy: o[OptAfterDeploy], Land: o[OptAfterLand], Flow: o[OptAfterFlow], PlanRun: o[OptAfterPlanRun]}
	if info.Where == "" || info.Commit == "" {
		if evs, err := run.Events(); err == nil {
			for _, e := range evs {
				var s core.TestStartedData
				if e.Type == core.EvTestStarted && e.Decode(&s) == nil {
					if info.Where == "" {
						info.Where = s.Where
					}
					if info.Commit == "" {
						info.Commit = s.Commit
					}
					break
				}
			}
		}
	}
	return info
}

// evidenceDir is the folder the evidence of area's findings is in; "" when it is not known.
func evidenceDir(run core.Run, area string) string {
	if run == nil {
		return ""
	}
	return FindingsDir(run, area)
}

// filedEvent is the data of test.filed as written here: core.TestFiledData and the finding's fingerprint, so
// that the Tests page puts the issue on its own finding.
type filedEvent struct {
	core.TestFiledData
	Fingerprint string `json:"fingerprint,omitempty"`
}

// emitFiled records test.filed on the run, on the area's package.
func emitFiled(d Deps, run core.Run, area, fp, url string, again bool) {
	if run == nil {
		return
	}
	data, _ := json.Marshal(filedEvent{TestFiledData: core.TestFiledData{Area: area, URL: url, Again: again}, Fingerprint: fp})
	if err := run.Emit(core.Event{Type: core.EvTestFiled, Batch: 1, Pkg: AreaPkg(area), Data: data}); err != nil {
		warn(d, "record the filed issue %s: %v", url, err)
	}
}

// warn writes a warning on d.Out when there is one.
func warn(d Deps, format string, args ...any) {
	if d.Out != nil {
		fmt.Fprintf(d.Out, "warning: "+format+"\n", args...)
	}
}

// readLog reads the evidence file e of dir as text: its last EvidenceCut bytes, cut at a line or rune boundary,
// and how many bytes before them were cut. ok is false when it cannot be read or is not text.
func readLog(dir, e string) (text string, cut int, ok bool) {
	if dir == "" || !inFolder(e) {
		return "", 0, false
	}
	data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(e)))
	if err != nil || slices.Contains(data, 0) {
		return "", 0, false
	}
	if len(data) > EvidenceCut {
		start := len(data) - EvidenceCut
		for start < len(data) && !utf8.RuneStart(data[start]) {
			start++
		}
		if nl := strings.IndexByte(string(data[start:]), '\n'); nl >= 0 && nl < 512 {
			start += nl + 1
		}
		cut, data = start, data[start:]
	}
	if !utf8.Valid(data) {
		return "", 0, false
	}
	return string(data), cut, true
}

// isImage reports whether the evidence path names a screenshot (or a recording), which the issue only names.
func isImage(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".svg", ".mp4", ".webm":
		return true
	}
	return false
}

// fenceFor returns a code fence longer than any run of backticks in text.
func fenceFor(text string) string {
	longest, run := 0, 0
	for _, r := range text {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	return strings.Repeat("`", max(3, longest+1))
}

// readLedger reads the ledger at p; an empty one when it is missing or unreadable.
func readLedger(p string) map[string]ledgerEntry {
	m := map[string]ledgerEntry{}
	if p == "" {
		return m
	}
	if b, err := os.ReadFile(p); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

// writeLedger writes the ledger to p through a temporary file.
func writeLedger(p string, m map[string]ledgerEntry) error {
	if p == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// ref is how a person reads the issue: its Jira key, else #<number>.
func ref(iss core.Issue) string {
	if iss.Key != "" {
		return iss.Key
	}
	return "#" + strconv.Itoa(iss.Number)
}

// safeName reports whether s can be a folder name.
func safeName(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, "/\\\x00")
}

// oneLine makes s one line, its runs of white space one space.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func orNone(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}
