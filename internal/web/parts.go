package web

import (
	"fmt"
	"html/template"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/hidden"
)

// The shared parts of the pages (v2.28 INTERFACES §5): templates/parts.html draws them, style.css has their
// classes, and pageTemplate parses them with every page. A page puts the types below in its data and calls the
// part with the field. None of them uses a style attribute, so they are fine on the Overview too. Their JSON
// leaves out what changes with the clock alone, so a page's /api/ answer changes only when something happened.

// Heading is what a thing is called: its project's dot and name, its title (a link when URL is set) and small
// print under it, such as the id. All of it is made of spans, so it fits in an h1, an h2, a summary or a cell:
//
//	Heading: Heading{Project: r.Project, Title: r.Title, Sub: r.ID, URL: "/runs/" + r.ID}
//	<h2>{{template "heading" .Heading}}</h2>     <td>{{template "heading" .Heading}}</td>
type Heading struct {
	Project string `json:"project,omitempty"`
	Title   string `json:"title"`
	Sub     string `json:"sub,omitempty"`
	URL     string `json:"url,omitempty"`
}

// Tab is one tab: a link with its count in a pill (NoCount leaves the pill out); Here marks the current one.
//
//	Tabs: []Tab{{Label: "Active", Count: 2, URL: "/flows", Here: true}, {Label: "Finished", Count: 31, URL: "/flows?tab=finished"}}
//	{{template "tabs" .Tabs}}
type Tab struct {
	Label   string `json:"label"`
	Count   int    `json:"count"`
	URL     string `json:"url"`
	Here    bool   `json:"here,omitempty"`
	NoCount bool   `json:"-"`
}

// Progress is a thin bar of what is done, runs and failed out of Total; what is left is the empty rest. Nothing
// is drawn for a Total of 0.
//
//	{{template "progress" .Progress}}     Progress: Progress{Done: 7, Running: 2, Failed: 1, Total: 12}
type Progress struct {
	Done    int `json:"done"`
	Running int `json:"running"`
	Failed  int `json:"failed"`
	Total   int `json:"total"`
}

// Text is the bar in words, for a screen reader and its tooltip: "7 of 12 done, 2 running, 1 failed".
func (p Progress) Text() string {
	s := fmt.Sprintf("%d of %d done", p.Done, p.Total)
	if p.Running > 0 {
		s += fmt.Sprintf(", %d running", p.Running)
	}
	if p.Failed > 0 {
		s += fmt.Sprintf(", %d failed", p.Failed)
	}
	return s
}

// barPart is one segment of the bar, in percent of its width.
type barPart struct{ Class, X, W string }

// Parts are the segments from the left: done, failed, running. They never pass the end of the bar.
func (p Progress) Parts() []barPart {
	var out []barPart
	at := 0
	for _, s := range []struct {
		class string
		n     int
	}{{"done", p.Done}, {"failed", p.Failed}, {"running", p.Running}} {
		n := min(s.n, p.Total-at)
		if n <= 0 {
			continue
		}
		pc := func(n int) string { return strconv.FormatFloat(100*float64(n)/float64(p.Total), 'f', 2, 64) }
		out = append(out, barPart{Class: s.class, X: pc(at), W: pc(n)})
		at += n
	}
	return out
}

// Ago is a time as a person says it, with the exact time as its tooltip. Make it with s.ago(t); the zero Ago
// (from the zero time) draws nothing. app.js keeps the words right while the page stays open.
//
//	Ended: s.ago(r.Ended)
//	{{template "ago" .Ended}}
type Ago struct {
	Text  string `json:"-"`               // "2 h ago": it changes with the clock, so it is not in the JSON
	Exact string `json:"exact,omitempty"` // "2026-12-26 14:05:09"
	At    string `json:"at,omitempty"`    // RFC 3339
}

// ago says t against the page's clock, in the page's zone: "just now", "3 min ago", "2 h ago", "yesterday 14:05",
// then the date, with its year when it is not this one. A time to come is written out.
func (s *Server) ago(t time.Time) Ago { return agoAt(t, s.clk.Now(), s.loc) }

func agoAt(t, now time.Time, loc *time.Location) Ago {
	if t.IsZero() {
		return Ago{}
	}
	t, now = t.In(loc), now.In(loc)
	a := Ago{Exact: fmtTimeIn(t, loc), At: t.Format(time.RFC3339)}
	d := now.Sub(t)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	switch {
	case d < -time.Minute:
		a.Text = t.Format("2 Jan 15:04")
	case d < time.Minute:
		a.Text = "just now"
	case d < time.Hour:
		a.Text = fmt.Sprintf("%d min ago", int(d/time.Minute))
	case d < 12*time.Hour || !t.Before(today):
		a.Text = fmt.Sprintf("%d h ago", int(d/time.Hour))
	case !t.Before(today.AddDate(0, 0, -1)):
		a.Text = "yesterday " + t.Format("15:04")
	case t.Year() == now.Year():
		a.Text = t.Format("2 Jan")
	default:
		a.Text = t.Format("2 Jan 2006")
	}
	return a
}

// The status part takes the word alone and draws the dot and the word, with what the word means as its tooltip;
// nothing for "".
//
//	{{template "status" .Status}}

// Removable is a thing with a Remove button, or with a checkbox to remove several at once. Make it with
// s.removable, which gives nil when the page cannot remove things; nil draws nothing. An active thing (SPEC S1)
// gets no button: leave its field nil. static/remove.js does the rest: the page only places the parts, inside the
// element that goes away, which it marks with data-removable (a row, a card, a list item).
//
//	Remove: s.removable(hidden.Run, r.Project, r.ID, r.Title)
//	<tr data-removable><td>{{template "pick" .Remove}}</td> ... <td>{{template "remove" .Remove}}</td></tr>
type Removable struct {
	Kind    hidden.Kind `json:"kind"`
	Project string      `json:"project,omitempty"`
	ID      string      `json:"id"`
	Title   string      `json:"title,omitempty"`
}

// removable is the Remove button of a thing; nil when nothing can be removed on this page server.
func (s *Server) removable(kind hidden.Kind, project, id, title string) *Removable {
	if s.hidden == nil || id == "" {
		return nil
	}
	if title == "" {
		title = id
	}
	return &Removable{Kind: kind, Project: project, ID: id, Title: title}
}

// Removed is the line at the foot of a list that leaves removed things out: "4 removed", a link to them. Nothing
// is drawn for a Count of 0.
//
//	Removed: removedOf(hidden.Flow, n)
//	{{template "removed" .Removed}}
type Removed struct {
	Count int    `json:"count"`
	URL   string `json:"url,omitempty"`
}

// removedOf is the line for n removed things of a kind.
func removedOf(kind hidden.Kind, n int) Removed {
	return Removed{Count: n, URL: "/removed?kind=" + url.QueryEscape(string(kind))}
}

// wider is implemented by page data that wants the full width instead of the centred column (body data-wide);
// one section of a page gets it with class="wide" on that child of main.
type wider interface{ wide() bool }

// layoutFiles are parsed with every page.
var layoutFiles = []string{"templates/layout.html", "templates/parts.html", "templates/pager.html"}

// pageTemplate is the template of a page: the layout, the parts, the pager and the page's own files, with
// projectColor and projectClass giving this server's colours. It is parsed once per server; extra adds functions.
//
//	t, err := s.pageTemplate(nil, "templates/flows.html")
func (s *Server) pageTemplate(extra template.FuncMap, files ...string) (*template.Template, error) {
	key := strings.Join(files, "\n")
	s.tmplMu.Lock()
	defer s.tmplMu.Unlock()
	if t := s.tmpls[key]; t != nil {
		return t, nil
	}
	t, err := template.New("layout.html").Funcs(funcs).Funcs(paletteFuncs).
		Funcs(template.FuncMap{"projectColor": s.color, "projectClass": func(p string) string { return dotClass(s.color(p)) }}).
		Funcs(extra).ParseFS(templateFS, append(append([]string(nil), layoutFiles...), files...)...)
	if err != nil {
		return nil, fmt.Errorf("web: template %s: %w", strings.Join(files, ", "), err)
	}
	if s.tmpls == nil {
		s.tmpls = map[string]*template.Template{}
	}
	s.tmpls[key] = t
	return t, nil
}
