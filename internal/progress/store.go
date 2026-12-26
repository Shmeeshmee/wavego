package progress

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// KeepReports is how many reports of a project are kept (D7).
const KeepReports = 20

// Store keeps the reports under Home/projects/<project>/reports/: <id>.json with its <id>.html beside it.
type Store struct{ Home string }

const idLayout = "20060102-150405"

var reID = regexp.MustCompile(`^\d{8}-\d{6}$`)

// ErrName is wrapped by the error for a project or an id that cannot be the name of a report.
var ErrName = errors.New("no such report")

// Dir is the folder of a project's reports.
func (s Store) Dir(project string) string {
	return filepath.Join(s.Home, "projects", project, "reports")
}

// HTML is the path of a report's page.
func (s Store) HTML(project, id string) string { return filepath.Join(s.Dir(project), id+".html") }

// Log is the path of the output of the background process that writes a report's story.
func (s Store) Log(project, id string) string { return filepath.Join(s.Dir(project), id+".log") }

func checkProject(p string) error {
	if p == "" || strings.HasPrefix(p, ".") || strings.ContainsAny(p, "/\\\x00") {
		return fmt.Errorf("progress: %w: the project %q", ErrName, p)
	}
	return nil
}

func check(project, id string) error {
	if err := checkProject(project); err != nil {
		return err
	}
	if !reID.MatchString(id) {
		return fmt.Errorf("progress: %w: the id %q", ErrName, id)
	}
	return nil
}

// NewID is the id of a report made at now, the first second from now on that no report of the project has.
func (s Store) NewID(project string, now time.Time) string {
	for ; ; now = now.Add(time.Second) {
		id := now.Format(idLayout)
		if _, err := os.Stat(filepath.Join(s.Dir(project), id+".json")); err != nil {
			return id
		}
	}
}

// Save writes a report and its page, replacing an earlier one of the same id, and removes the oldest ones past
// KeepReports. It is called once with the numbers and once more with the story.
func (s Store) Save(r Report) error {
	if err := check(r.Data.Project, r.ID); err != nil {
		return err
	}
	dir := s.Dir(r.Data.Project)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("progress: %w", err)
	}
	b, err := json.MarshalIndent(r, "", " ")
	if err != nil {
		return fmt.Errorf("progress: %w", err)
	}
	if err := writeFile(s.HTML(r.Data.Project, r.ID), Page(r)); err != nil {
		return err
	}
	if err := writeFile(filepath.Join(dir, r.ID+".json"), append(b, '\n')); err != nil {
		return err
	}
	return s.Keep(r.Data.Project, KeepReports)
}

// writeFile replaces path at once, so that a reader never sees half a file.
func writeFile(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".report-*.tmp")
	if err != nil {
		return fmt.Errorf("progress: %w", err)
	}
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(f.Name(), 0o644)
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return fmt.Errorf("progress: %w", err)
	}
	return nil
}

// Load reads a report. The error wraps ErrName for a name no report can have, fs.ErrNotExist when there is none.
func (s Store) Load(project, id string) (Report, error) {
	if err := check(project, id); err != nil {
		return Report{}, err
	}
	b, err := os.ReadFile(filepath.Join(s.Dir(project), id+".json"))
	if err != nil {
		return Report{}, fmt.Errorf("progress: %w", err)
	}
	var r Report
	if err := json.Unmarshal(b, &r); err != nil {
		return Report{}, fmt.Errorf("progress: read report %s of %s: %w", id, project, err)
	}
	return r, nil
}

// ids are the ids of a project's reports, newest first.
func (s Store) ids(project string) ([]string, error) {
	es, err := os.ReadDir(s.Dir(project))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("progress: %w", err)
	}
	var out []string
	for _, e := range es {
		if id, ok := strings.CutSuffix(e.Name(), ".json"); ok && reID.MatchString(id) {
			out = append(out, id)
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(out)))
	return out, nil
}

// List is every report of a project, or of all projects for "", newest first. A file that cannot be read is left out.
func (s Store) List(project string) ([]Report, error) {
	projects := []string{project}
	if project == "" {
		projects = nil
		es, err := os.ReadDir(filepath.Join(s.Home, "projects"))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("progress: %w", err)
		}
		for _, e := range es {
			if checkProject(e.Name()) == nil {
				projects = append(projects, e.Name())
			}
		}
	} else if err := checkProject(project); err != nil {
		return nil, err
	}
	var out []Report
	for _, p := range projects {
		ids, err := s.ids(p)
		if err != nil {
			if project == "" {
				continue
			}
			return nil, err
		}
		for _, id := range ids {
			if r, err := s.Load(p, id); err == nil {
				out = append(out, r)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out, nil
}

// Keep removes the oldest reports of a project past the newest n.
func (s Store) Keep(project string, n int) error {
	if err := checkProject(project); err != nil {
		return err
	}
	ids, err := s.ids(project)
	if err != nil {
		return err
	}
	var errs []error
	for _, id := range ids[min(max(n, 0), len(ids)):] {
		for _, p := range []string{s.HTML(project, id), s.Log(project, id), filepath.Join(s.Dir(project), id+".json")} {
			if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// Settled is r, with a story that is still being written long after its session must have ended (the process that
// wrote it is gone) given up.
func Settled(r Report, now time.Time) Report {
	if r.Story == nil && now.Sub(r.Data.Made) > StoryWait+StoryTimeout+5*time.Minute {
		r.Story = &Story{Missing: "its session ended without leaving one"}
	}
	return r
}
