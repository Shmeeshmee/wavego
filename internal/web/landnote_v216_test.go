package web

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/flow"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// TestLandRunPageNote (v2.16 SPEC N1): a land run's page shows the owner's note from run.json above its pull
// request table, escaped, and a land with no note shows none.
func TestLandRunPageNote(t *testing.T) {
	t.Parallel()
	f := setup(t)
	id := storetest.SeedLand(t, f.st.Home(), f.clk.Now())
	if strings.Contains(f.page(t, "/runs/"+id, `<section id="pull-requests">`), "land-note") {
		t.Fatal("a land with no note shows one")
	}
	run, err := f.st.OpenRun(id)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(run.Dir(), "run.json")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	m["options"] = map[string]string{"note": "keep <b>the</b> name"}
	if b, err = json.Marshal(m); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
	var p RunPage
	f.api(t, "/api/runs/"+id, &p)
	if p.Note != "keep <b>the</b> name" {
		t.Fatalf("note %q", p.Note)
	}
	f.page(t, "/runs/"+id, `<p class="meta land-note">Note from the owner: keep &lt;b&gt;the&lt;/b&gt; name</p>`)
}

// TestFlowRowNote: a plan's note in flow state reaches its row on /flows.
func TestFlowRowNote(t *testing.T) {
	t.Parallel()
	s := &Server{}
	r := s.flowRow(flow.State{ID: "flow-1", Plans: []flow.PlanState{{Name: "v1", State: "landing", Land: "l1", Note: "keep it"}}})
	if len(r.Plans) != 1 || r.Plans[0].Note != "keep it" {
		t.Fatalf("rows %+v", r.Plans)
	}
}
