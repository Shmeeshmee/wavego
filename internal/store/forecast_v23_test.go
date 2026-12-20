package store_test

import (
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// v2.3 SPEC §5: the forecast of an active run is now plus what is left. The history is forecastHistory's:
// bare (m, medium) packages 17.5 / 25 / 32.5 minutes, $1.75 / 2.50 / 3.25; integrations 4.5 / 5 / 5.5
// minutes, $0.15 / 0.20 / 0.25; basis 4 packages and 2 integrations.

// forecastAt is the forecast of h's run with the clock at m minutes from its start.
func forecastAt(t *testing.T, st *store.Store, clk *core.FakeClock, h *hand, m float64) core.Forecast {
	t.Helper()
	clk.Set(h.min(m))
	f, err := st.Query().Forecast(h.r.ID())
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func startBare(h *hand, m float64, id core.PackageID) {
	h.at(m, core.EvPkgQueued, 1, id, core.PkgQueuedData{Class: "bare"})
	h.at(m, core.EvPkgAdmitted, 1, id, core.PkgAdmittedData{})
	h.at(m, core.EvSessionStarted, 1, id, core.SessionStartedData{Kind: "package", Model: "m", Effort: "medium"})
}

// TestForecastRunsPastItsMedian: one bare package runs on; its finish moves later, and past its median the
// third quartile is what it counts.
func TestForecastRunsPastItsMedian(t *testing.T) {
	t.Parallel()
	st, clk, home := openHand(t)
	forecastHistory(t, home)
	h := newHand(t, st, clk, "example-app", "late", handT0)
	h.at(0, core.EvRunStarted, 0, "", core.RunStartedData{Project: "example-app", Prefix: "late", Max: 2,
		Batches: [][]core.PackageID{{"1.1"}}})
	h.at(0, core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: []core.PackageID{"1.1"}})
	startBare(h, 0, "1.1")
	cost, low, high := 2.5+0.2, 1.75+0.15, 3.25+0.25

	// At 10: 15 (7.5, 22.5) left of 1.1, then its integration.
	f10 := forecastAt(t, st, clk, h, 10)
	checkForecast(t, "at 10", f10, h.min(10), 6, 2, 15+5, 7.5+4.5, 22.5+5.5, cost, low, high)
	// At 30, past the median of 25: the third quartile, 32.5 - 30 = 2.5, for the low and the median alike.
	f30 := forecastAt(t, st, clk, h, 30)
	checkForecast(t, "at 30", f30, h.min(30), 6, 2, 2.5+5, 2.5+4.5, 2.5+5.5, cost, low, high)
	// At 40, past the third quartile: a minute.
	f40 := forecastAt(t, st, clk, h, 40)
	checkForecast(t, "at 40", f40, h.min(40), 6, 2, 1+5, 1+4.5, 1+5.5, cost, low, high)
	if !f30.Finish.After(f10.Finish) || !f40.Finish.After(f30.Finish) {
		t.Fatalf("the finish does not move later: %v, %v, %v", f10.Finish, f30.Finish, f40.Finish)
	}
}

// TestForecastEndsEarly: two packages end well before their medians; the finish moves earlier. Once nothing
// is left the finish would be now: it is now plus a minute and overdue. The ended run's forecast is as at its
// start, untouched by either.
func TestForecastEndsEarly(t *testing.T) {
	t.Parallel()
	st, clk, home := openHand(t)
	forecastHistory(t, home)
	h := newHand(t, st, clk, "example-app", "early", handT0)
	b1 := []core.PackageID{"1.1", "1.2"}
	h.at(0, core.EvRunStarted, 0, "", core.RunStartedData{Project: "example-app", Prefix: "early", Max: 2,
		Batches: [][]core.PackageID{b1}})
	h.at(0, core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: b1})
	startBare(h, 0, "1.1")
	startBare(h, 0, "1.2")
	end := func(m float64, id core.PackageID) {
		h.at(m, core.EvSessionExited, 1, id, core.SessionExitedData{DurationMS: 60000, Usage: core.Usage{CostUSD: 1}})
		h.at(m, core.EvPkgFinalized, 1, id, core.PkgFinalizedData{Verdict: core.VerdictDone})
	}

	// At 5: 20 (12.5, 27.5) left of each, side by side, then the integration.
	f5 := forecastAt(t, st, clk, h, 5)
	checkForecast(t, "at 5", f5, h.min(5), 6, 3, 20+5, 12.5+4.5, 27.5+5.5,
		2*2.5+0.2, 2*1.75+0.15, 2*3.25+0.25)
	end(6, "1.1")
	end(7, "1.2")
	// At 7: only the integration is left, in full.
	f7 := forecastAt(t, st, clk, h, 7)
	checkForecast(t, "at 7", f7, h.min(7), 2, 1, 5, 4.5, 5.5, 2+0.2, 2+0.15, 2+0.25)
	if !f7.Finish.Before(f5.Finish) {
		t.Fatalf("the finish does not move earlier: %v, then %v", f5.Finish, f7.Finish)
	}

	h.at(8, core.EvSessionStarted, 1, "batch-1", core.SessionStartedData{Kind: "integration"})
	h.at(12, core.EvSessionExited, 1, "batch-1", core.SessionExitedData{DurationMS: 240000})
	h.at(12, core.EvIntegrationFinished, 1, "batch-1", core.IntegrationFinishedData{OK: true})
	// At 20, the run not over yet and nothing left: the finish would be now; it is now plus a minute, overdue.
	f20 := forecastAt(t, st, clk, h, 20)
	at21 := h.min(21)
	if f20.Reason != store.ForecastOverdue || !f20.Finish.Equal(at21) || !f20.FinishLow.Equal(at21) ||
		!f20.FinishHigh.Equal(at21) || f20.Remaining != 0 {
		t.Fatalf("nothing left: %+v, want finish %v and overdue", f20, at21)
	}

	// Ended: as at its start, 25 (17.5, 32.5) side by side, then 5 (4.5, 5.5); in the past, as it should be.
	h.at(21, core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunFinished})
	fEnd := forecastAt(t, st, clk, h, 500)
	checkForecast(t, "ended", fEnd, handT0, 6, 3, 25+5, 17.5+4.5, 32.5+5.5, 2*2.5+0.2, 2*1.75+0.15, 2*3.25+0.25)
}
