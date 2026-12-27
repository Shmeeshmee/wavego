package shared

import (
	"context"
	"fmt"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// LoadAt is the file as it is in commit of the repository of dir; nil when the commit has none. What a run shares is
// what the file said in the commit the run started from, for the supervisor, also a resumed one, and for the checks.
func LoadAt(dir, commit string) (*File, error) {
	git := func(args ...string) (string, error) {
		out, stderr, code, err := core.ExecRunner{}.Run(context.Background(), dir, "git", args...)
		if err == nil && code != 0 {
			err = fmt.Errorf("git %s: exit %d: %s", args[0], code, strings.TrimSpace(stderr))
		}
		return out, err
	}
	out, err := git("ls-tree", "--full-tree", "--name-only", commit, "--", Path)
	if err != nil || strings.TrimSpace(out) == "" {
		return nil, err
	}
	if out, err = git("show", commit+":"+Path); err != nil {
		return nil, err
	}
	f, err := Parse([]byte(out), nil)
	if err != nil {
		return nil, fmt.Errorf("%s at the run's start: %w", Path, err)
	}
	return f, nil
}
