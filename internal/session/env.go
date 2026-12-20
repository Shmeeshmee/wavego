package session

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/config"
)

// Env returns base with the folders of cfg.Path in front of its PATH, in their order, each once: a folder of
// cfg.Path that PATH already holds is moved to the front, not repeated. The last PATH entry of base is the
// one that counts; the result has one PATH entry, at the end. An empty cfg.Path returns base as it is.
func Env(base []string, cfg config.Run) []string {
	if len(cfg.Path) == 0 {
		return base
	}
	sep := string(os.PathListSeparator)
	seen := map[string]bool{}
	var front []string
	for _, d := range cfg.Path {
		if d = strings.TrimSpace(d); d == "" {
			continue
		}
		d = filepath.Clean(d)
		if !seen[d] {
			seen[d] = true
			front = append(front, d)
		}
	}
	if len(front) == 0 {
		return base
	}
	path, out := "", make([]string, 0, len(base)+1)
	hasPath := false
	for _, kv := range base {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path, hasPath = v, true
			continue
		}
		out = append(out, kv)
	}
	if hasPath && path != "" {
		for _, d := range strings.Split(path, sep) {
			if d != "" && seen[filepath.Clean(d)] {
				continue
			}
			front = append(front, d)
		}
	}
	return append(out, "PATH="+strings.Join(front, sep))
}

// CheckMemEnv returns the environment entry that gives every `wavego check` of a session the plan's memory
// cap, checkMem from the plan's "# check-mem:" header; none when the plan has no such header (v2.7 §1 C3).
func CheckMemEnv(checkMem string) []string {
	if checkMem == "" {
		return nil
	}
	return []string{"WAVEGO_CHECK_MEM=" + checkMem}
}
