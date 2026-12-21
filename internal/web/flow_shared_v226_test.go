package web

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/flow"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// TestFlowsPreviewShared: a preview says, per plan, the shared files that did not order it, as data and as
// lines drawn above the estimates (escaped), which flows.js already puts in; a refused preview says none.
func TestFlowsPreviewShared(t *testing.T) {
	t.Parallel()
	f := newFakeFlows()
	f.out = flow.CreateOut{Target: "main", Lanes: flow.Lanes{Deps: map[string][]string{}, Why: map[string][]string{},
		Lanes:  [][]string{{"v2.18"}, {"<v2.19>"}},
		Shared: map[string][]string{"<v2.19>": {"also changes docs/COMMANDS.md with v2.18 (merged at its land)"}}}}
	a := flowsServer(t, f)
	rec := a.do("POST", "/api/flows", testToken, `{"action":"preview","repo":"`+storetest.RepoA+`","plans":["v2.18","<v2.19>"]}`)
	var pv FlowPreview
	if err := json.Unmarshal(rec.Body.Bytes(), &pv); err != nil || len(pv.Lanes) != 2 {
		t.Fatalf("preview: %v %s", err, rec.Body)
	}
	if len(pv.Shared) != 1 || pv.Shared[0].Plan != "<v2.19>" || len(pv.Shared[0].Notes) != 1 {
		t.Fatalf("shared %+v", pv.Shared)
	}
	want := `<p class="meta flow-shared-note" data-plan="&lt;v2.19&gt;">&lt;v2.19&gt; also changes docs/COMMANDS.md with v2.18 (merged at its land)</p>`
	if !strings.Contains(string(pv.Estimate), want) {
		t.Errorf("the preview lacks %s:\n%s", want, pv.Estimate)
	}

	f.out = flow.CreateOut{Problems: []string{"alpha has an unfinished run"}, Lanes: f.out.Lanes}
	rec = a.do("POST", "/api/flows", testToken, `{"action":"preview","repo":"`+storetest.RepoA+`","plans":["alpha"]}`)
	if strings.Contains(rec.Body.String(), "also changes") {
		t.Errorf("a refused preview has notes: %s", rec.Body)
	}
}
