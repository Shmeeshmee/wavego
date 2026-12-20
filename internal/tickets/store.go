// Package tickets turns labelled GitHub issues into plans, runs and pull requests (v2.8). This file is the
// ticket store: one JSON file per ticket in $WAVEGO_HOME/projects/<project>/tickets/<n>.json.
package tickets

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// rename is os.Rename; a test replaces it to stop a save between the write and the rename.
var rename = os.Rename

// Dir returns the folder of a project's tickets.
func Dir(home, project string) string {
	return filepath.Join(home, "projects", project, "tickets")
}

// Path returns the file of ticket n.
func Path(home, project string, n int) string {
	return filepath.Join(Dir(home, project), strconv.Itoa(n)+".json")
}

func checkProject(project string) error {
	if project == "" || project == "." || project == ".." || strings.ContainsAny(project, `/\`) {
		return fmt.Errorf("tickets: %q is not a project name", project)
	}
	return nil
}

// Save writes the ticket atomically: to a temporary file in the same folder, synced, then renamed over
// <n>.json, so a crash leaves either the old file or the new one.
func Save(home, project string, t core.Ticket) error {
	if err := checkProject(project); err != nil {
		return err
	}
	if t.Number <= 0 {
		return fmt.Errorf("tickets: save: issue number %d is not above 0", t.Number)
	}
	b, err := json.MarshalIndent(t, "", "  ")
	if err != nil {
		return fmt.Errorf("tickets: save #%d: %w", t.Number, err)
	}
	b = append(b, '\n')
	dir := Dir(home, project)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("tickets: create %s: %w", dir, err)
	}
	f, err := os.CreateTemp(dir, fmt.Sprintf(".%d-*.tmp", t.Number))
	if err != nil {
		return fmt.Errorf("tickets: save #%d: %w", t.Number, err)
	}
	tmp := f.Name()
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = rename(tmp, Path(home, project, t.Number))
	}
	if err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("tickets: save #%d: %w", t.Number, err)
	}
	return nil
}

// Load reads ticket n; found is false when the project has no such ticket.
func Load(home, project string, n int) (core.Ticket, bool, error) {
	if err := checkProject(project); err != nil {
		return core.Ticket{}, false, err
	}
	p := Path(home, project, n)
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return core.Ticket{}, false, nil
	}
	if err != nil {
		return core.Ticket{}, false, fmt.Errorf("tickets: read %s: %w", p, err)
	}
	var t core.Ticket
	if err := json.Unmarshal(b, &t); err != nil {
		return core.Ticket{}, false, fmt.Errorf("tickets: %s is not a ticket: %w", p, err)
	}
	return t, true, nil
}

// List reads every ticket of the project, sorted by number; a project without tickets gives none. Temporary
// files of a save in progress, or of one that crashed, are skipped.
func List(home, project string) ([]core.Ticket, error) {
	if err := checkProject(project); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(Dir(home, project))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("tickets: list %s: %w", project, err)
	}
	var out []core.Ticket
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || e.IsDir() {
			continue
		}
		n, err := strconv.Atoi(name)
		if err != nil || n <= 0 || strconv.Itoa(n) != name {
			continue
		}
		t, found, err := Load(home, project, n)
		if err != nil {
			return nil, err
		}
		if found {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Number < out[j].Number })
	return out, nil
}
