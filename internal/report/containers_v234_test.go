package report_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/report"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

func containersView(t *testing.T, finish bool) *report.View {
	t.Helper()
	home := t.TempDir()
	id := storetest.SeedContainers(t, home, finish)
	st, err := store.OpenWith(home, store.Options{Clock: core.NewFakeClock(now), NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	r, err := st.OpenRun(id)
	if err != nil {
		t.Fatal(err)
	}
	v, err := report.Load(r)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// v2.34 SPEC C6: the status and the run report of a run whose packages use containers.
func TestContainersGolden(t *testing.T) {
	at := storetest.Start.Add(18 * time.Minute)
	for name, finish := range map[string]bool{"running": false, "finished": true} {
		t.Run(name, func(t *testing.T) {
			v := containersView(t, finish)
			var status bytes.Buffer
			if err := v.WriteStatus(&status, at); err != nil {
				t.Fatal(err)
			}
			golden(t, "containers-status-"+name, status.String())
			golden(t, "containers-report-"+name, strings.ReplaceAll(v.Markdown(at), v.Dir, "RUNDIR"))
			b, err := report.JSON(v.Doc(at).Batches)
			if err != nil {
				t.Fatal(err)
			}
			golden(t, "containers-doc-"+name, string(b))
		})
	}
}

// A run without containers says nothing of them; its golden files are those of before.
func TestNoContainersText(t *testing.T) {
	f := setup(t)
	v := f.view(t, f.finished)
	var status bytes.Buffer
	if err := v.WriteStatus(&status, now); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(v.Doc(now))
	if err != nil {
		t.Fatal(err)
	}
	for what, s := range map[string]string{"status": status.String(), "report": v.Markdown(now), "json": string(b)} {
		if strings.Contains(strings.ToLower(s), "containers") {
			t.Errorf("the %s speaks of containers:\n%s", what, s)
		}
	}
}
