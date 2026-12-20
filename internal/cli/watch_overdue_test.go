package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/store"
)

// An overdue forecast still shows its finish, and says it is overdue.
func TestForecastTextSaysOverdue(t *testing.T) {
	snap := activeSnap(t)
	r := snap.Runs[0]
	f := *r.Forecast
	f.Finish, f.Reason, f.Overdue = watchNow.Add(time.Minute), store.ForecastOverdue, true
	r.Forecast = &f
	got := forecastText(r, watchNow)
	if !strings.HasPrefix(got, "forecast: done about ") || !strings.HasSuffix(got, "; overdue") {
		t.Errorf("forecast line = %q, want the finish and \"; overdue\"", got)
	}
	f.Overdue, f.Reason = false, ""
	if got := forecastText(r, watchNow); strings.Contains(got, "overdue") {
		t.Errorf("forecast line = %q, want no overdue", got)
	}
}
