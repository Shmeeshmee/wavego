package triage

import (
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/brief"
	"github.com/Shmeeshmee/wavego/internal/core"
)

var validateKill = core.MemKillData{Cause: core.KillCap, Cap: 8 << 30, Process: "validate", PID: 4231, Bytes: 8 << 30, N: 1, SampleAgeMS: 4600,
	SampleBytes: 150 << 20, Command: "python3 - <<'EOF'\nprint('x')\nEOF\ngo run ./cmd/gensamples; go run ./cmd/validate | tail -30"}

func killed(k ...core.MemKillData) []brief.TriagePackage {
	return []brief.TriagePackage{{ID: "2.1", Memory: &brief.MemoryEvidence{Kills: k, Cause: core.KillCap, End: "killed by the memory cap of 8G"}}}
}

// TestNamedProcessIsNeverPlainlyResumed: the next step becomes a resume with a note that names the command and the process.
func TestNamedProcessIsNeverPlainlyResumed(t *testing.T) {
	for _, next := range []string{"resume as it is", "Resume as it is.\nRun `wavego resume r-1`. First check whether the edit landed.", "**resume as it is**", "`wavego resume r-1`", "resume"} {
		r, text, changed := hold(Result{Cause: "A cap too low.", Kind: KindMemory, Next: next, Confidence: "medium", Finished: true}, "r-1", killed(validateKill))
		if !changed || plainResume(r.Next) || strings.Contains(r.Next, "`wavego resume r-1`") {
			t.Errorf("%q became %q", next, r.Next)
		}
		for _, want := range []string{"resume with a note\n`wavego resume r-1 --note '", "validate (pid 4231)", "go run ./cmd/validate | tail -30", "Do not run it again unchanged"} {
			if !strings.Contains(r.Next, want) {
				t.Errorf("%q: the next step lacks %q:\n%s", next, want, r.Next)
			}
		}
		if p, err := Parse([]byte(text)); err != nil || p.Next != r.Next || p.Cause != r.Cause || p.Kind != KindMemory || p.Confidence != "medium" {
			t.Errorf("triage.md reads back as %+v, %v", p, err)
		}
		if strings.Contains(next, "landed") && !strings.Contains(r.Next, "whether the edit landed") {
			t.Errorf("the rest of the advice is lost:\n%s", r.Next)
		}
	}
	for _, next := range []string{"fix this first: the loop never ends", "change the plan", "resume with a note\nfix the loop"} {
		if r, _, changed := hold(Result{Cause: "c", Kind: KindCode, Next: next}, "r-1", killed(validateKill)); changed || r.Next != next {
			t.Errorf("%q was changed to %q", next, r.Next)
		}
	}
	// Without a named process a plain resume may stand.
	if _, _, changed := hold(Result{Cause: "c", Kind: KindMemory, Next: "resume as it is"}, "r-1", killed(core.MemKillData{Cause: core.KillCap})); changed {
		t.Error("an unnamed kill changed the next step")
	}
	if _, _, changed := hold(Result{Cause: "c", Kind: KindFlaky, Next: "resume as it is"}, "r-1", []brief.TriagePackage{{ID: "1.1"}}); changed {
		t.Error("a run without a kill was changed")
	}
}

// TestUnknownCauseIsSaid: a kill nobody can explain is not called a memory problem of wavego.
func TestUnknownCauseIsSaid(t *testing.T) {
	pkgs := []brief.TriagePackage{{ID: "2.1", Memory: &brief.MemoryEvidence{Cause: core.KillUnknown, End: "killed by SIGKILL; the cause is not known"}}}
	r, text, changed := hold(Result{Cause: "wavego's cap was too low.", Kind: KindMemory, Next: "resume as it is", Confidence: "high"}, "r-1", pkgs)
	if !changed || r.Kind != KindUnknown || !strings.HasPrefix(r.Cause, "What killed the session of 2.1 is not known") || !strings.Contains(text, "## Kind\n\nunknown") {
		t.Errorf("%v %+v", changed, r)
	}
}

func TestMemoryEvidence(t *testing.T) {
	ev := func(typ string, pkg core.PackageID, data any) core.Event {
		e := core.NewEvent(typ, data)
		e.Pkg = pkg
		return e
	}
	old := validateKill
	old.Process = "old"
	evs := []core.Event{
		ev(core.EvSessionStarted, "2.1", core.SessionStartedData{}), ev(core.EvMemKill, "2.1", old),
		ev(core.EvSessionExited, "2.1", core.SessionExitedData{}),
		ev(core.EvSessionStarted, "2.1", core.SessionStartedData{}), ev(core.EvMemKill, "2.1", validateKill),
		ev(core.EvSessionExited, "2.1", core.SessionExitedData{OOM: true, KillCause: core.KillCap, Error: "killed by the memory cap of 8G"}),
		ev(core.EvSessionExited, "2.2", core.SessionExitedData{Exit: 1, Error: "claude exited 1"}),
	}
	m := memoryEvidence(evs, "2.1")
	if k, ok := m.Named(); !ok || k != validateKill || len(m.Kills) != 1 || m.End != "killed by the memory cap of 8G" {
		t.Errorf("evidence %+v", m)
	}
	if m := memoryEvidence(evs, "2.2"); m != nil {
		t.Errorf("a session nobody killed has evidence: %+v", m)
	}
	out, err := brief.Triage(brief.TriageInput{Run: "r-1", Repo: "/r", BriefPath: "/b", OutPath: "/o",
		Packages: []brief.TriagePackage{{ID: "2.1", Memory: m}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"### Memory evidence", "cap of 8G was reached", "process `validate` (pid 4231) had 8G", "last memory sample was 4.6 s old and read 150M", "go run ./cmd/validate"} {
		if !strings.Contains(out.Brief, want) {
			t.Errorf("the brief lacks %q", want)
		}
	}
}
