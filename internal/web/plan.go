package web

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/hidden"
	"github.com/Shmeeshmee/wavego/internal/plan"
	"github.com/Shmeeshmee/wavego/internal/planstore"
	"github.com/Shmeeshmee/wavego/internal/title"
)

// The plan on the run page and the stored plans on the queue page (v1.9 SPEC §6, INTERFACES §7).

// PlanDirName is the run folder's copy of the plan.
const PlanDirName = "plan"

// implementationPlan is the plan file that holds the packages' sections.
const implementationPlan = "IMPLEMENTATION_PLAN.md"

// PlanView is the Plan section of a run page: where the plan came from and the files of the run folder's plan/.
type PlanView struct {
	Run  string `json:"run"`
	Kind string `json:"kind"` // "repo" | "store"
	Name string `json:"name"` // the folder relative to the repository, or the stored plan's name
	// Source says where the plan came from, in a sentence.
	Source string     `json:"source"`
	Files  []PlanFile `json:"files"`
	// Missing says, in a sentence, why the run folder has no plan/ (a run older than it); empty when it has one.
	Missing string `json:"missing,omitempty"`
}

// PlanFile is one file of a run's plan/.
type PlanFile struct {
	Name  string `json:"name"` // relative to plan/, slash form
	Bytes int64  `json:"bytes"`
	Size  string `json:"size"` // Bytes for a person: "15 bytes", "2.3K"
	Link  string `json:"link"`
}

// planSize writes a plan file's size with its unit: bytes below a kilobyte, else as the page writes sizes.
func planSize(n int64) string {
	switch {
	case n == 1:
		return "1 byte"
	case n < 1<<10:
		return strconv.FormatInt(n, 10) + " bytes"
	}
	return config.FormatSize(n)
}

// planMeta is what run.json says of the plan's source (v1.9 RunMeta.PlanKind and PlanName).
type planMeta struct {
	PlanDir  string `json:"plan_dir"`
	PlanKind string `json:"plan_kind"`
	PlanName string `json:"plan_name"`
}

// readPlanMeta reads the plan's source from a run folder's run.json: the kind ("repo" when it does not say) and
// the name (the plan folder when it does not say, else fallback).
func readPlanMeta(dir, fallback string) (kind, name string) {
	var m planMeta
	if b, err := os.ReadFile(filepath.Join(dir, "run.json")); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	kind = core.RunMeta{PlanKind: m.PlanKind}.SourceKind()
	name = m.PlanName
	if name == "" {
		name = m.PlanDir
	}
	if name == "" {
		name = fallback
	}
	return kind, name
}

// planView builds the Plan section of run id, whose folder is dir and whose plan run.started named plan.
func planView(id, dir, repo, planName string) PlanView {
	v := PlanView{Run: id, Files: []PlanFile{}}
	v.Kind, v.Name = readPlanMeta(dir, planName)
	switch {
	case v.Kind == core.PlanStore:
		v.Source = "The stored plan " + v.Name + ", kept outside the repository."
	case v.Name == "":
		v.Source = "The run does not record where its plan came from."
	case repo != "":
		v.Source = "The folder " + v.Name + " of the repository " + repo + "."
	default:
		v.Source = "The folder " + v.Name + " of the repository."
	}
	files, err := planFiles(filepath.Join(dir, PlanDirName))
	if err != nil {
		v.Missing = "This run is older than the copy of the plan in its run folder: there are no plan files to show here."
		return v
	}
	for _, f := range files {
		f.Link, f.Size = planFileLink(id, f.Name), planSize(f.Bytes)
		v.Files = append(v.Files, f)
	}
	if len(v.Files) == 0 {
		v.Missing = "The run folder's copy of the plan holds no file."
	}
	return v
}

// planFileLink is the address of one file of a run's plan.
func planFileLink(id, name string) string {
	parts := strings.Split(name, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return "/runs/" + url.PathEscape(id) + "/plan/" + strings.Join(parts, "/")
}

// planFiles lists the regular files under dir with their sizes, sorted by name; an error when dir is not a folder.
func planFiles(dir string) ([]PlanFile, error) {
	fi, err := os.Stat(dir)
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() {
		return nil, errors.New(dir + " is not a folder")
	}
	var out []PlanFile
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return nil
		}
		out = append(out, PlanFile{Name: filepath.ToSlash(rel), Bytes: info.Size()})
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, err
}

// sectionLink is the address of package pkg's section of the plan when the run's plan/ has it, else "".
func sectionLink(id string, md []byte, pkg string) string {
	if md == nil {
		return ""
	}
	if _, err := plan.Section(md, core.PackageID(pkg)); err != nil {
		return ""
	}
	return planFileLink(id, implementationPlan) + "?section=" + url.QueryEscape(pkg)
}

// planPart returns the file part of /runs/<id>/plan/<file...>, and whether the path has that form.
func planPart(p string) (id, file string, ok bool) {
	rest, ok := strings.CutPrefix(p, "/runs/")
	if !ok {
		return "", "", false
	}
	id, rest, ok = strings.Cut(rest, "/")
	if !ok || id == "" {
		return "", "", false
	}
	file, ok = strings.CutPrefix(rest, PlanDirName+"/")
	return id, file, ok
}

// validPlanName tells whether name is a plain relative name inside plan/: no "..", no absolute path, no
// backslash, nothing that cleans to something else.
func validPlanName(name string) bool {
	if name == "" || strings.ContainsAny(name, "\\\x00") || strings.HasPrefix(name, "/") {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return path.Clean(name) == name && fs.ValidPath(name)
}

// planFile answers GET /runs/<id>/plan/<file...>: one file of the run folder's plan/ as text, or with
// ?section=<pkg> on IMPLEMENTATION_PLAN.md that package's section. Any name outside plan/ answers 404.
func (s *Server) planFile(w http.ResponseWriter, r *http.Request, id, name string) {
	if !validPlanName(name) {
		s.fail(w, r, errNotFound("no plan file "+name+" in run "+id+"; the plan's files are listed at /runs/"+id+"/plan"))
		return
	}
	run, err := s.st.OpenRun(id)
	if err != nil {
		s.fail(w, r, errNotFound(err.Error()))
		return
	}
	b, err := readPlanFile(filepath.Join(run.Dir(), PlanDirName), name)
	if err != nil {
		s.fail(w, r, errNotFound("no plan file "+name+" in run "+id+"; the plan's files are listed at /runs/"+id+"/plan"))
		return
	}
	if pkg := r.URL.Query().Get("section"); pkg != "" {
		if name != implementationPlan {
			s.fail(w, r, errNotFound("only "+implementationPlan+" has package sections"))
			return
		}
		sec, err := plan.Section(b, core.PackageID(pkg))
		if err != nil {
			s.fail(w, r, errNotFound("no section for package "+pkg+" in the plan of run "+id))
			return
		}
		b = []byte(sec)
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write(b)
}

// readPlanFile reads name under dir through an os.Root, so neither ".." nor a symbolic link leads out of dir;
// only a regular file is read.
func readPlanFile(dir, name string) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	fi, err := root.Lstat(filepath.FromSlash(name))
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fs.ErrNotExist
	}
	return root.ReadFile(filepath.FromSlash(name))
}

// planFragment answers GET /runs/<id>/plan: the Plan section alone, as an HTML fragment.
func (s *Server) planFragment(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	run, st, _, err := s.openRun(id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v := planView(id, run.Dir(), st.Repo, st.Plan)
	var b strings.Builder
	if err := s.pages["run"].ExecuteTemplate(&b, "plansection", v); err != nil {
		http.Error(w, "web: render the plan: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(b.String()))
}

// carriedByBatch are the notes carried between batches (the wiring lines of batch.finished), by batch.
func carriedByBatch(evs []core.Event) map[int][]string {
	out := map[int][]string{}
	seen := map[int]map[string]bool{} // a batch finished again after a resume repeats its notes
	for _, e := range evs {
		if e.Type != core.EvBatchFinished {
			continue
		}
		var d core.BatchFinishedData
		if e.Decode(&d) != nil || len(d.Wiring) == 0 {
			continue
		}
		for _, n := range d.Wiring {
			if !seen[e.Batch][n] {
				if seen[e.Batch] == nil {
					seen[e.Batch] = map[string]bool{}
				}
				seen[e.Batch][n] = true
				out[e.Batch] = append(out[e.Batch], n)
			}
		}
	}
	return out
}

// planLister is what the queue page asks of the plan store; *planstore.Store is one, tests give a fake.
type planLister interface {
	List(project string) ([]planstore.Info, error)
}

// StoredPlans are the stored plans of one project on the queue page.
type StoredPlans struct {
	Project string          `json:"project"`
	Plans   []StoredPlanRow `json:"plans"`
}

// Open are the plans still to run or not finished, Finished those whose last run finished.
func (g StoredPlans) Open() []StoredPlanRow     { return g.finished(false) }
func (g StoredPlans) Finished() []StoredPlanRow { return g.finished(true) }

func (g StoredPlans) finished(want bool) []StoredPlanRow {
	var out []StoredPlanRow
	for _, r := range g.Plans {
		if (r.LastStatus == core.RunFinished) == want {
			out = append(out, r)
		}
	}
	return out
}

// StoredPlanRow is one stored plan: its name and title, packages, last run and its status, and when it was put.
type StoredPlanRow struct {
	Name       string `json:"name"`
	Title      string `json:"title"`
	Packages   int    `json:"packages"`
	PutAt      string `json:"put_at"`
	LastRun    string `json:"last_run,omitempty"` // empty: never run
	LastStatus string `json:"last_status,omitempty"`
	// For the template alone: when it was put, and its Remove button (nil while a run of it is active).
	Put    Ago        `json:"-"`
	Remove *Removable `json:"-"`
}

// Heading is the plan's title with its name as small print, when that says more.
func (r StoredPlanRow) Heading() Heading {
	if r.Title == r.Name {
		return Heading{Title: r.Name}
	}
	return Heading{Title: r.Title, Sub: r.Name}
}

// homed is a store that tells its folder (store.Store does), so the page finds projects that have stored plans
// but no run yet.
type homed interface{ Home() string }

// storedPlans lists the stored plans of every project the page knows: those of the runs and those with a plans
// folder in the store's home, without the removed ones, which it counts. The error says why a project's plans
// could not be listed.
func (s *Server) storedPlans(runs []core.RunSummary, set hidden.Set) (out []StoredPlans, removed int, problem string) {
	if s.plans == nil {
		return nil, 0, ""
	}
	seen := map[string]bool{}
	var projects []string
	add := func(p string) {
		if p != "" && !seen[p] {
			seen[p] = true
			projects = append(projects, p)
		}
	}
	for _, r := range runs {
		add(r.Project)
	}
	if h, ok := s.st.(homed); ok {
		dirs, _ := filepath.Glob(filepath.Join(h.Home(), "projects", "*", "plans"))
		for _, d := range dirs {
			add(filepath.Base(filepath.Dir(d)))
		}
	}
	sort.Strings(projects)
	for _, p := range projects {
		infos, err := s.plans.List(p)
		if err != nil {
			if !errors.Is(err, planstore.ErrNotFound) && problem == "" {
				problem = "the stored plans of " + p + " cannot be read: " + err.Error()
			}
			continue
		}
		if len(infos) == 0 {
			continue
		}
		g := StoredPlans{Project: p}
		last, activeRun := s.lastStoredRuns(p, runs)
		for _, in := range infos {
			if set.HidesPlan(p, in.Name, activeRun[in.Name], in.PutAt) {
				removed++
				continue
			}
			row := StoredPlanRow{Name: in.Name, Title: title.Plan(p, in.Name, in.Title), Packages: in.Packages, Put: s.ago(in.PutAt)}
			if activeRun[in.Name] == "" {
				row.Remove = s.removable(hidden.Plan, p, in.Name, row.Title)
			}
			if !in.PutAt.IsZero() {
				row.PutAt = fmtTimeIn(in.PutAt, s.loc)
			}
			if r, ok := last[in.Name]; ok {
				row.LastRun, row.LastStatus = r.ID, r.Status
			}
			g.Plans = append(g.Plans, row)
		}
		if len(g.Plans) == 0 {
			continue // all removed
		}
		sort.Slice(g.Plans, func(i, j int) bool { return title.Natural(g.Plans[i].Name, g.Plans[j].Name) })
		out = append(out, g)
	}
	return out, removed, problem
}

// lastStoredRuns maps each stored plan of project to its newest run, and those with an active run to its id, read from the runs' run.json. A run whose
// folder is gone (wavego gc) is known by the plan's name its history line has.
func (s *Server) lastStoredRuns(project string, runs []core.RunSummary) (last map[string]core.RunSummary, activeRun map[string]string) {
	last, activeRun = map[string]core.RunSummary{}, map[string]string{}
	for _, r := range runs {
		if r.Project != project || core.RunKind(r.Prefix) != core.RunKindPlan {
			continue
		}
		name := strings.TrimPrefix(r.Plan, "store:")
		if run, err := s.st.OpenRun(r.ID); err == nil {
			var kind string
			if kind, name = readPlanMeta(run.Dir(), ""); kind != core.PlanStore {
				continue
			}
		}
		if name == "" {
			continue
		}
		if active(r.Status) {
			activeRun[name] = r.ID
		}
		if have, ok := last[name]; !ok || r.Started.After(have.Started) {
			last[name] = r
		}
	}
	return last, activeRun
}
