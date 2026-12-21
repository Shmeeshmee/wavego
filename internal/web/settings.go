package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/Shmeeshmee/wavego/internal/config"
)

// settingsTemplate is the Settings page; it is parsed once, beside the pages New parses.
var settingsTemplate = sync.OnceValues(func() (*template.Template, error) {
	return template.New("layout.html").Funcs(funcs).Funcs(paletteFuncs).ParseFS(templateFS, "templates/layout.html", "templates/settings.html")
})

// settingRow is one setting as the page shows it.
type settingRow struct {
	config.Setting
	Shown, ShownDefault string // the value and the default with their unit
	Bounds              string // what the input takes, with its unit; "" for a choice
	Input               string // "number" | "text" | "select" | "textarea"; "" for a read-only setting
	Options             []string
}

// settingGroup is one panel of the page.
type settingGroup struct {
	ID, Name string
	Editable bool
	Rows     []settingRow
}

// settingsView is the data of the Settings page.
type settingsView struct {
	Path    string // the config file
	Version string // the full line of the build that serves the page (v2.1)
	Groups  []settingGroup
	// Remote is the "Pair a phone" box and the paired devices (v2.19 P2): only on the loopback listener; nil
	// on the remote one.
	Remote *remoteBox
}

func (settingsView) head() (string, string, bool) { return "Settings", "settings", false }

// unit names what a whole-number setting counts.
var settingUnits = map[string]string{"memory.max_sessions": "sessions", "run.max": "sessions", "land.rounds": "rounds"}

// shown writes a value of a setting for a person, with its unit.
func shown(s config.Setting, v string) string {
	switch s.Kind {
	case "int":
		if u := settingUnits[s.Key]; u != "" {
			return v + " " + u
		}
		return v
	case "bool":
		if v == "true" {
			return "yes"
		}
		return "no"
	case "money":
		f, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return v
		}
		if f == 0 {
			return "$0 (no cap)"
		}
		return fmt.Sprintf("$%.2f", f)
	case "size":
		return sizeText(v)
	case "number":
		if v == "0" {
			return "0 (off)"
		}
		return v
	case "lines":
		v = strings.Join(config.Lines(v), ", ")
	}
	if v == "" {
		if s.Kind == "list" || s.Kind == "lines" {
			return "none"
		}
		return "not set"
	}
	return v
}

// sizeText writes a size as config.FormatSize gives it ("6G") with its unit: "6 GiB".
func sizeText(v string) string {
	if n := len(v); n > 0 && strings.ContainsRune("KMGT", rune(v[n-1])) {
		return v[:n-1] + " " + v[n-1:] + "iB"
	}
	return v + " bytes"
}

func (s *Server) settingsList() ([]config.Setting, error) {
	c, err := config.LoadFile(s.cfg)
	if err != nil {
		return nil, err
	}
	return config.Settings(c), nil
}

func (s *Server) settingsView() (settingsView, error) {
	list, err := s.settingsList()
	if err != nil {
		return settingsView{}, err
	}
	v := settingsView{Path: s.cfg, Version: s.build.Line()}
	for i, name := range config.Groups {
		g := settingGroup{ID: "settings-" + strconv.Itoa(i+1), Name: name, Editable: name != config.GroupReadOnly}
		for _, st := range list {
			if st.Group != name {
				continue
			}
			r := settingRow{Setting: st, Shown: shown(st, st.Value), ShownDefault: shown(st, st.Default)}
			if st.Editable {
				switch st.Kind {
				case "int":
					r.Input, r.Bounds = "number", st.Min+" to "+st.Max+" "+settingUnits[st.Key]
				case "number":
					// The only number setting, run.turn_budget_margin, also takes 0 (off) below its minimum.
					r.Input, r.Bounds = "text", "0 or "+st.Min+" to "+st.Max
				case "size":
					r.Input, r.Bounds = "text", "at least "+sizeText(st.Min)
					if s.total > 0 {
						r.Bounds = sizeText(st.Min) + " to " + sizeText(config.FormatSize(s.total)) + ", the memory of this machine"
					}
				case "duration":
					r.Input, r.Bounds = "text", st.Min+" to "+st.Max
				case "money":
					r.Input, r.Bounds = "text", "$"+st.Min+" to $"+st.Max+" (0: no cap)"
				case "bool":
					r.Input, r.Options = "select", []string{"true", "false"}
				case "choice":
					r.Input, r.Options = "select", st.Choices
				case "lines":
					r.Input, r.Bounds = "textarea", "one per line; empty: none"
				}
				r.Bounds = strings.TrimSpace(r.Bounds)
			}
			g.Rows = append(g.Rows, r)
		}
		if len(g.Rows) > 0 {
			v.Groups = append(v.Groups, g)
		}
	}
	return v, nil
}

// settingsPage answers GET /settings: every setting, the changeable ones with an input.
func (s *Server) settingsPage(w http.ResponseWriter, r *http.Request) {
	v, err := s.settingsView()
	if err != nil {
		s.fail(w, r, fmt.Errorf("the config file does not load, so its settings cannot be shown: %w", err))
		return
	}
	if _, remote := onRemote(r); !remote {
		v.Remote = s.remoteBox()
	}
	t, err := settingsTemplate()
	if err != nil {
		http.Error(w, "web: template settings: "+err.Error(), http.StatusInternalServerError)
		return
	}
	pd := pageData{API: "/api/settings", D: v}
	s.frame(&pd)
	pd.Title, pd.Nav, pd.Live = v.head()
	var b strings.Builder
	if err := t.Execute(&b, pd); err != nil {
		http.Error(w, "web: render settings: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, b.String())
}

// settingsAPI answers GET /api/settings: the list of settings.
func (s *Server) settingsAPI(w http.ResponseWriter, r *http.Request) {
	list, err := s.settingsList()
	if err != nil {
		failJSON(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

// maxSettingsBody bounds the body of a settings write.
const maxSettingsBody = 64 << 10

// refuseSetting answers 400 with the reason and the key it is about.
func refuseSetting(w http.ResponseWriter, key, msg string) {
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg, "key": key})
}

// settingsPost answers POST /api/settings, after guardWrite let it through: it changes settings. The body is
// a JSON object of key and value (a string, a number or true/false); every key is checked before any is
// written, and the answer is the new list.
func (s *Server) settingsPost(w http.ResponseWriter, r *http.Request) {
	if s.cfg == "" {
		failJSON(w, errors.New("this page was started without a config file, so settings cannot be changed here"))
		return
	}
	dec := bodyDecoder(w, r, maxSettingsBody)
	dec.UseNumber()
	var body map[string]any
	err := dec.Decode(&body)
	if refuseTooLarge(w, err) {
		return
	}
	if err != nil || body == nil {
		refuseSetting(w, "", "The request must be a JSON object of setting and value, such as {\"run.max\": 3}.")
		return
	}
	keys := make([]string, 0, len(body))
	for k := range body {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	values := map[string]string{}
	for _, k := range keys {
		var v string
		switch x := body[k].(type) {
		case string:
			v = x
		case json.Number:
			v = x.String()
		case bool:
			v = strconv.FormatBool(x)
		default:
			refuseSetting(w, k, "The value of "+k+" must be a string, a number, true or false.")
			return
		}
		if err := config.Validate(k, v, s.total); err != nil {
			refuseSetting(w, k, err.Error())
			return
		}
		values[k] = strings.TrimSpace(v)
	}
	if len(values) > 0 {
		if err := config.Set(s.cfg, values); err != nil {
			if errors.Is(err, config.ErrWouldNotLoad) {
				key := ""
				if len(keys) == 1 {
					key = keys[0]
				}
				refuseSetting(w, key, "Not saved: "+err.Error()+".")
				return
			}
			failJSON(w, err)
			return
		}
	}
	list, err := s.settingsList()
	if err != nil {
		failJSON(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}
