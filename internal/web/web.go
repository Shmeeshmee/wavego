// Package web is the page served by `wavego serve`: server-rendered pages over the store, the JSON behind them
// under /api/, and one bundled chart library. It only reads, except that opening a run marks its report read.
package web

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Shmeeshmee/wavego/internal/buildinfo"
	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/filterq"
	"github.com/Shmeeshmee/wavego/internal/planstore"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

// Options is what the page reads from.
type Options struct {
	Store core.Store // required
	Queue core.Queue // optional: without it the queue section says it is not available
	Clock core.Clock // optional: the real clock
	// Token is the secret every write must carry in the X-Wavego-Token header; made by `wavego serve`, fixed
	// in tests. Without one every write is refused.
	Token      string
	ConfigPath string // the config file the Settings page reads and writes
	TotalMem   int64  // bytes of memory of the machine: the upper bound of a size setting
	// How often the page polls while something runs and otherwise (config serve.refresh_live and
	// serve.refresh_idle); zero means FastPollMS and SlowPollMS. When ConfigPath is set, the config file is
	// read again at each page load and its periods win, so a change needs no restart.
	RefreshLive, RefreshIdle time.Duration
	// Docker is what the containers panel asks; nil means the panel makes its own with dockerx.New().
	Docker core.Docker
	// Location is the zone the run page writes its times in; nil means the machine's (time.Local).
	Location *time.Location
	// Plans is the plan store the queue page lists the stored plans of each project from; nil leaves the
	// section out (v1.9).
	Plans *planstore.Store
	// Control stops, resumes and cancels runs for the run page's buttons (v2.0 SPEC §6); nil: the buttons
	// answer that they are not available.
	Control Control
	// Build is the build of the wavego that serves the page, for its header (v2.1).
	Build buildinfo.Info
	// BinaryPath is the wavego binary on disk; when it is newer than Build the page says so (v2.1). Empty: no
	// notice.
	BinaryPath string
	// Progress gives the last progress of the running packages of a run, kept by the run's supervisor (v2.5
	// SPEC §2); nil: only what the run's state carries.
	Progress ProgressFunc
	// Remote is the remote listener served beside this one with RemoteHandler (v2.19 P1); nil: it is off.
	Remote *Remote
	// Hidden is what the owner removed from the board (v2.28); nil: nothing is hidden and no Remove is drawn.
	Hidden Hidden
}

// ProgressFunc gives the last progress of each running package of run runID; nil or a missing package when
// none is known.
type ProgressFunc func(runID string) map[core.PackageID]core.Progress

// Server answers the pages and the JSON endpoints.
type Server struct {
	st     core.Store
	q      core.Queue
	clk    core.Clock
	token  string
	cfg    string      // the config file
	total  int64       // bytes of memory of the machine
	live   int         // poll period in milliseconds while something runs, as given at the start
	idle   int         // poll period in milliseconds otherwise, as given at the start
	dk     core.Docker // the containers panel's Docker; nil: the package default (see containersDocker)
	loc    *time.Location
	plans  planLister                    // the stored plans; nil: none shown
	ctl    Control                       // the run page's actions; nil: not available
	build  buildinfo.Info                // the build that serves the page, for the header
	bin    string                        // the wavego binary on disk; empty: no newer-binary notice
	start  time.Time                     // when the server started: a binary changed after it is newer than the server
	prog   ProgressFunc                  // the last progress of running packages; nil: the state's
	remote *Remote                       // the remote listener; nil: off
	hidden Hidden                        // what was removed from the board; nil: nothing, and no Remove buttons
	colors colorCache                    // the projects' colours
	tmplMu sync.Mutex                    // guards tmpls
	tmpls  map[string]*template.Template // the parsed pages, by their files (pageTemplate)
	pages  map[string]*template.Template
	mux    *http.ServeMux
	routes []string // the patterns registered on mux, for the page-list test
}

// New returns the handler of the page; it fails only when a template does not parse.
func New(opt Options) (*Server, error) {
	if opt.Store == nil {
		return nil, errors.New("web: no store given; open one with store.Open")
	}
	s := &Server{st: opt.Store, q: opt.Queue, clk: opt.Clock, token: opt.Token, cfg: opt.ConfigPath, total: opt.TotalMem, dk: opt.Docker,
		ctl: opt.Control, prog: opt.Progress, remote: opt.Remote, hidden: opt.Hidden, pages: map[string]*template.Template{}}
	if s.remote != nil && s.remote.Pairing == nil {
		return nil, errors.New("web: a remote listener needs the paired devices (Remote.Pairing)")
	}
	if opt.Plans != nil {
		s.plans = opt.Plans
	}
	if s.clk == nil {
		s.clk = core.RealClock{}
	}
	s.build, s.bin, s.start = opt.Build, opt.BinaryPath, s.clk.Now()
	if s.build == (buildinfo.Info{}) {
		s.build = buildinfo.Get()
	}
	if s.loc = opt.Location; s.loc == nil {
		s.loc = time.Local
	}
	s.live, s.idle = FastPollMS, SlowPollMS
	if opt.RefreshLive > 0 {
		s.live = int(opt.RefreshLive / time.Millisecond)
	}
	if opt.RefreshIdle > 0 {
		s.idle = int(opt.RefreshIdle / time.Millisecond)
	}
	for _, p := range []string{"queue", "run", "pkg", "error", "tickets", "tests", "testrun", "removed", "reports"} {
		t, err := s.pageTemplate(nil, "templates/"+p+".html")
		if err != nil {
			return nil, err
		}
		s.pages[p] = t
	}
	static, err := fs.Sub(staticFS, "static")
	if err != nil {
		return nil, err
	}
	m := newRouteMux()
	m.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(static)))
	m.HandleFunc("GET /{$}", s.page("queue", s.queueData))
	m.HandleFunc("GET /api/queue", s.api(s.queueData))
	m.HandleFunc("GET /runs/{id}", s.page("run", s.runPageMarkRead))
	m.HandleFunc("GET /runs/{id}/timeline", s.timelineFragment)
	// GET /runs/{id}/plan/{file...} is answered in ServeHTTP: as a pattern it would overlap
	// /runs/{id}/{pkg}/checks/{file} and /runs/{id}/{pkg}/containers.
	m.HandleFunc("GET /runs/{id}/plan", s.planFragment)
	m.HandleFunc("GET /api/runs/{id}/timeline", s.timelineAPI)
	m.HandleFunc("GET /compare", s.comparePage)
	m.HandleFunc("GET /api/compare", s.compareAPI)
	m.HandleFunc("GET /api/runs/{id}", s.api(s.runData))
	m.HandleFunc("GET /runs/{id}/{pkg}", s.page("pkg", s.pkgData))
	m.HandleFunc("GET /api/runs/{id}/{pkg}", s.api(s.pkgData))
	m.HandleFunc("GET /runs/{id}/{pkg}/checks/{file}", s.checkLog)
	m.HandleFunc("GET /graphs", toOverview)
	m.HandleFunc("GET /weekly", toOverview)
	m.HandleFunc("GET /overview", s.overviewPage)
	m.HandleFunc("GET /api/overview", s.overviewAPI)
	m.HandleFunc("GET /tickets", s.page("tickets", s.ticketsData))
	m.HandleFunc("GET /api/tickets", s.api(s.ticketsData))
	m.HandleFunc("GET /tests", s.page("tests", s.testsData))
	m.HandleFunc("GET /api/tests", s.api(s.testsData))
	m.HandleFunc("GET /tests/{id}", s.page("testrun", s.testRunData))
	m.HandleFunc("GET /api/tests/{id}", s.api(s.testRunData))
	m.HandleFunc("GET /tests/{id}/files/{pkg}/{file...}", s.testFile)
	m.HandleFunc("GET /settings", s.settingsPage)
	m.HandleFunc("GET /api/settings", s.settingsAPI)
	m.HandleFunc("POST /api/settings", s.guardWrite(s.settingsPost))
	m.HandleFunc("POST /api/pair", s.guardWrite(s.computerOnly(s.pairCode)))
	m.HandleFunc("POST /api/devices/remove", s.guardWrite(s.computerOnly(s.devicesRemove)))
	m.HandleFunc("GET /api/views", s.viewsAPI)
	m.HandleFunc("POST /api/views", s.guardWrite(s.viewsPost))
	m.HandleFunc("POST /api/views/remove", s.guardWrite(s.viewsRemove))
	m.HandleFunc("POST /api/runs/{id}/stop", s.guardWrite(s.runStop))
	m.HandleFunc("POST /api/runs/{id}/resume", s.guardWrite(s.runResume))
	m.HandleFunc("POST /api/runs/{id}/cancel", s.guardWrite(s.runCancel))
	m.HandleFunc("GET /questions", s.questionsPage)
	m.HandleFunc("GET /api/questions", s.api(s.questionsData))
	m.HandleFunc("POST /api/questions/{id}/answer", s.guardWrite(s.questionAnswer))
	m.HandleFunc("POST /api/questions/confirm", s.guardWrite(s.questionsConfirm))
	m.HandleFunc("GET /flows", s.flowsPage)
	m.HandleFunc("GET /api/flows", s.flowsAPI)
	m.HandleFunc("POST /api/flows", s.guardWrite(s.flowsPost))
	m.HandleFunc("GET /removed", s.page("removed", s.removedData))
	m.HandleFunc("GET /api/removed", s.api(s.removedData))
	m.HandleFunc("POST /api/hidden", s.guardWrite(s.hiddenPost))
	m.HandleFunc("GET /reports", s.page("reports", s.reportsData))
	m.HandleFunc("GET /reports/{project}/{id}", s.reportPage)
	m.HandleFunc("GET /api/reports", s.api(s.reportsData))
	m.HandleFunc("GET /runs/{id}/{pkg}/containers", s.containersFragment)
	m.HandleFunc("GET /api/runs/{id}/{pkg}/containers", s.containersAPI)
	m.HandleFunc("GET /api/runs/{id}/{pkg}/containers/{service}/logs", s.containerLogsAPI)
	m.HandleFunc("/", s.notFound)
	s.mux = m.ServeMux
	s.routes = m.patterns
	return s, nil
}

// toOverview answers the old /graphs and /weekly pages (v1.4 and before) with a permanent redirect to /overview.
// Their only parameter, project, becomes a filter term, so a bookmark keeps showing the same project.
func toOverview(w http.ResponseWriter, r *http.Request) {
	to := "/overview"
	var f core.RunFilter
	for _, p := range r.URL.Query()["project"] {
		if p = strings.TrimSpace(p); p != "" {
			f.Projects = append(f.Projects, p)
		}
	}
	if len(f.Projects) > 0 {
		to += "?" + url.Values{"q": {filterq.Format(f)}}.Encode()
	}
	http.Redirect(w, r, to, http.StatusMovedPermanently)
}

// ServeHTTP answers one request.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", "default-src 'self'; "+scriptPolicy+"; style-src 'self' 'unsafe-inline'; img-src 'self' data:")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		if id, file, ok := planPart(r.URL.Path); ok {
			s.planFile(w, r, id, file)
			return
		}
	}
	s.mux.ServeHTTP(w, r)
}

// notFound is an error answered with 404.
type notFound struct{ msg string }

func (e notFound) Error() string { return e.msg }

func errNotFound(msg string) error { return notFound{msg} }

// badRequest is an error answered with 400.
type badRequest struct{ msg string }

func (e badRequest) Error() string { return e.msg }

// forbidden is an error answered with 403: a write without the page's token, origin or host.
type forbidden struct{ msg string }

func (e forbidden) Error() string { return e.msg }

// errCode is the HTTP status of an error.
func errCode(err error) int {
	switch {
	case errors.As(err, new(forbidden)):
		return http.StatusForbidden
	case errors.As(err, new(notFound)):
		return http.StatusNotFound
	case errors.As(err, new(badRequest)):
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}

// dataFn builds the data of a page from a request.
type dataFn func(r *http.Request) (any, error)

// How often the page's script asks its JSON for changes: while something runs, and otherwise.
const (
	FastPollMS = 3000
	SlowPollMS = 15000
)

// pageData is what every page template gets.
type pageData struct {
	Title, Nav, API string
	Live            bool   // something runs: poll the API every PollLive, else every PollIdle
	Token           string // the secret a write sends back in TokenHeader
	PollLive        int    // milliseconds, from Options.RefreshLive
	PollIdle        int    // milliseconds, from Options.RefreshIdle
	Version         string // the short form of the serving build, for the header
	VersionLine     string // the full line of the serving build, the header's title and the Settings line
	Newer           bool   // the binary on disk is newer than this server: the page asks for a restart
	Remote          bool   // the remote listener is on: the header says "remote on" (v2.19 P1)
	Colors          string // the projects' colours as JSON, for wavego.color (v2.28)
	Wide            bool   // the page takes the full width: its data has wide() true (v2.28)
	D               any
}

// Poll is the page's refresh period in milliseconds.
func (p pageData) Poll() int {
	if p.Live {
		if p.PollLive > 0 {
			return p.PollLive
		}
		return FastPollMS
	}
	if p.PollIdle > 0 {
		return p.PollIdle
	}
	return SlowPollMS
}

// periods are the page's refresh periods in milliseconds, while something runs and otherwise: those of the
// config file when one is set and reads (v1.6 SPEC §10), else those given at the start.
func (s *Server) periods() (live, idle int) {
	live, idle = s.live, s.idle
	if s.cfg == "" {
		return live, idle
	}
	c, err := config.LoadFile(s.cfg)
	if err != nil {
		return live, idle
	}
	if c.Serve.RefreshLive > 0 {
		live = int(c.Serve.RefreshLive / time.Millisecond)
	}
	if c.Serve.RefreshIdle > 0 {
		idle = int(c.Serve.RefreshIdle / time.Millisecond)
	}
	return live, idle
}

// titled is implemented by page data that names its page.
type titled interface {
	head() (title, nav string, live bool)
}

func (s *Server) page(name string, fn dataFn) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		d, err := fn(r)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		pd := pageData{API: "/api" + r.URL.Path, D: d}
		if r.URL.Path == "/" {
			pd.API = "/api/queue"
		}
		if r.URL.RawQuery != "" {
			pd.API += "?" + r.URL.RawQuery
		}
		if t, ok := d.(titled); ok {
			pd.Title, pd.Nav, pd.Live = t.head()
		}
		s.render(w, http.StatusOK, name, pd)
	}
}

// frame fills in what every page's layout reads besides its own data: the token, the refresh periods, the
// build and the newer-binary notice.
func (s *Server) frame(pd *pageData) {
	pd.Token = s.token
	pd.PollLive, pd.PollIdle = s.periods()
	pd.Version, pd.VersionLine = s.build.Short(), s.build.Line()
	pd.Newer = s.newerBinary()
	pd.Remote = s.remote != nil
	_, pd.Colors = s.projectColors()
	if d, ok := pd.D.(wider); ok {
		pd.Wide = d.wide()
	}
}

// newerBinary reports whether the wavego binary on disk was written after this server started, so the page
// is served by an older build than the installed one.
func (s *Server) newerBinary() bool {
	if s.bin == "" {
		return false
	}
	fi, err := os.Stat(s.bin)
	return err == nil && fi.ModTime().After(s.start)
}

func (s *Server) render(w http.ResponseWriter, code int, name string, pd pageData) {
	s.frame(&pd)
	var b strings.Builder
	if err := s.pages[name].Execute(&b, pd); err != nil {
		http.Error(w, "web: render "+name+": "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	_, _ = w.Write([]byte(b.String()))
}

func (s *Server) api(fn dataFn) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		d, err := fn(r)
		if err != nil {
			code := errCode(err)
			writeJSON(w, code, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, d)
	}
}

// failJSON answers an error as {"error": "..."} with its status.
func failJSON(w http.ResponseWriter, err error) {
	writeJSON(w, errCode(err), map[string]string{"error": err.Error()})
}

// TokenHeader is the header a write carries the page's token in.
const TokenHeader = "X-Wavego-Token"

// guardWrite lets a write through only when its Host is a loopback name, its Origin (if any) is the page's
// own, and it carries the page's token; anything else is refused with 403 before h runs. On the remote
// listener a paired device's cookie, which RemoteHandler checked before, takes the place of the loopback host
// rule; the origin must then be the page's https one, and the token is needed all the same.
func (s *Server) guardWrite(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := s.checkWrite(r); err != nil {
			failJSON(w, err)
			return
		}
		h(w, r)
	}
}

func (s *Server) checkWrite(r *http.Request) error {
	if _, ok := onRemote(r); ok {
		if o := r.Header.Get("Origin"); o != "" && o != "https://"+r.Host {
			return forbidden{"refused: the request comes from " + o + ", not from this page"}
		}
		return s.checkToken(r)
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if ip := net.ParseIP(host); !strings.EqualFold(host, "localhost") && (ip == nil || !ip.IsLoopback()) {
		return forbidden{"refused: the request's host " + r.Host + " is not a loopback address; open the page at 127.0.0.1"}
	}
	if o := r.Header.Get("Origin"); o != "" && o != "http://"+r.Host {
		return forbidden{"refused: the request comes from " + o + ", not from this page"}
	}
	return s.checkToken(r)
}

// checkToken refuses a write that does not carry the page's token.
func (s *Server) checkToken(r *http.Request) error {
	got := r.Header.Get(TokenHeader)
	if s.token == "" || got == "" || subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) != 1 {
		return forbidden{"refused: the request does not carry this page's token; reload the page and try again"}
	}
	return nil
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		http.Error(w, "web: encode: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = w.Write(b)
}

type errorPage struct {
	Code    int
	Message string
}

func (e errorPage) head() (string, string, bool) { return fmt.Sprintf("%d", e.Code), "", false }

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	code := errCode(err)
	d := errorPage{Code: code, Message: err.Error()}
	s.render(w, code, "error", pageData{Title: http.StatusText(code), D: d})
}

// checkLog serves the full output of one check of a package as plain text.
func (s *Server) checkLog(w http.ResponseWriter, r *http.Request) {
	_, _, dir, err := s.openPkg(r.PathValue("id"), core.PackageID(r.PathValue("pkg")))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	name := r.PathValue("file")
	if name == "" || name != filepath.Base(name) || strings.HasPrefix(name, ".") {
		s.fail(w, r, errNotFound("no check log "+name))
		return
	}
	b, err := os.ReadFile(filepath.Join(dir, "checks", name))
	if err != nil {
		s.fail(w, r, errNotFound("no check log "+name+" in this package's folder (removed by gc?)"))
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write(b)
}

// CheckAddr refuses an address that is not loopback: the page has no sign-in, so it must not be reachable from
// another machine.
func CheckAddr(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("serve: %q is not host:port; use something like 127.0.0.1:7878", addr)
	}
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("serve: %q is not a loopback address; the page has no sign-in, so use 127.0.0.1, ::1 or localhost", addr)
	}
	return nil
}

// Listen checks the address and listens on it; the bound address is checked again (localhost may resolve to
// anything).
func Listen(addr string) (net.Listener, error) {
	if err := CheckAddr(addr); err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("serve: listen on %s: %w; choose another port with --addr", addr, err)
	}
	if ta, ok := ln.Addr().(*net.TCPAddr); !ok || !ta.IP.IsLoopback() {
		ln.Close()
		return nil, fmt.Errorf("serve: %s bound to %s, which is not loopback; use 127.0.0.1", addr, ln.Addr())
	}
	return ln, nil
}

// Serve answers on ln until ctx ends, then shuts down within 2 seconds.
func Serve(ctx context.Context, ln net.Listener, h http.Handler) error {
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
		if err := <-errc; err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}
}
