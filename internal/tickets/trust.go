package tickets

import (
	"fmt"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// TrustedLogins is the list of logins whose label counts (SPEC L1, L3): trusted, or when it is empty the login
// the forge is signed in as.
func TrustedLogins(f core.IssueForge, trusted []string) ([]string, error) {
	if len(trusted) > 0 {
		return trusted, nil
	}
	me, err := f.Me()
	if err != nil {
		return nil, fmt.Errorf("tickets: who is gh signed in as: %w", err)
	}
	if me = strings.TrimSpace(me); me == "" {
		return nil, fmt.Errorf("tickets: gh gave no login; run gh auth status, or set tickets.trusted")
	}
	return []string{me}, nil
}

// IsTrusted reports whether login is one of trusted. GitHub logins do not depend on case.
func IsTrusted(login string, trusted []string) bool {
	login = strings.TrimPrefix(strings.TrimSpace(login), "@")
	if login == "" {
		return false
	}
	for _, t := range trusted {
		if strings.EqualFold(strings.TrimPrefix(strings.TrimSpace(t), "@"), login) {
			return true
		}
	}
	return false
}

// CheckLabel applies SPEC L3 to one label of issue number: by is who made the latest "labeled" event that put
// it there ("" when there is none), ok whether by is trusted.
func CheckLabel(f core.IssueForge, number int, label string, trusted []string) (by string, ok bool, err error) {
	by, _, found, err := f.LabeledBy(number, label)
	if err != nil {
		return "", false, fmt.Errorf("tickets: who labelled #%d %s: %w", number, label, err)
	}
	if !found {
		return "", false, nil
	}
	return by, IsTrusted(by, trusted), nil
}
