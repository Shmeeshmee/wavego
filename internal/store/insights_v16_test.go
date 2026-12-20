package store

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// TestHistoryPkgV16Fields: the fields of v1.6 are left out when zero, so older lines and newer ones read alike.
func TestHistoryPkgV16Fields(t *testing.T) {
	t.Parallel()
	b, err := json.Marshal(HistoryPkg{ID: "1.1"})
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"Sessions", "ReworkCost", "ForecastCost", "ForecastDuration"} {
		if strings.Contains(string(b), k) {
			t.Errorf("%s written when zero: %s", k, b)
		}
	}
	var p HistoryPkg
	if err := json.Unmarshal([]byte(`{"ID":"1.1","Sessions":2,"ReworkCost":0.5,"ForecastCost":1.25,"ForecastDuration":600000000000}`), &p); err != nil ||
		p.Sessions != 2 || p.ReworkCost != 0.5 || p.ForecastCost != 1.25 || p.ForecastDuration != 10*time.Minute {
		t.Fatalf("%v %+v", err, p)
	}
}
