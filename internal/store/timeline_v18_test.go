package store_test

import (
	"reflect"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// TestTimelineLandCIAndMerging: a land's pull request waits for its checks after the push (ci) and is then
// merged (merging) up to the run's end; checks the land ran on this machine show as checking.
func TestTimelineLandCIAndMerging(t *testing.T) {
	t.Parallel()
	st, clk, _ := openHand(t)
	h := newHand(t, st, clk, "example-app", core.LandPrefix, handT0)
	prs := []core.PackageID{core.LandPkg(1), core.LandPkg(2)}
	h.at(0, core.EvRunStarted, 0, "", core.RunStartedData{Project: "example-app", Prefix: core.LandPrefix, Max: 2,
		Batches: [][]core.PackageID{prs}})
	h.at(0, core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: prs})
	h.at(0, core.EvLandRead, 0, prs[0], core.LandReadData{Number: 1, Answer: "approved", Action: "fix_merge"})
	h.at(0, core.EvLandRead, 0, prs[1], core.LandReadData{Number: 2, Answer: "approved", Action: "merge"})
	h.at(0, core.EvPkgQueued, 1, prs[0], core.PkgQueuedData{Class: "bare"})
	h.at(1, core.EvPkgAdmitted, 1, prs[0], core.PkgAdmittedData{WaitedMS: 60000})
	h.at(1, core.EvSessionStarted, 1, prs[0], core.SessionStartedData{Kind: "package", Model: "m"})
	h.at(3, core.EvLandCI, 0, prs[1], core.LandCIData{Number: 2, State: core.CIBlocked})
	h.at(10, core.EvSessionExited, 1, prs[0], core.SessionExitedData{DurationMS: 540000, Usage: cost(1)})
	h.at(11, core.EvLandPushed, 0, prs[0], core.LandPushedData{Number: 1, Head: "aaaa"})
	h.at(12, core.EvLandLocalChecks, 0, prs[1], core.LandLocalChecksData{PR: 2, Source: core.LocalSourceMake, OK: true})
	h.at(13, core.EvLandMerged, 0, prs[1], core.LandMergedData{Number: 2, Method: "squash"})
	h.at(13, core.EvPkgFinalized, 1, prs[1], core.PkgFinalizedData{Verdict: core.VerdictMerged})
	h.at(20, core.EvLandCI, 0, prs[0], core.LandCIData{Number: 1, State: core.CIPass})
	h.at(21, core.EvLandMerged, 0, prs[0], core.LandMergedData{Number: 1, Method: "squash"})
	h.at(21, core.EvPkgFinalized, 1, prs[0], core.PkgFinalizedData{Verdict: core.VerdictMerged})
	h.at(21, core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunFinished})

	tl, err := st.Query().Timeline(h.r.ID())
	if err != nil {
		t.Fatal(err)
	}
	want := []core.TimelineRow{
		{Pkg: prs[0], Batch: 1, Kind: core.RowPackage, Verdict: core.PkgMerged, Spans: []core.Span{
			span(core.SpanQueued, h, 0, 1, "", true),
			span(core.SpanRunning, h, 1, 10, "", true),
			span(core.SpanCI, h, 11, 20, "", true),
			span(core.SpanMerging, h, 20, 21, "", true)}},
		{Pkg: prs[1], Batch: 1, Kind: core.RowPackage, Verdict: core.PkgMerged, Spans: []core.Span{
			span(core.SpanCI, h, 0, 3, "", true),
			span(core.SpanChecking, h, 3, 12, core.LocalSourceMake, true),
			span(core.SpanMerging, h, 12, 13, "", true)}},
	}
	if !reflect.DeepEqual(tl.Rows, want) {
		t.Fatalf("rows\n%+v\nwant\n%+v", tl.Rows, want)
	}
	last := tl.Rows[0].Spans[len(tl.Rows[0].Spans)-1]
	if !last.End.Equal(tl.End) || !tl.End.Equal(h.min(21)) {
		t.Fatalf("the merge ends at %v, the run at %v", last.End, tl.End)
	}
	// The wait for CI and the merge are not sessions: they count neither as session time nor as one at once.
	if tl.MaxAtOnce != 1 || tl.Sessions != h.min(10).Sub(h.min(1)) {
		t.Fatalf("sessions %v, at once %d", tl.Sessions, tl.MaxAtOnce)
	}
}

// TestTimelineLandStillWaitingForCI: a pull request whose checks are not in yet waits up to now.
func TestTimelineLandStillWaitingForCI(t *testing.T) {
	t.Parallel()
	st, clk, _ := openHand(t)
	h := newHand(t, st, clk, "example-app", core.LandPrefix, handT0)
	prs := []core.PackageID{core.LandPkg(4)}
	h.at(0, core.EvRunStarted, 0, "", core.RunStartedData{Project: "example-app", Prefix: core.LandPrefix, Max: 1,
		Batches: [][]core.PackageID{prs}})
	h.at(0, core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: prs})
	h.at(2, core.EvLandRead, 0, prs[0], core.LandReadData{Number: 4, Answer: "approved", Action: "merge"})
	clk.Set(h.min(9))
	tl, err := st.Query().Timeline(h.r.ID())
	if err != nil {
		t.Fatal(err)
	}
	if len(tl.Rows) != 1 || !reflect.DeepEqual(tl.Rows[0].Spans, []core.Span{span(core.SpanCI, h, 2, 9, "", true)}) {
		t.Fatalf("%+v", tl.Rows)
	}
}
