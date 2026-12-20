package brief

import (
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
)

//go:embed integrate.md
var builtinIntegrate string

// IntegratePrompt returns the integration prompt for a plan: the plan's INTEGRATE.md when it has one, else the
// built-in prompt with the plan's INTEGRATE_EXTRA.md (the parts for batch n) under it. Placeholders are the
// existing ones. builtin reports that the built-in prompt was used.
func IntegratePrompt(src core.PlanSource, batch int) (text string, builtin bool, err error) {
	data, err := src.ReadFile("INTEGRATE.md")
	if err == nil {
		return string(data), false, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "", false, fmt.Errorf("brief: cannot read %s: %w", filepath.Join(src.Path(), "INTEGRATE.md"), err)
	}
	text = BuiltinIntegrate()
	extra, err := src.ReadFile("INTEGRATE_EXTRA.md")
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return text, true, nil
	case err != nil:
		return "", true, fmt.Errorf("brief: cannot read %s: %w", filepath.Join(src.Path(), "INTEGRATE_EXTRA.md"), err)
	}
	if e := strings.TrimSpace(ForBatch(string(extra), batch)); e != "" {
		text = strings.TrimRight(text, "\n") + "\n\n" + e + "\n"
	}
	return text, true, nil
}

// BuiltinIntegrate is the embedded integration prompt (internal/brief/integrate.md).
func BuiltinIntegrate() string { return builtinIntegrate }

// batchOnly matches the heading of a part of INTEGRATE_EXTRA.md given to one batch: "## Batch 3 only", with any
// words after it, such as "(the last batch)".
var batchOnly = regexp.MustCompile(`(?i)^##\s+batch\s+(\d+)\s+only\b`)

// ForBatch returns INTEGRATE_EXTRA.md as batch n gets it: every "## Batch <m> only" part with m other than n is
// left out, up to the next heading of level one or two. Everything else is kept.
func ForBatch(extra string, n int) string {
	var out []string
	skip, fence := false, false
	for _, line := range strings.Split(strings.ReplaceAll(extra, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(line)
		if isFence(t) {
			fence = !fence
		}
		if !fence && !isFence(t) && (strings.HasPrefix(t, "# ") || strings.HasPrefix(t, "## ")) {
			skip = false
			if m := batchOnly.FindStringSubmatch(t); m != nil {
				b, _ := strconv.Atoi(m[1])
				skip = b != n
			}
		}
		if !skip {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

// WithCheckout puts the run checkout into an integration prompt's header as the folder to work in (v2.11 SPEC
// R4): a line before the run folder's, or at the top when the prompt has no such line.
func WithCheckout(prompt, dir string) string {
	if dir == "" {
		return prompt
	}
	line := fmt.Sprintf("- Run checkout, the folder to work in (on the feature branch): `%s`\n", dir)
	if i := strings.Index(prompt, "\n- Run folder: "); i >= 0 {
		return prompt[:i+1] + line + prompt[i+1:]
	}
	return line + "\n" + prompt
}
