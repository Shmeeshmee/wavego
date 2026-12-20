// Package billing keeps, per repository, the mark that GitHub billing blocks its CI, and the texts that tell
// the owner (v2.14 SPEC B3).
package billing

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Mark is $WAVEGO_HOME/billing/<project>.json: the repository's CI is blocked by billing.
type Mark struct {
	BlockedSince time.Time `json:"blocked_since"`
	Reason       string    `json:"reason"`
	Link         string    `json:"link"` // "" until the repository's owner was read
	Notified     bool      `json:"notified"`
	// Waiting is set when the owner was told that pull requests wait on them (the setting off, or a merge
	// refused for required checks): a later refusal does not tell them again.
	Waiting     bool     `json:"waiting,omitempty"`
	MergedLocal []Merged `json:"merged_local"`
}

// Merged is a pull request merged on local checks while the mark stood.
type Merged struct {
	Number int       `json:"number"`
	URL    string    `json:"url"`
	At     time.Time `json:"time"`
}

// The billing pages a link points to.
const (
	UserLink = "https://github.com/settings/billing"
	orgLink  = "https://github.com/organizations/%s/settings/billing"
)

// Link is the billing page of a repository's owner: the organization's when the owner is one, else the
// signed-in user's.
func Link(owner string, organization bool) string {
	if organization && owner != "" {
		return fmt.Sprintf(orgLink, owner)
	}
	return UserLink
}

// Title is the title of the billing notifications of a project.
func Title(project string) string {
	return "wavego · " + project + " · billing"
}

func path(home, project string) string {
	return filepath.Join(home, "billing", project+".json")
}

// Load reads the project's mark; ok is false when there is none.
func Load(home, project string) (Mark, bool, error) {
	b, err := os.ReadFile(path(home, project))
	if errors.Is(err, os.ErrNotExist) {
		return Mark{}, false, nil
	}
	if err != nil {
		return Mark{}, false, fmt.Errorf("read the billing mark of %s: %w", project, err)
	}
	var m Mark
	if err := json.Unmarshal(b, &m); err != nil {
		return Mark{}, false, fmt.Errorf("read the billing mark of %s: %w", project, err)
	}
	return m, true, nil
}

// Save writes the project's mark.
func Save(home, project string, m Mark) error {
	p := path(home, project)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return fmt.Errorf("write the billing mark of %s: %w", project, err)
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("write the billing mark of %s: %w", project, err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), "."+project+".*.tmp")
	if err != nil {
		return fmt.Errorf("write the billing mark of %s: %w", project, err)
	}
	_, werr := tmp.Write(append(b, '\n'))
	cerr := tmp.Close()
	if werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp.Name(), p)
	}
	if werr != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("write the billing mark of %s: %w", project, werr)
	}
	return nil
}

// Clear removes the project's mark; no mark is not an error.
func Clear(home, project string) error {
	if err := os.Remove(path(home, project)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("clear the billing mark of %s: %w", project, err)
	}
	return nil
}

// StartText is the notification that billing blocks CI on repo; waiting when its pull requests wait on the
// owner.
func StartText(repo, link string, waiting bool) string {
	s := "GitHub billing is blocking CI on " + repo + ". "
	if waiting {
		s += repo + "'s pull requests are waiting on you until CI runs again."
	} else {
		s += "wavego is running the checks locally and carrying on; pull requests merged this way are marked " +
			"merged on local checks. Add funds or raise the limit when you can; nothing is waiting on you."
	}
	if link != "" {
		s += " " + link
	}
	return s
}

// EndText is the notification that CI runs again on repo, with what was merged on local checks meanwhile.
func EndText(repo string, merged []Merged) string {
	s := "CI runs again on " + repo + "."
	if len(merged) == 0 {
		return s
	}
	var parts []string
	for _, m := range merged {
		p := fmt.Sprintf("#%d", m.Number)
		if m.URL != "" {
			p += " " + m.URL
		}
		parts = append(parts, p)
	}
	return s + " Merged on local checks while billing was blocked: " + strings.Join(parts, ", ") + "."
}

// CopilotPhrases are the billing or limit reasons that, named in a review or comment by Copilot, make it
// blocked (SPEC B2). Matching ignores case.
var CopilotPhrases = []string{"billing", "spending limit", "quota", "premium requests", "usage limit", "payment"}

// CopilotReason returns the billing or limit phrase a review or comment by Copilot names, or "".
func CopilotReason(body string) string {
	b := strings.ToLower(body)
	for _, p := range CopilotPhrases {
		if strings.Contains(b, p) {
			return p
		}
	}
	return ""
}

// IsCopilot reports whether a login is Copilot's reviewer: copilot-pull-request-reviewer[bot] or Copilot, as
// the forge names it in reviews, comments and requested reviewers.
func IsCopilot(login string) bool {
	l := strings.ToLower(strings.TrimSpace(login))
	l = strings.TrimSuffix(l, "[bot]")
	return l == "copilot" || l == "copilot-pull-request-reviewer"
}
