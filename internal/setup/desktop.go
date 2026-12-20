package setup

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const desktopStep = "claude desktop mcp"

// desktopEntry is wavego's server entry in the Claude Desktop config.
type desktopEntry struct {
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

// stepDesktop registers wavego in the Claude Desktop config (SPEC Q5). It owns only the "wavego" key of
// "mcpServers"; every other key and server is kept as it was.
func stepDesktop(o Options) Step {
	s := Step{Name: desktopStep}
	if o.NoDesktop {
		s.Status, s.Detail = Skipped, "--no-desktop"
		return s
	}
	o = o.defaults()
	if o.Exe == "" {
		s.Status, s.Detail = Failed, "the path of the running binary is unknown"
		return s
	}
	path := o.DesktopConfig
	explicit := path != ""
	if !explicit {
		dir := filepath.Join(o.ConfigHome, "Claude")
		if o.ConfigHome == "" || !isDir(dir) {
			s.Status, s.Detail = Skipped, "Claude Desktop not found"
			s.Fix = "pass --desktop-config <file> with the path of claude_desktop_config.json"
			return s
		}
		path = filepath.Join(dir, "claude_desktop_config.json")
	}
	fix := "repair " + path + " or pass --desktop-config <file>"
	want := desktopEntry{Command: o.Exe, Args: []string{"mcp"}}

	old, err := os.ReadFile(path)
	exists := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		s.Status, s.Detail, s.Fix = Failed, fmt.Sprintf("read %s: %v", path, err), fix
		return s
	}
	top := map[string]json.RawMessage{}
	servers := map[string]json.RawMessage{}
	mode := os.FileMode(0o600)
	if exists {
		if fi, err := os.Stat(path); err == nil {
			mode = fi.Mode().Perm()
		}
		if err := json.Unmarshal(old, &top); err != nil || top == nil {
			s.Status, s.Detail, s.Fix = Failed, path+" is not a valid JSON object", fix
			return s
		}
		if raw, ok := top["mcpServers"]; ok {
			if err := json.Unmarshal(raw, &servers); err != nil || servers == nil {
				s.Status, s.Detail, s.Fix = Failed, "mcpServers in "+path+" is not an object", fix
				return s
			}
		}
		if raw, ok := servers["wavego"]; ok && entryEqual(raw, want) {
			s.Status, s.Detail = OK, path+" already has wavego"
			return s
		}
	}

	what := "add wavego to " + path
	if !exists {
		what = "create " + path + " with wavego"
	} else if _, ok := servers["wavego"]; ok {
		what = "update wavego in " + path
	}
	if o.DryRun {
		s.Status, s.Detail = Changed, "would change: "+what
		return s
	}

	entry, err := json.Marshal(want)
	if err != nil {
		s.Status, s.Detail = Failed, err.Error()
		return s
	}
	servers["wavego"] = entry
	if top["mcpServers"], err = json.Marshal(servers); err != nil {
		s.Status, s.Detail = Failed, err.Error()
		return s
	}
	data, err := json.MarshalIndent(top, "", "  ")
	if err != nil {
		s.Status, s.Detail = Failed, err.Error()
		return s
	}
	data = append(data, '\n')
	if explicit && !exists {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			s.Status, s.Detail, s.Fix = Failed, err.Error(), fix
			return s
		}
	}
	backup, err := backupAndWrite(o, path, data, mode)
	if err != nil {
		s.Status, s.Detail, s.Fix = Failed, fmt.Sprintf("write %s: %v", path, err), fix
		return s
	}
	s.Status, s.Detail = Changed, what+"; restart Claude Desktop"
	if backup != "" {
		s.Detail += " (backup " + backup + ")"
	}
	return s
}

// entryEqual reports whether raw is a server entry with want's command and args.
func entryEqual(raw json.RawMessage, want desktopEntry) bool {
	var got desktopEntry
	if err := json.Unmarshal(raw, &got); err != nil {
		return false
	}
	if got.Command != want.Command || len(got.Args) != len(want.Args) {
		return false
	}
	for i := range got.Args {
		if got.Args[i] != want.Args[i] {
			return false
		}
	}
	return true
}

// isDir reports whether p is an existing folder.
func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}
