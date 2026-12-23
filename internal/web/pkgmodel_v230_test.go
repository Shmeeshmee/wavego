package web

import (
	"html"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// TestPackageModelNote: the package page's Model says the model that ran and, in small print, the name asked
// for and where it came from; the JSON has both, and a run before v2.30 shows the model alone.
func TestPackageModelNote(t *testing.T) {
	const ran = "claude-opus-5-5"
	for _, c := range []struct{ name, from, asked, note string }{
		{"alias from the project", core.FromProject, "opus", "asked for opus, from the project's setting"},
		{"alias from the row", core.FromRow, "opus", "asked for opus, from the package's row"},
		{"the full name from the plan", core.FromPlan, "", "from the plan's header"},
		{"the full name from the machine", core.FromMachine, "", "from the machine's setting"},
		{"named nowhere", core.FromClaude, "", "chosen by the claude command"},
		{"no source", "", "opus", "asked for opus"},
		{"an older run", "", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := setup(t)
			run := f.planRun(t, "models", "docs/models", nil, []core.PackageID{"1.1"},
				ev(core.EvSessionStarted, 1, "1.1", core.SessionStartedData{Kind: core.KindPackage, Model: ran, ModelFrom: c.from, Asked: c.asked}))
			var p PkgPage
			f.api(t, "/api/runs/"+run.ID()+"/1.1", &p)
			if p.Pkg.Model != ran || p.Pkg.ModelFrom != c.from || p.Pkg.Asked != c.asked {
				t.Errorf("JSON: model %q from %q asked %q", p.Pkg.Model, p.Pkg.ModelFrom, p.Pkg.Asked)
			}
			want := `<dd class="model">` + ran
			if c.note != "" {
				want += ` <small class="why">` + c.note + `</small>`
			}
			if body := html.UnescapeString(f.page(t, "/runs/"+run.ID()+"/1.1")); !strings.Contains(body, want+"</dd>") {
				t.Errorf("the page lacks %q", want)
			}
		})
	}
}
