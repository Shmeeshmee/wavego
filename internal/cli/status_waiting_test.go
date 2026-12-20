package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/report/reporttest"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// TestStatusOfAWaitingLand: `wavego status` of a land with pull requests waiting on the owner prints what
// the report package's golden file holds: the status line counting them apart, the table, and one action
// line for each waiting pull request.
func TestStatusOfAWaitingLand(t *testing.T) {
	old := time.Local
	time.Local = time.UTC // the run id is made in the local time zone; the golden file's is in UTC
	t.Cleanup(func() { time.Local = old })
	home, _ := textSetup(t)
	id := reporttest.SeedWaitingLand(t, home, storetest.Start.Add(9*24*time.Hour))
	out, errOut, code := textRun("status", id)
	if code != 0 {
		t.Fatalf("exit %d\n%s%s", code, out, errOut)
	}
	want, err := os.ReadFile(filepath.Join("..", "report", "testdata", "land-waiting-status.golden"))
	if err != nil {
		t.Fatal(err)
	}
	// The paused queue of textSetup comes first; the rest is the land's status.
	if i := strings.Index(out, "run "+id); i < 0 || out[i:] != string(want) {
		t.Fatalf("status differs from report/testdata/land-waiting-status.golden:\n%s", out)
	}
}
