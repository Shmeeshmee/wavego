package setup

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	skill "github.com/Shmeeshmee/wavego/skills/wavego"
)

// skillZipEntry is the one entry of the skill zip, and skillZipTime its fixed modification time, so that the
// same skill always gives the same bytes.
const skillZipEntry = "wavego/SKILL.md"

var skillZipTime = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// stepSkill installs the skill for Claude Code and writes the zip for the Claude apps (SPEC Q6).
func stepSkill(o Options) []Step {
	if o.NoSkill {
		return []Step{
			{Name: "skill (claude code)", Status: Skipped, Detail: "--no-skill"},
			{Name: "skill zip", Status: Skipped, Detail: "--no-skill"},
		}
	}
	return []Step{stepSkillCode(o, skill.Skill), stepSkillZip(o, skill.Skill)}
}

// stepSkillCode writes the skill to ~/.claude/skills/wavego/SKILL.md: ok when it holds the same bytes, else a
// backup of the old file and a new one.
func stepSkillCode(o Options, data []byte) Step {
	s := Step{Name: "skill (claude code)"}
	if o.Home == "" {
		s.Status, s.Detail, s.Fix = Failed, "the home folder is unknown", "set HOME"
		return s
	}
	path := filepath.Join(o.Home, ".claude", "skills", "wavego", "SKILL.md")
	return writeIfDifferent(o, s, path, data, path)
}

// stepSkillZip writes the skill zip for the Claude apps: ok when the file holds the same bytes, else written.
func stepSkillZip(o Options, data []byte) Step {
	s := Step{Name: "skill zip"}
	if o.SkillZip == "" {
		s.Status, s.Detail, s.Fix = Failed, "no path for the skill zip", "pass --skill-zip <file>"
		return s
	}
	z, err := skillZip(data)
	if err != nil {
		s.Status, s.Detail = Failed, err.Error()
		return s
	}
	return writeIfDifferent(o, s, o.SkillZip, z,
		o.SkillZip+"; upload it as a custom skill in your Claude app")
}

// writeIfDifferent compares path's bytes with data and, unless they are equal or this is a dry run, writes
// data there (with a backup when it existed), creating its folder as needed.
func writeIfDifferent(o Options, s Step, path string, data []byte, detail string) Step {
	old, err := os.ReadFile(path)
	switch {
	case err == nil && bytes.Equal(old, data):
		s.Status, s.Detail = OK, detail
		return s
	case err != nil && !errors.Is(err, os.ErrNotExist):
		s.Status, s.Detail = Failed, err.Error()
		return s
	}
	if o.DryRun {
		s.Status, s.Detail = Changed, "would change: write "+detail
		return s
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		s.Status, s.Detail = Failed, err.Error()
		return s
	}
	backup, err := backupAndWrite(o, path, data, 0o644)
	if err != nil {
		s.Status, s.Detail = Failed, err.Error()
		return s
	}
	s.Status, s.Detail = Changed, detail
	if backup != "" {
		s.Detail += " (old file kept as " + filepath.Base(backup) + ")"
	}
	return s
}

// skillZip builds the zip that holds the skill as its one entry, with a fixed modification time.
func skillZip(data []byte) ([]byte, error) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	h := &zip.FileHeader{Name: skillZipEntry, Method: zip.Deflate, Modified: skillZipTime}
	h.SetMode(0o644)
	w, err := zw.CreateHeader(h)
	if err != nil {
		return nil, fmt.Errorf("build the skill zip: %w", err)
	}
	if _, err := w.Write(data); err != nil {
		return nil, fmt.Errorf("build the skill zip: %w", err)
	}
	if err := zw.Close(); err != nil {
		return nil, fmt.Errorf("build the skill zip: %w", err)
	}
	return buf.Bytes(), nil
}
