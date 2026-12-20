package sched

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/brief"
	"github.com/Shmeeshmee/wavego/internal/core"
)

// baseWorld is a stored world of two batches with a remote, whose integration briefs record the plan's base.
func baseWorld(t *testing.T) (*storedWorld, func() []string) {
	t.Helper()
	sw := newStoredWorld(t, "1.1", "2.1")
	sw.repo.remote = true
	var mu sync.Mutex
	var bases []string
	integrationBrief = func(in brief.IntegrationInput) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		bases = append(bases, in.Plan.Base)
		return "integrate", nil
	}
	return sw, func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), bases...) }
}

// prBases is the base of every pull request opened, in order.
func prBases(w *world) []string {
	var out []string
	for _, r := range w.pub.reqs {
		out = append(out, r.Base)
	}
	return out
}

// TestV214RunOnGivenBase: --from is where the feature branch is cut; the pull request, the packages and the
// integrations are on --base; both are recorded in run.json.
func TestV214RunOnGivenBase(t *testing.T) {
	sw, integrations := baseWorld(t)
	o := sw.opts()
	o.PR, o.Base, o.From = core.PRPlan, "flow/x", "origin/flow/x"
	if err := sw.wait(sw.start(o)); err != nil {
		t.Fatalf("run: %v\n%s", err, sw.out.String())
	}
	if got := sw.moving.made(); !reflect.DeepEqual(got, []string{"feat/tp from origin/flow/x"}) {
		t.Errorf("feature branch made %v", got)
	}
	if got := prBases(sw.world); !reflect.DeepEqual(got, []string{"flow/x"}) {
		t.Errorf("pull request bases %v", got)
	}
	if got := integrations(); !reflect.DeepEqual(got, []string{"flow/x", "flow/x"}) {
		t.Errorf("integration bases %v", got)
	}
	if b := sw.brief("2.1").Plan; b == nil || b.Base != "flow/x" {
		t.Errorf("package 2.1's plan %+v", b)
	}
	opts := runOptions(sw.store.only(t).Dir())
	if opts[optBase] != "flow/x" || opts[optFrom] != "origin/flow/x" {
		t.Errorf("run.json options %v", opts)
	}
	if !strings.Contains(sw.out.String(), "created feat/tp from origin/flow/x") {
		t.Errorf("output:\n%s", sw.out.String())
	}
}

// TestV214BatchPRsOnBase: with --pr batch the first batch's pull request goes into --base; without --from the
// branch is cut from --base.
func TestV214BatchPRsOnBase(t *testing.T) {
	sw, _ := baseWorld(t)
	o := sw.opts()
	o.PR, o.Base = core.PRBatch, "release"
	if err := sw.wait(sw.start(o)); err != nil {
		t.Fatalf("run: %v\n%s", err, sw.out.String())
	}
	if got := sw.moving.made(); !reflect.DeepEqual(got, []string{"feat/tp from release"}) {
		t.Errorf("feature branch made %v", got)
	}
	if got := prBases(sw.world); !reflect.DeepEqual(got, []string{"release", "pr/tp/batch-1"}) {
		t.Errorf("pull request bases %v", got)
	}
	if opts := runOptions(sw.store.only(t).Dir()); opts[optBase] != "release" || opts[optFrom] != "" {
		t.Errorf("run.json options %v", opts)
	}
}

// TestV214NoFlagsAsBefore: without --base and --from the branch is cut from the plan's base, the pull
// request goes there, and run.json records neither.
func TestV214NoFlagsAsBefore(t *testing.T) {
	sw, integrations := baseWorld(t)
	o := sw.opts()
	o.PR = core.PRPlan
	if err := sw.wait(sw.start(o)); err != nil {
		t.Fatalf("run: %v\n%s", err, sw.out.String())
	}
	if got := sw.moving.made(); !reflect.DeepEqual(got, []string{"feat/tp from main"}) {
		t.Errorf("feature branch made %v", got)
	}
	if got := prBases(sw.world); !reflect.DeepEqual(got, []string{"main"}) {
		t.Errorf("pull request bases %v", got)
	}
	if got := integrations(); !reflect.DeepEqual(got, []string{"main", "main"}) {
		t.Errorf("integration bases %v", got)
	}
	opts := runOptions(sw.store.only(t).Dir())
	if _, ok := opts[optBase]; ok {
		t.Errorf("run.json options %v", opts)
	}
	if _, ok := opts[optFrom]; ok {
		t.Errorf("run.json options %v", opts)
	}
}

// TestV214DryRunSaysFrom: the dry run names the commit it would cut the branch from and the pull request's
// base, and makes nothing.
func TestV214DryRunSaysFrom(t *testing.T) {
	sw, _ := baseWorld(t)
	o := sw.opts()
	o.DryRun, o.PR, o.Base, o.From = true, core.PRPlan, "flow/x", "origin/flow/x"
	if _, err := Run(context.Background(), sw.deps(), o); err != nil {
		t.Fatal(err)
	}
	out := sw.out.String()
	for _, want := range []string{"the run would make feat/tp from origin/flow/x", "pull request feat/tp -> flow/x"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if len(sw.moving.made()) > 0 || len(sw.store.runs) > 0 {
		t.Errorf("the dry run changed something: %v", sw.moving.made())
	}
}

// TestV214Refusals: --base or --from with --after, and a --from that does not resolve, are refused before
// anything is made.
func TestV214Refusals(t *testing.T) {
	sw, _ := baseWorld(t)
	sw.repo.goneBr = map[string]bool{"origin/nope": true}
	o := sw.opts()
	o.From = "origin/nope"
	_, err := Start(sw.deps(), o)
	if !isUsage(err) || !strings.Contains(err.Error(), "--from origin/nope does not resolve") {
		t.Errorf("unresolved --from: %v", err)
	}
	if len(sw.moving.made()) > 0 || len(sw.store.runs) > 0 {
		t.Errorf("a refusal changed something: %v", sw.moving.made())
	}
	for _, o := range []Options{{After: "tp-1", Base: "x"}, {After: "tp-1", From: "main"}, {After: "tp-1", Base: "x", DryRun: true}} {
		o.PlanDir, o.Source, o.All = "tp-plan", sw.src, true
		if _, err := Start(sw.deps(), o); !isUsage(err) || !strings.Contains(err.Error(), "with --after") {
			t.Errorf("%+v: %v", o, err)
		}
	}
	if len(sw.moving.made()) > 0 || len(sw.store.runs) > 0 {
		t.Errorf("a refusal changed something: %v", sw.moving.made())
	}
}

// TestV214ResumeKeepsBaseAndFrom: a stopped run on a given base resumes with both, and its pull request
// still goes into --base.
func TestV214ResumeKeepsBaseAndFrom(t *testing.T) {
	sw, integrations := baseWorld(t)
	sw.launc.scripts["2.1"] = func(core.SessionSpec) core.SessionResult { return core.SessionResult{Exit: 1} }
	o := sw.opts()
	o.PR, o.Base, o.From = core.PRPlan, "flow/x", "origin/flow/x"
	if err := sw.wait(sw.start(o)); !errors.Is(err, core.ErrStopped) {
		t.Fatalf("run: %v\n%s", err, sw.out.String())
	}
	id := sw.store.only(t).ID()
	rn, _, err := prepareResume(sw.deps(), id, Options{})
	if err != nil {
		t.Fatalf("resume checks: %v", err)
	}
	if rn.plan.Base != "flow/x" || rn.o.Base != "flow/x" || rn.o.From != "origin/flow/x" {
		t.Errorf("resumed base %q, options %q %q", rn.plan.Base, rn.o.Base, rn.o.From)
	}
	delete(sw.launc.scripts, "2.1")
	if err := Resume(context.Background(), sw.deps(), id, Options{}); err != nil {
		t.Fatalf("resume: %v\n%s", err, sw.out.String())
	}
	if got := prBases(sw.world); !reflect.DeepEqual(got, []string{"flow/x"}) {
		t.Errorf("pull request bases %v", got)
	}
	for _, b := range integrations() {
		if b != "flow/x" {
			t.Errorf("integration bases %v", integrations())
			break
		}
	}
	if opts := decodeOptions(encodeOptions(o, 3, core.PRPlan, false)); opts.Base != "flow/x" || opts.From != "origin/flow/x" {
		t.Errorf("options round trip %+v", opts)
	}
}

// isUsage reports whether err is a usage or precondition error.
func isUsage(err error) bool {
	var u *core.UsageError
	return errors.As(err, &u)
}
