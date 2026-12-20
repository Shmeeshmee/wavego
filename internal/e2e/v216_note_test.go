package e2e

// The end-to-end test of v2.16's note for a land (SPEC N1, N2), with the real binary, cmd/fakeclaude and
// cmd/fakegh: a flow whose plan's land is held by /hold, answered with a free text; the next land's fix session
// gets the text in its brief under "A note from the owner", above the comment to fix.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/flow"
	"github.com/Shmeeshmee/wavego/internal/mcp"
)

// noteHeading is the heading a land brief gives the owner's note.
const noteHeading = "## A note from the owner"

// landBriefs returns the fix session briefs of every land run, by the run's folder.
func landBriefs(t *testing.T, h *Harness) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, dir := range runDirs(h) {
		if !strings.HasPrefix(filepath.Base(dir), core.LandPrefix+"-") {
			continue
		}
		files, _ := filepath.Glob(filepath.Join(dir, "packages", "pr-*", "brief.md"))
		for _, file := range files {
			b, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			out[file] = string(b)
		}
	}
	return out
}

// TestE2EV216FlowNoteReachesFix: one stored plan in a flow; its pull request carries a /hold. The first land
// meets the /hold and the plan is stuck with a flow question. The reviewer takes the /hold back with a comment
// on the plan's file, and the owner answers with a free text: the plan's land is queued again with
// that text as its note, the flow shows it, and the land's fix session gets it in its brief under "A note
// from the owner", above the comment to fix, and is told so in its prompt (SPEC N1, N2).
func TestE2EV216FlowNoteReachesFix(t *testing.T) {
	fullSet(t)
	t.Parallel()
	delta := flowPlan{name: "delta", prefix: "fd", title: "Plan delta", pkg: "1.1", file: "notes/d.txt"}
	const ask = "say which release this file is for"
	const note = "ignore the naming nit and keep the old function name"
	hold := map[string]map[string]any{delta.head(): {"comments": []GHComment{{ID: 901, Author: Reviewer, Body: "/hold"}}}}
	h, f := flowHarness(t, hold, delta)
	head := h.Git("rev-parse", "HEAD")

	id := createFlow(t, h, delta.name).Flow
	qid := "f:" + id + ":" + delta.name
	st := waitFlow(t, h, id, "delta stuck on the /hold", func(st flow.State) bool {
		return planOf(st, delta.name).State == flow.PlanStuck
	})
	d := planOf(st, delta.name)
	if d.Question != qid || d.PR == 0 || !strings.Contains(d.Reason, "/hold") {
		t.Fatalf("delta stuck as %+v; want question %s and the /hold as its reason\n%s", d, qid, flowDump(t, h, id))
	}
	if d.Note != "" {
		t.Errorf("delta's first land has the note %q; nobody gave one", d.Note)
	}
	if briefs := landBriefs(t, h); len(briefs) != 0 {
		t.Errorf("the held land started a fix session: %v", briefs)
	}

	// The fix session of the next land records its prompt, fixes the comment on the plan's file and replies.
	n := d.PR
	h.Script(fmt.Sprintf("pr-%d", n), []Step{
		{"record_prompt": fmt.Sprintf("pr-%d.prompt.txt", n)},
		{"write": delta.file, "text": "for the next release\n"},
		{"commit": fmt.Sprintf("fix(#%d): as the review asked", n)},
		{"report": fmt.Sprintf("PACKAGE: pr-%d\nREPLY 902 fixed: said which release %s is for\nSTATUS: done\n", n, delta.file)},
	})
	// The reviewer takes the /hold back and leaves a comment on the plan's file, after the push: open to fix.
	pr := rawPR(t, f, n)
	pr["comments"] = []GHComment{{ID: 902, Thread: "T1", Author: Reviewer, Path: delta.file, Line: 1, Body: ask,
		At: time.Now().UTC().Add(time.Minute)}}
	f.write(fmt.Sprintf("pr-%d.json", n), pr)

	if out := mustRun(t, h, 0, append([]string{"flow", "answer", id, delta.name}, strings.Fields(note)...)...); !strings.Contains(out, "queued again") {
		t.Errorf("flow answer with a note said:\n%s", out)
	}
	st = waitFlow(t, h, id, "the flow finished", func(st flow.State) bool { return st.Status == flow.FlowFinished })
	d = planOf(st, delta.name)
	if d.State != flow.PlanMerged || d.Note != note {
		t.Fatalf("delta at the end: %+v; want merged with the note %q\n%s", d, note, flowDump(t, h, id))
	}

	// The flow's status shows the note next to the land it went to.
	var status mcp.FlowStatusOut
	if out := mustRun(t, h, 0, "flow", "status", id, "--json"); json.Unmarshal([]byte(out), &status) != nil {
		t.Fatalf("flow status --json:\n%s", out)
	}
	for _, p := range status.Plans {
		if p.Plan == delta.name && p.Note != note {
			t.Errorf("flow status shows delta's note as %q, want %q", p.Note, note)
		}
	}
	landing := 0
	for _, e := range flowEvents(t, h, id) {
		if e.Type == "plan.landing" && e.Plan == delta.name && strings.Contains(string(e.Data), note) {
			landing++
		}
	}
	if landing == 0 {
		t.Errorf("no plan.landing event of delta carries the note\n%s", flowDump(t, h, id))
	}

	// The fix session: one, with the note under its heading above the comment to fix.
	briefs := landBriefs(t, h)
	if len(briefs) != 1 {
		t.Fatalf("fix session briefs %v, want one: the land after the answer\n%s", briefs, flowDump(t, h, id))
	}
	for file, b := range briefs {
		at, noteAt, askAt := strings.Index(b, noteHeading), strings.Index(b, note), strings.Index(b, ask)
		if at < 0 || noteAt < at {
			t.Errorf("%s lacks the note under %q:\n%s", file, noteHeading, b)
		}
		if askAt < 0 || askAt < noteAt {
			t.Errorf("%s: the comment to fix at %d, the note at %d; want the comment, after the note:\n%s", file, askAt, noteAt, b)
		}
	}
	prompt, err := os.ReadFile(filepath.Join(h.FakeDir, fmt.Sprintf("pr-%d.prompt.txt", n)))
	if err != nil {
		t.Fatalf("the fix session recorded no prompt: %v\n%s", err, flowDump(t, h, id))
	}
	if !strings.Contains(string(prompt), "A note from the owner") {
		t.Errorf("the fix session's prompt does not point at the note:\n%s", prompt)
	}
	if reads := landReads(t, h)[n]; len(reads) != 2 || reads[0] != "hold" || reads[1] != "reviewed" {
		t.Errorf("the lands read #%d as %q, want [hold reviewed]", n, reads)
	}
	if !remoteHas(h, f, Base, delta.file) {
		t.Errorf("%s is not on %s", delta.file, Base)
	}
	mainUnchanged(t, h, head)
}
