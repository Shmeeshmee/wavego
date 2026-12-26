package web

import (
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// An overdue forecast keeps its values and is marked overdue, instead of reading as no forecast.
func TestForecastViewOverdue(t *testing.T) {
	now := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	fc := core.Forecast{Basis: 5, Remaining: 1, Reason: store.ForecastOverdue, Overdue: true,
		Finish: now.Add(time.Minute), FinishLow: now.Add(time.Minute), FinishHigh: now.Add(10 * time.Minute), Cost: 2}
	v := forecastView(fc, nil, time.Now(), time.UTC)
	if v.Reason != "" || !v.Overdue || v.Finish == "" {
		t.Errorf("view = %+v, want values with Overdue and no reason", v)
	}
	fc.Basis, fc.Overdue, fc.Reason = 0, false, "no history"
	if v := forecastView(fc, nil, time.Now(), time.UTC); v.Reason == "" || v.Overdue {
		t.Errorf("view = %+v, want a reason", v)
	}
}
