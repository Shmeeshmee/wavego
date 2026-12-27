package session

import (
	"errors"
	"fmt"
	"io/fs"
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

// cacheVar is the variable that sets how long the prompt cache lives (docs/CLAUDE_CLI.md).
const cacheVar = "CLAUDE_CODE_PROMPT_CACHE_TTL"

// CacheEnv returns env with the lifetime of the prompt cache, run.cache, added. A variable that env or wavego's own
// environment already has is left alone, and an empty run.cache adds nothing (v2.32 SPEC S5).
func CacheEnv(env []string, cfg config.Run) []string {
	if _, set := os.LookupEnv(cacheVar); set || cfg.Cache == "" {
		return env
	}
	for _, kv := range env {
		if strings.HasPrefix(kv, cacheVar+"=") {
			return env
		}
	}
	return append(env, cacheVar+"="+cfg.Cache)
}

// ConfigFile is the name of a session's own copy of the config file, in its package folder.
const ConfigFile = "config.toml"

// ConfigEnv writes a copy of the owner's config file into dir and returns the environment entry that names it,
// so that nothing a session runs can change the owner's settings (v2.32 SPEC S4). Without a file of the owner's
// the copy is empty. Every start writes it anew, in place of whatever is there: a link is replaced, not followed.
func ConfigEnv(dir string) (string, error) {
	dir, err := filepath.Abs(dir) // the session runs in another folder
	if err != nil {
		return "", fmt.Errorf("session: the folder of the settings' copy: %w", err)
	}
	var b []byte
	if owner := config.Path(); owner != "" {
		if b, err = os.ReadFile(owner); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("session: read the config file to copy it for the session: %w", err)
		}
	}
	p := filepath.Join(dir, ConfigFile)
	tmp, err := os.CreateTemp(dir, ConfigFile+".*") // readable by the owner only
	if err == nil {
		_, err = tmp.Write(b)
		err = errors.Join(err, tmp.Close())
		if err == nil {
			err = os.Rename(tmp.Name(), p)
		}
		if err != nil {
			os.Remove(tmp.Name())
		}
	}
	if err != nil {
		return "", fmt.Errorf("session: write the session's copy of the config file: %w", err)
	}
	return "WAVEGO_CONFIG=" + p, nil
}
