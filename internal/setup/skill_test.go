package setup

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	skill "github.com/Shmeeshmee/wavego/skills/wavego"
)

func skillOptions(t *testing.T) Options {
	t.Helper()
	home := t.TempDir()
	return Options{Home: home, WavegoHome: filepath.Join(home, "wavego-home"), Now: fixedNow}.defaults()
}

func skillPath(o Options) string {
	return filepath.Join(o.Home, ".claude", "skills", "wavego", "SKILL.md")
}

func wantStatus(t *testing.T, steps []Step, want ...Status) {
	t.Helper()
	if len(steps) != len(want) {
		t.Fatalf("got %d steps, want %d: %+v", len(steps), len(want), steps)
	}
	names := []string{"skill (claude code)", "skill zip"}
	for i, s := range steps {
		if s.Name != names[i] || s.Status != want[i] {
			t.Errorf("step %d = %q %s (%s), want %q %s", i, s.Name, s.Status, s.Detail, names[i], want[i])
		}
	}
}

// TestSkillCreatedThenOK: the first run creates the skill file and the zip; the second gives ok on both.
func TestSkillCreatedThenOK(t *testing.T) {
	o := skillOptions(t)
	wantStatus(t, stepSkill(o), Changed, Changed)
	if b, err := os.ReadFile(skillPath(o)); err != nil || !bytes.Equal(b, skill.Skill) {
		t.Fatalf("skill file = %q, %v", b, err)
	}
	if _, err := os.Stat(o.SkillZip); err != nil {
		t.Fatal(err)
	}
	steps := stepSkill(o)
	wantStatus(t, steps, OK, OK)
	if !strings.Contains(steps[1].Detail, o.SkillZip) || !strings.Contains(steps[1].Detail, "custom skill") {
		t.Errorf("zip detail = %q", steps[1].Detail)
	}
	assertOnly(t, filepath.Dir(skillPath(o)), "SKILL.md")
	assertOnly(t, o.WavegoHome, "wavego-skill.zip")
}

// TestSkillReplacedWithBackup: a skill file that differs is kept as a backup and replaced.
func TestSkillReplacedWithBackup(t *testing.T) {
	o := skillOptions(t)
	p := skillPath(o)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("an older skill\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	steps := stepSkill(o)
	wantStatus(t, steps, Changed, Changed)
	backup := p + ".bak-20260304-050607"
	if b, _ := os.ReadFile(backup); string(b) != "an older skill\n" {
		t.Errorf("backup holds %q", b)
	}
	if !strings.Contains(steps[0].Detail, filepath.Base(backup)) {
		t.Errorf("detail %q does not name the backup", steps[0].Detail)
	}
	if b, _ := os.ReadFile(p); !bytes.Equal(b, skill.Skill) {
		t.Errorf("skill file not replaced")
	}
	assertOnly(t, filepath.Dir(p), "SKILL.md", filepath.Base(backup))
}

// TestSkillZipContent: the zip holds exactly wavego/SKILL.md, equal to the embedded skill, and two builds give
// the same bytes.
func TestSkillZipContent(t *testing.T) {
	a, err := skillZip(skill.Skill)
	if err != nil {
		t.Fatal(err)
	}
	b, err := skillZip(skill.Skill)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a, b) {
		t.Error("two builds of the zip differ")
	}
	o := skillOptions(t)
	stepSkill(o)
	written, err := os.ReadFile(o.SkillZip)
	if err != nil || !bytes.Equal(written, a) {
		t.Fatalf("written zip differs from a build: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(written), int64(len(written)))
	if err != nil {
		t.Fatal(err)
	}
	if len(zr.File) != 1 || zr.File[0].Name != "wavego/SKILL.md" {
		var names []string
		for _, f := range zr.File {
			names = append(names, f.Name)
		}
		t.Fatalf("zip entries = %v", names)
	}
	f := zr.File[0]
	if !f.Modified.Equal(skillZipTime) {
		t.Errorf("modified = %v", f.Modified)
	}
	rc, err := f.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	got, err := io.ReadAll(rc)
	if err != nil || !bytes.Equal(got, skill.Skill) {
		t.Errorf("entry differs from the embedded skill: %v", err)
	}
}

// TestSkillZipFlag: --skill-zip puts the zip at the given path and nothing in WAVEGO_HOME.
func TestSkillZipFlag(t *testing.T) {
	home := t.TempDir()
	zipPath := filepath.Join(home, "out", "my.zip")
	o := Options{Home: home, WavegoHome: filepath.Join(home, "wavego-home"), SkillZip: zipPath, Now: fixedNow}.defaults()
	steps := stepSkill(o)
	wantStatus(t, steps, Changed, Changed)
	if !strings.Contains(steps[1].Detail, zipPath) {
		t.Errorf("detail = %q", steps[1].Detail)
	}
	if _, err := os.Stat(zipPath); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(o.WavegoHome); !os.IsNotExist(err) {
		t.Errorf("WAVEGO_HOME touched: %v", err)
	}
	wantStatus(t, stepSkill(o), OK, OK)
}

// TestSkillZipRewritten: a zip that differs is written again.
func TestSkillZipRewritten(t *testing.T) {
	o := skillOptions(t)
	if err := os.MkdirAll(o.WavegoHome, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(o.SkillZip, []byte("not this"), 0o644); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, stepSkill(o), Changed, Changed)
	want, _ := skillZip(skill.Skill)
	if b, _ := os.ReadFile(o.SkillZip); !bytes.Equal(b, want) {
		t.Error("zip not rewritten")
	}
}

// TestSkillNoSkillAndDryRun: --no-skill skips both steps and --dry-run says what it would do; neither writes
// anything.
func TestSkillNoSkillAndDryRun(t *testing.T) {
	o := skillOptions(t)
	o.NoSkill = true
	wantStatus(t, stepSkill(o), Skipped, Skipped)
	assertOnly(t, o.Home)

	o = skillOptions(t)
	o.DryRun = true
	steps := stepSkill(o)
	wantStatus(t, steps, Changed, Changed)
	for _, s := range steps {
		if !strings.HasPrefix(s.Detail, "would change: ") {
			t.Errorf("%s detail = %q", s.Name, s.Detail)
		}
	}
	assertOnly(t, o.Home)

	// A dry run over an installed skill that differs leaves it as it was.
	o.DryRun = false
	stepSkill(o)
	p := skillPath(o)
	if err := os.WriteFile(p, []byte("edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	o.DryRun = true
	wantStatus(t, stepSkill(o), Changed, OK)
	if b, _ := os.ReadFile(p); string(b) != "edited\n" {
		t.Errorf("dry run changed the skill file: %q", b)
	}
	assertOnly(t, filepath.Dir(p), "SKILL.md")
}
