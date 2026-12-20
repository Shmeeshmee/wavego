package budget

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"
)

// pathFields are the input fields of a tool call that name one file or folder, by tool (SPEC U1).
var pathFields = map[string][]string{
	"Read": {"file_path"}, "Edit": {"file_path"}, "Write": {"file_path"}, "MultiEdit": {"file_path"},
	"Grep": {"path", "pattern"}, "Glob": {"path", "pattern"},
}

// textFields are the input fields that hold free text a path may appear in, by tool.
var textFields = map[string][]string{"Bash": {"command"}}

// lineRange is the ":from-to" a Reads entry may carry after its path.
var lineRange = regexp.MustCompile(`:\d+(-\d+)?$`)

// Used splits the inlined reads of a brief (repository-relative paths) into those the session's tool calls or
// its report referred to and those it never used (SPEC U1). A path field matches when it is the file's
// repository-relative path, the file in the worktree or the main checkout, or ends with "/<its path>"; a
// Bash command or the report matches when it contains the path as a whole word. An entry's line range is
// dropped, and an entry named twice counts once. Both lists keep the order of inlined; no inlined reads give
// the zero Use.
func Used(inlined []string, worktree, repoRoot string, tools []ToolInput, report string) Use {
	var paths, texts []string
	for _, t := range tools {
		if len(pathFields[t.Name]) == 0 && len(textFields[t.Name]) == 0 {
			continue
		}
		var in map[string]any
		if json.Unmarshal(t.Input, &in) != nil {
			continue
		}
		for _, k := range pathFields[t.Name] {
			if s, ok := in[k].(string); ok && s != "" {
				paths = append(paths, filepath.ToSlash(filepath.Clean(s)))
			}
		}
		for _, k := range textFields[t.Name] {
			if s, ok := in[k].(string); ok && s != "" {
				texts = append(texts, s)
			}
		}
	}
	if report != "" {
		texts = append(texts, report)
	}
	var u Use
	seen := map[string]bool{}
	for _, entry := range inlined {
		rel := filepath.ToSlash(filepath.Clean(lineRange.ReplaceAllString(entry, "")))
		if rel == "" || rel == "." || seen[rel] {
			continue
		}
		seen[rel] = true
		if usedIn(rel, worktree, repoRoot, paths, texts) {
			u.Used = append(u.Used, rel)
		} else {
			u.Unused = append(u.Unused, rel)
		}
	}
	return u
}

// usedIn reports whether a path field names rel or a text contains it.
func usedIn(rel, worktree, repoRoot string, paths, texts []string) bool {
	for _, p := range paths {
		if p == rel || strings.HasSuffix(p, "/"+rel) {
			return true
		}
		for _, base := range []string{worktree, repoRoot} {
			if base != "" && p == filepath.ToSlash(filepath.Join(base, rel)) {
				return true
			}
		}
	}
	for _, t := range texts {
		if containsPath(t, rel) {
			return true
		}
	}
	return false
}

// containsPath reports whether text has rel in it as a whole path: not glued to a longer name before it (a
// "/" before it is a folder of an absolute or longer path and counts) nor after it (a sentence's full stop
// after it counts, "a.go.bak" does not).
func containsPath(text, rel string) bool {
	for from := 0; ; {
		i := strings.Index(text[from:], rel)
		if i < 0 {
			return false
		}
		i += from
		end := i + len(rel)
		before := i == 0 || !nameByte(text[i-1]) || text[i-1] == '/'
		after := end == len(text) || !nameByte(text[end]) ||
			text[end] == '.' && (end+1 == len(text) || !wordByte(text[end+1]))
		if before && after {
			return true
		}
		from = i + 1
	}
}

// nameByte is a byte that can be part of a file name or path.
func nameByte(c byte) bool { return wordByte(c) || c == '.' || c == '-' || c == '/' }

// wordByte is a letter, a digit or an underscore.
func wordByte(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}
