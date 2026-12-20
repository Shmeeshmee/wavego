package web

import (
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/dockerx"
)

// AllPackages is the package segment of the containers routes that means every package of the run: the run
// page's section has data-pkg="", and containers.js asks for /runs/<run>/all/containers.
const AllPackages = "all"

// The Docker the containers panel asks when Options.Docker is nil; nil until first used, then dockerx.New(). Tests give
// a fake through Options.Docker.
var (
	containerDockerMu sync.Mutex
	containerDocker   core.Docker
)

func (s *Server) containersDocker() core.Docker {
	if s.dk != nil {
		return s.dk
	}
	containerDockerMu.Lock()
	defer containerDockerMu.Unlock()
	if containerDocker == nil {
		containerDocker = dockerx.New()
	}
	return containerDocker
}

var (
	containersTplOnce sync.Once
	containersTpl     *template.Template
	containersTplErr  error
)

func containersTemplate() (*template.Template, error) {
	containersTplOnce.Do(func() {
		containersTpl, containersTplErr = template.New("containers.html").ParseFS(templateFS, "templates/containers.html")
	})
	return containersTpl, containersTplErr
}

// ContainerRow is one container in the panel and in the JSON of GET /api/runs/<run>/<pkg>/containers.
type ContainerRow struct {
	Pkg       string    `json:"pkg"`
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Service   string    `json:"service"`
	Project   string    `json:"project"`
	Image     string    `json:"image"`
	State     string    `json:"state"`
	Health    string    `json:"health"`
	Restarts  int       `json:"restarts"`
	ExitCode  int       `json:"exit_code"`
	MemBytes  int64     `json:"mem_bytes"`
	StartedAt time.Time `json:"started_at,omitzero"`
	Live      bool      `json:"live"`

	Badge   string `json:"-"` // the badge class of its state
	Mem     string `json:"-"` // memory with its unit, or "not running"
	Started string `json:"-"` // local start time, or "never started"
	Exit    string `json:"-"` // exit code, or "" while it runs
	LogURL  string `json:"-"` // the panel's query that opens its log
}

// pkgContainers is what one package has: its live containers, else the ones saved when it stopped.
type pkgContainers struct {
	Pkg     string
	Live    bool
	SavedAt time.Time
	Rows    []ContainerRow
	Note    string // the sentence when it has none
}

// ContainersView is the panel: the containers of one package, or of every package of a run.
type ContainersView struct {
	Run, Pkg   string // Pkg is AllPackages for the whole run
	All        bool
	Live       bool
	SavedAt    time.Time // the latest save shown; zero when everything is live
	Containers []ContainerRow
	Saved      []SavedNote // one line per package shown from its saved files
	Message    string      // the one sentence when there is nothing to show
	Log        *LogView    // the open log, if any
}

// SavedNote says that a package's containers come from the files saved when it stopped.
type SavedNote struct{ Pkg, At string }

// containersJSON is the answer of GET /api/runs/<run>/<pkg>/containers.
type containersJSON struct {
	Live       bool           `json:"live"`
	SavedAt    string         `json:"saved_at"`
	Containers []ContainerRow `json:"containers"`
	Message    string         `json:"message,omitempty"`
}

// LogLine is one line of a container's log.
type LogLine struct {
	N     int    `json:"n"`
	Text  string `json:"text"`
	Error bool   `json:"error"`
}

// LogView is one container's log in the panel.
type LogView struct {
	Pkg, Service, Name string
	Live               bool
	SavedAt            string
	Tail               int
	ErrorsOnly         bool
	Lines              []LogLine
	Shown, Errors      int
	Total              int // lines read, before the errors-only view
	Truncated          bool
	Message            string // the sentence when nothing is shown
	savedAt            time.Time
	AllURL, ErrorsURL  string // the panel's queries of the two views
	MoreURL, CloseURL  string
}

// logJSON is the answer of GET /api/runs/<run>/<pkg>/containers/<service>/logs.
type logJSON struct {
	Lines     []LogLine `json:"lines"`
	Truncated bool      `json:"truncated"`
	Live      bool      `json:"live"`
	SavedAt   string    `json:"saved_at"`
}

// errorLine finds the lines that look like errors: error (or err), fatal, panic, exception, a Python error
// name such as ValueError:, and the start of a Go or Python traceback.
var errorLine = regexp.MustCompile(`(?i)(\berr(or)?\b|\bfatal\b|\bpanic\b|exception\b|\w+error:|^traceback \(most recent call last\)|^goroutine \d+ \[)`)

// IsErrorLine reports whether a log line looks like an error.
func IsErrorLine(s string) bool { return errorLine.MatchString(s) }

func onlyGet(w http.ResponseWriter, r *http.Request, page bool) bool {
	if r.Method == http.MethodGet {
		return true
	}
	w.Header().Set("Allow", http.MethodGet)
	msg := "only GET is answered here: the containers panel only reads"
	if page {
		http.Error(w, msg, http.StatusMethodNotAllowed)
	} else {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": msg})
	}
	return false
}

// pkgWorktree is the path of the last pkg.worktree event of pkg; "" when it has none.
func pkgWorktree(evs []core.Event, pkg core.PackageID) string {
	path := ""
	for _, e := range evs {
		if e.Type != core.EvPkgWorktree || e.Pkg != pkg {
			continue
		}
		var d core.PkgWorktreeData
		if json.Unmarshal(e.Data, &d) == nil && d.Path != "" {
			path = d.Path
		}
	}
	return path
}

// readSaved reads <pkg dir>/containers/containers.json; ok is false when there is none.
func readSaved(dir string) ([]core.Container, time.Time, bool) {
	p := filepath.Join(dir, "containers", "containers.json")
	st, err := os.Stat(p)
	if err != nil || st.IsDir() {
		return nil, time.Time{}, false
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, time.Time{}, false
	}
	var cs []core.Container
	if json.Unmarshal(b, &cs) != nil {
		return nil, time.Time{}, false
	}
	return cs, st.ModTime(), true
}

// packageContainers finds what one package has. A live list comes from the worktree's own compose projects;
// when the worktree is gone or its containers are, the saved files are shown.
func (s *Server) packageContainers(evs []core.Event, repo, dir string, pkg core.PackageID) (pkgContainers, error) {
	pc := pkgContainers{Pkg: string(pkg)}
	wt := pkgWorktree(evs, pkg)
	var liveErr error
	if wt != "" {
		if st, err := os.Stat(wt); err == nil && st.IsDir() {
			cs, err := s.containersDocker().Containers(wt, repo)
			if len(cs) > 0 {
				pc.Live = true
				for _, c := range cs {
					pc.Rows = append(pc.Rows, containerRow(string(pkg), c, true))
				}
				return pc, nil
			}
			liveErr = err
		}
	}
	if cs, at, ok := readSaved(dir); ok {
		pc.SavedAt = at
		for _, c := range cs {
			pc.Rows = append(pc.Rows, containerRow(string(pkg), c, false))
		}
		if len(pc.Rows) > 0 {
			return pc, nil
		}
	}
	switch {
	case liveErr != nil:
		pc.Note = "Docker did not answer, so the containers cannot be shown: " + liveErr.Error()
	case wt == "":
		pc.Note = "This package has no worktree yet, so it has no containers."
	default:
		pc.Note = "This package has no containers, and none were saved when it stopped."
	}
	return pc, liveErr
}

func containerRow(pkg string, c core.Container, live bool) ContainerRow {
	r := ContainerRow{Pkg: pkg, ID: c.ID, Name: c.Name, Service: c.Service, Project: c.Project, Image: c.Image,
		State: c.State, Health: c.Health, Restarts: c.Restarts, ExitCode: c.ExitCode, MemBytes: c.MemBytes,
		StartedAt: c.StartedAt, Live: live}
	r.Badge = stateBadge(c)
	switch {
	case c.State == "running" && c.MemBytes > 0:
		r.Mem = memText(c.MemBytes)
	case c.State == "running":
		r.Mem = "unknown"
	default:
		r.Mem = "not running"
	}
	if c.StartedAt.IsZero() {
		r.Started = "never started"
	} else {
		r.Started = c.StartedAt.Local().Format("2006-01-02 15:04:05")
	}
	if c.State != "running" && c.State != "" {
		r.Exit = strconv.Itoa(c.ExitCode)
	}
	return r
}

func stateBadge(c core.Container) string {
	switch {
	case c.Health == "unhealthy", c.State == "dead":
		return "badge-failed"
	case c.State == "exited" && c.ExitCode != 0:
		return "badge-failed"
	case c.State == "exited":
		return "badge-done"
	case c.Health == "starting", c.State == "restarting", c.State == "created", c.State == "paused":
		return "badge-waiting"
	case c.State == "running":
		return "badge-running"
	}
	return "badge-muted"
}

// memText writes bytes with their unit, in powers of 1,024.
func memText(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	f, i := float64(n)/unit, 0
	for f >= unit && i < 3 {
		f /= unit
		i++
	}
	return fmt.Sprintf("%.1f %s", f, []string{"KiB", "MiB", "GiB", "TiB"}[i])
}

func savedText(t time.Time) string { return t.Local().Format("2006-01-02 15:04") }

// containersView builds the panel of one package, or of every package of the run when pkg is AllPackages.
func (s *Server) containersView(id, pkg string) (*ContainersView, error) {
	v := &ContainersView{Run: id, Pkg: pkg, All: pkg == AllPackages, Containers: []ContainerRow{}, Saved: []SavedNote{}}
	var parts []pkgContainers
	if v.All {
		run, st, evs, err := s.openRun(id)
		if err != nil {
			return nil, err
		}
		v.Run = st.ID
		for _, b := range st.Batches {
			for _, p := range b.Packages {
				// Not run.PkgDir: that creates the folder, and the page only reads.
				pc, _ := s.packageContainers(evs, st.Repo, filepath.Join(run.Dir(), "packages", string(p.ID)), p.ID)
				parts = append(parts, pc)
			}
		}
	} else {
		evs, st, _, dir, err := s.openPkgEvents(id, core.PackageID(pkg))
		if err != nil {
			return nil, err
		}
		v.Run = st.ID
		pc, _ := s.packageContainers(evs, st.Repo, dir, core.PackageID(pkg))
		parts = append(parts, pc)
	}
	var notes []string
	for _, pc := range parts {
		if pc.Live {
			v.Live = true
		} else if len(pc.Rows) > 0 {
			v.Saved = append(v.Saved, SavedNote{Pkg: pc.Pkg, At: savedText(pc.SavedAt)})
			if pc.SavedAt.After(v.SavedAt) {
				v.SavedAt = pc.SavedAt
			}
		} else if strings.HasPrefix(pc.Note, "Docker did not answer") {
			notes = append(notes, pc.Note)
		}
		v.Containers = append(v.Containers, pc.Rows...)
	}
	if len(v.Containers) == 0 {
		switch {
		case !v.All && len(parts) == 1 && parts[0].Note != "" && !strings.HasPrefix(parts[0].Note, "This package has no containers"):
			v.Message = parts[0].Note
		case len(notes) > 0:
			v.Message = notes[0]
		case !s.containersDocker().Available():
			v.Message = "Docker is not available on this machine, so no containers can be shown."
		case v.All:
			v.Message = "No package of this run has containers, and none were saved."
		default:
			v.Message = parts[0].Note
		}
	}
	for i := range v.Containers {
		c := &v.Containers[i]
		c.LogURL = panelURL(v, c.Pkg, c.Service, dockerx.DefaultTail, false)
	}
	return v, nil
}

// panelURL is the address of the panel fragment with a log open.
func panelURL(v *ContainersView, pkg, service string, tail int, errorsOnly bool) string {
	q := []string{"log=" + urlQuery(service)}
	if v.All {
		q = append(q, "of="+urlQuery(pkg))
	}
	if tail != dockerx.DefaultTail {
		q = append(q, "tail="+strconv.Itoa(tail))
	}
	if errorsOnly {
		q = append(q, "errors=1")
	}
	return fmt.Sprintf("/runs/%s/%s/containers?%s", urlPath(v.Run), urlPath(v.Pkg), strings.Join(q, "&"))
}

func urlQuery(s string) string { return template.URLQueryEscaper(s) }
func urlPath(s string) string  { return strings.ReplaceAll(template.URLQueryEscaper(s), "+", "%20") }

// logParams reads tail= and errors= of a log request.
func logParams(r *http.Request) (int, bool, error) {
	tail := dockerx.DefaultTail
	if t := r.URL.Query().Get("tail"); t != "" {
		n, err := strconv.Atoi(t)
		if err != nil || n < 1 {
			return 0, false, badRequest{"tail must be a number of lines from 1 to " + strconv.Itoa(dockerx.MaxTail) + ", not " + strconv.Quote(t)}
		}
		tail = dockerx.ClampTail(n)
	}
	switch e := r.URL.Query().Get("errors"); e {
	case "", "0":
		return tail, false, nil
	case "1":
		return tail, true, nil
	default:
		return 0, false, badRequest{"errors must be 0 or 1, not " + strconv.Quote(e)}
	}
}

// containerLog reads the log of service among pkg's own containers: live from Docker, else the saved file.
// A service that is not in that list is not found, whatever the address says.
func (s *Server) containerLog(id string, pkg core.PackageID, service string, tail int, errorsOnly bool) (*LogView, error) {
	evs, st, _, dir, err := s.openPkgEvents(id, pkg)
	if err != nil {
		return nil, err
	}
	pc, _ := s.packageContainers(evs, st.Repo, dir, pkg)
	var found *ContainerRow
	for i := range pc.Rows {
		if pc.Rows[i].Service == service && service != "" {
			found = &pc.Rows[i]
			break
		}
	}
	if found == nil {
		return nil, errNotFound(fmt.Sprintf("package %s has no container of a service %q", pkg, service))
	}
	lv := &LogView{Pkg: string(pkg), Service: service, Name: found.Name, Live: pc.Live, Tail: tail, ErrorsOnly: errorsOnly,
		Lines: []LogLine{}}
	var text string
	if pc.Live {
		b, err := s.containersDocker().Logs(found.ID, tail)
		if err != nil {
			return nil, err
		}
		text = string(b)
	} else {
		lv.SavedAt, lv.savedAt = savedText(pc.SavedAt), pc.SavedAt
		// The service comes from the saved list; it still must be a plain file name.
		if service != filepath.Base(service) || strings.HasPrefix(service, ".") {
			return nil, errNotFound(fmt.Sprintf("no saved log for the service %q", service))
		}
		b, err := os.ReadFile(filepath.Join(dir, "containers", service+".log"))
		if err != nil {
			return nil, errNotFound(fmt.Sprintf("no log of the service %s was saved when package %s stopped", service, pkg))
		}
		text = string(b)
	}
	all := strings.Split(strings.TrimRight(strings.ReplaceAll(text, "\r\n", "\n"), "\n"), "\n")
	if len(all) == 1 && all[0] == "" {
		all = nil
	}
	if pc.Live {
		lv.Truncated = len(all) >= tail
	} else if len(all) > tail {
		lv.Truncated = true
	}
	if len(all) > tail {
		all = all[len(all)-tail:]
	}
	for i, t := range all {
		l := LogLine{N: i + 1, Text: t, Error: IsErrorLine(t)}
		if l.Error {
			lv.Errors++
		}
		if errorsOnly && !l.Error {
			continue
		}
		lv.Lines = append(lv.Lines, l)
	}
	lv.Shown, lv.Total = len(lv.Lines), len(all)
	switch {
	case len(all) == 0:
		lv.Message = "This container has written nothing to its log."
	case errorsOnly && lv.Shown == 0:
		lv.Message = fmt.Sprintf("None of the last %d lines looks like an error.", len(all))
	}
	return lv, nil
}

// containersFragment answers GET /runs/<run>/<pkg>/containers: the containers panel, without the layout.
// With log=<service> (and of=<pkg> on the run's panel) it also shows that container's log.
func (s *Server) containersFragment(w http.ResponseWriter, r *http.Request) {
	if !onlyGet(w, r, true) {
		return
	}
	tpl, err := containersTemplate()
	if err != nil {
		http.Error(w, "web: template containers: "+err.Error(), http.StatusInternalServerError)
		return
	}
	id, pkg := r.PathValue("id"), r.PathValue("pkg")
	v, err := s.containersView(id, pkg)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	code := http.StatusOK
	if service := r.URL.Query().Get("log"); service != "" {
		of := pkg
		if v.All {
			of = r.URL.Query().Get("of")
		}
		tail, errorsOnly, err := logParams(r)
		var lv *LogView
		if err == nil {
			lv, err = s.containerLog(id, core.PackageID(of), service, tail, errorsOnly)
		}
		if err != nil {
			code = errCode(err)
			lv = &LogView{Pkg: of, Service: service, Message: "This log cannot be shown: " + err.Error()}
		}
		lv.AllURL = panelURL(v, of, service, tailOr(lv.Tail), false)
		lv.ErrorsURL = panelURL(v, of, service, tailOr(lv.Tail), true)
		lv.MoreURL = panelURL(v, of, service, dockerx.MaxTail, lv.ErrorsOnly)
		lv.CloseURL = fmt.Sprintf("/runs/%s/%s/containers", urlPath(v.Run), urlPath(v.Pkg))
		v.Log = lv
	}
	var b strings.Builder
	if err := tpl.Execute(&b, v); err != nil {
		http.Error(w, "web: render containers: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_, _ = w.Write([]byte(b.String()))
}

func tailOr(t int) int {
	if t <= 0 {
		return dockerx.DefaultTail
	}
	return t
}

// containersAPI answers GET /api/runs/<run>/<pkg>/containers: the containers of a package, live or saved.
func (s *Server) containersAPI(w http.ResponseWriter, r *http.Request) {
	if !onlyGet(w, r, false) {
		return
	}
	v, err := s.containersView(r.PathValue("id"), r.PathValue("pkg"))
	if err != nil {
		failJSON(w, err)
		return
	}
	out := containersJSON{Live: v.Live, Containers: v.Containers, Message: v.Message}
	if !v.SavedAt.IsZero() {
		out.SavedAt = v.SavedAt.UTC().Format(time.RFC3339)
	}
	writeJSON(w, http.StatusOK, out)
}

// containerLogsAPI answers GET /api/runs/<run>/<pkg>/containers/<service>/logs: the tail of one log.
func (s *Server) containerLogsAPI(w http.ResponseWriter, r *http.Request) {
	if !onlyGet(w, r, false) {
		return
	}
	tail, errorsOnly, err := logParams(r)
	if err != nil {
		failJSON(w, err)
		return
	}
	pkg := r.PathValue("pkg")
	if pkg == AllPackages {
		failJSON(w, errNotFound("a log belongs to one package; ask /api/runs/<run>/<pkg>/containers/<service>/logs"))
		return
	}
	lv, err := s.containerLog(r.PathValue("id"), core.PackageID(pkg), r.PathValue("service"), tail, errorsOnly)
	if err != nil {
		failJSON(w, err)
		return
	}
	out := logJSON{Lines: lv.Lines, Truncated: lv.Truncated, Live: lv.Live}
	if !lv.savedAt.IsZero() {
		out.SavedAt = lv.savedAt.UTC().Format(time.RFC3339)
	}
	writeJSON(w, http.StatusOK, out)
}
