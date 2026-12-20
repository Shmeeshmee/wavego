package brief

import (
	"fmt"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/plan"
)

// noProgress is the line of a brief for a plan that keeps no PROGRESS.md (v1.9 N5).
const noProgress = "## No PROGRESS.md\n\nThis plan keeps no `PROGRESS.md`: wavego records the progress itself. Skip every " +
	"step that reads or updates one, wherever the plan's own text asks for it."

// source returns src, or the plan folder RepoRoot/Plan.Dir when src is nil, as before v1.9.
func source(src core.PlanSource, root string, p *core.Plan) core.PlanSource {
	if src != nil {
		return src
	}
	return plan.RepoDir(root, p.Dir)
}

// planLine is the header line that names the plan. Without a copy of the plan it names the plan's folder, as
// before v1.9; with one it names the copy, outside the repository, and says it must not be copied into it.
func planLine(p *core.Plan, folder, copyDir string) string {
	if copyDir == "" {
		return fmt.Sprintf("- Plan: `%s` (prefix `%s`)", folder, p.Prefix)
	}
	return fmt.Sprintf("- Plan: `%s` (prefix `%s`). The whole plan is in `%s`, the run's copy, outside the "+
		"repository: read it there, and never copy any of it into the repository.", p.Dir, p.Prefix, copyDir)
}

// readSource returns a plan file's trimmed content when the source has it and it is not empty.
func readSource(src core.PlanSource, name string) (string, bool) {
	data, err := src.ReadFile(name)
	if err != nil {
		return "", false
	}
	s := strings.TrimSpace(string(data))
	return s, s != ""
}

// carried is the brief's part with the wiring notes of earlier batches (v1.9 N6).
func carried(notes []string) string {
	var b strings.Builder
	b.WriteString("# Notes carried from earlier batches\n\nThe `wiring:` notes that packages of earlier batches " +
		"left for the last batch, word for word with their package. Apply those that concern your files; the " +
		"others belong to another package.\n")
	for _, n := range notes {
		if n = strings.TrimSpace(n); n != "" {
			b.WriteString("\n- " + n)
		}
	}
	return b.String()
}

// shared returns the integration brief's part with the plan's "Rules for every package" and "Check sets"
// sections and the first section of INTERFACES.md (the owners), in full (v1.9 N8); empty when the plan has
// none of them.
func shared(src core.PlanSource, p *core.Plan) string {
	var parts []string
	if impl, err := src.ReadFile("IMPLEMENTATION_PLAN.md"); err == nil {
		ids := make([]core.PackageID, 0, len(p.Packages))
		for _, pk := range p.Packages {
			ids = append(ids, pk.ID)
		}
		for _, h := range []string{"Rules for every package", "Check sets"} {
			if s, ok := md.Named(impl, h, ids); ok {
				parts = append(parts, strings.TrimSpace(s))
			}
		}
	}
	if data, err := src.ReadFile("INTERFACES.md"); err == nil {
		if s, ok := firstSection(data); ok {
			parts = append(parts, strings.TrimSpace(s))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "## The plan's shared sections\n\nThe plan's rules for every package, its check sets and the owners of " +
		"its files, in full, so that no plan file needs opening to begin.\n\n" + strings.Join(parts, "\n\n") + "\n"
}

// firstSection returns §1 of an INTERFACES.md, else its first second-level section.
func firstSection(data []byte) (string, bool) {
	if s, ok := md.NumberedSection(data, "1"); ok {
		return s, true
	}
	for _, h := range headings(data) {
		if strings.HasPrefix(h, "## ") {
			return md.Named(data, h, nil)
		}
	}
	return "", false
}
