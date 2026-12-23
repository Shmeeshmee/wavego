package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/models"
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
	Suggest             bool   // the input suggests the model aliases
	Warn                string // about the value, which stands all the same: a pinned model
}

// settingGroup is one panel of the page.
type settingGroup struct {
	ID, Name string
	Editable bool
	Rows     []settingRow
	Models   *modelsBox // the models by project (v2.30 SPEC S2); only in the group Models
}

// modelsBox is the part of the Models card that sets models.by_repo one project at a time. The script shows it
// in place of the setting's lines.
type modelsBox struct {
	Aliases, Efforts []string
	Projects         []modelProject
}

type modelProject struct {
	Repo string
	Rows []modelRow
}

// modelRow is one use of one project: what it sets, and what applies where it sets nothing.
type modelRow struct {
	ID, Use, Meaning      string
	Model, Effort         string
	ModelElse, EffortElse string
	Warn                  string
}

// modelAliases are the model names that follow the newest version, as suggestions; any other name is taken too.
var modelAliases = []string{"opus", "sonnet", "haiku", "fable"}

var useMeanings = map[config.Use]string{
	config.UsePackage:     "packages of a plan, and triage",
	config.UseIntegration: "integrations of a plan",
	config.UseFix:         "fix sessions of lands and deploys",
	config.UseTest:        "test runs",
	config.UsePlan:        "planning a ticket",
	config.UseAll:         "every use not set above",
}

// fallbackText says what applies where a field is not set: "opus, from the machine". ticket marks the value of
// tickets.plan_model or tickets.plan_effort.
func fallbackText(value, from string, ticket bool) string {
	switch {
	case from == core.FromProject:
		return value + ", from this project's all"
	case from == core.FromMachine && ticket:
		return value + ", from the machine's setting for tickets"
	case from == core.FromMachine:
		return value + ", from the machine"
	}
	return "the claude command decides"
}

// pinnedText is the warning about a pinned model name; "" for any other name.
func pinnedText(name string) string {
	alias, pinned := models.Pinned(name)
	if !pinned {
		return ""
	}
	return "This names one version; " + alias + " follows the newest."
}

// modelProjectRows are the rows of repo, whose fields' ids start with id.
func modelProjectRows(c config.Config, repo, id string) []modelRow {
	uses := c.Models.ByRepo[repo]
	var rows []modelRow
	for _, u := range config.Uses {
		// What applies without this entry: the choice of a project that has only its other ones.
		rest := map[config.Use]config.ModelEntry{}
		for k, e := range uses {
			if k != u {
				rest[k] = e
			}
		}
		without := c
		without.Models = config.Models{ByRepo: map[string]map[config.Use]config.ModelEntry{repo: rest}}
		ch, own := without.ChoiceFor(repo, u), uses[u]
		plan := u == config.UsePlan
		rows = append(rows, modelRow{ID: id + "-" + string(u), Use: string(u), Meaning: useMeanings[u], Model: own.Model, Effort: own.Effort,
			ModelElse:  fallbackText(ch.Model, ch.ModelFrom, plan && c.Tickets.PlanModel != ""),
			EffortElse: fallbackText(ch.Effort, ch.EffortFrom, plan && c.Tickets.PlanEffort != ""),
			Warn:       pinnedText(own.Model)})
	}
	return rows
}

// modelsBox lists the allowed repositories and those models.by_repo names, by path.
func (s *Server) modelsBox(c config.Config) *modelsBox {
	repos := slices.Clone(c.MCP.AllowRepos)
	if fl := s.flowsOf(); fl != nil {
		// The same list with the repositories of mcp.allow_parents; the config's own when it cannot be read.
		if list, err := fl.FlowRepos(); err == nil {
			repos = nil
			for _, r := range list {
				repos = append(repos, r.Repo)
			}
		}
	}
	for r := range c.Models.ByRepo {
		repos = append(repos, r)
	}
	for i, r := range repos {
		repos[i] = filepath.Clean(strings.TrimSpace(r))
	}
	repos = slices.DeleteFunc(repos, func(r string) bool { return !filepath.IsAbs(r) })
	slices.Sort(repos)
	b := &modelsBox{Aliases: modelAliases, Efforts: config.Efforts}
	for i, r := range slices.Compact(repos) {
		b.Projects = append(b.Projects, modelProject{Repo: r, Rows: modelProjectRows(c, r, "models-"+strconv.Itoa(i+1))})
	}
	return b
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
	c, err := config.LoadFile(s.cfg)
	if err != nil {
		return settingsView{}, err
	}
	list := config.Settings(c)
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
				if st.Key == "run.model" {
					r.Suggest, r.Warn = true, pinnedText(st.Value)
				}
				r.Bounds = strings.TrimSpace(r.Bounds)
			}
			g.Rows = append(g.Rows, r)
		}
		if name == config.GroupModels {
			g.Models = s.modelsBox(c)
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

// modelsKey is the setting POST /api/settings also takes by project.
const modelsKey = "models.by_repo"

// settingsMu makes a write of the settings one step: models by project are merged into the file's list, so no
// other write of the page may come between the reading and the writing.
var settingsMu sync.Mutex

// modelChange is the change of one use of one project: a field that is left out stays, an empty one is unset.
type modelChange struct {
	Model  *string `json:"model"`
	Effort *string `json:"effort"`
}

// modelRefusal is why a change of models by project is refused, and the field it is about.
type modelRefusal struct{ repo, use, field, msg string }

// mergeModels returns the entries of cur with the changes of raw, {repository path: {use: {"model", "effort"}}}.
// What raw does not name stays; an entry left with no model and no effort is removed.
func mergeModels(cur config.Models, raw map[string]any) (config.Models, *modelRefusal) {
	b, err := json.Marshal(raw)
	if err != nil {
		return cur, &modelRefusal{msg: modelsKey + " cannot be read: " + err.Error() + "."}
	}
	var changes map[string]map[string]modelChange
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&changes); err != nil {
		return cur, &modelRefusal{msg: modelsKey + " by project takes {\"<repository path>\": {\"<use>\": {\"model\": \"opus\", \"effort\": \"high\"}}}."}
	}
	out := config.Models{ByRepo: map[string]map[config.Use]config.ModelEntry{}}
	for repo, uses := range cur.ByRepo {
		out.ByRepo[repo] = map[config.Use]config.ModelEntry{}
		for u, e := range uses {
			out.ByRepo[repo][u] = e
		}
	}
	for _, sent := range sortedKeys(changes) {
		repo := filepath.Clean(strings.TrimSpace(sent))
		for _, use := range sortedKeys(changes[sent]) {
			refuse := func(field, msg string) (config.Models, *modelRefusal) {
				return cur, &modelRefusal{repo: sent, use: use, field: field, msg: msg}
			}
			// The path and the use, judged with a model that is right.
			if _, errs := config.ParseModels([]string{strings.TrimSpace(sent) + ":" + use + "=opus"}); len(errs) > 0 {
				return refuse("", fmt.Sprintf("%v.", errs[0]))
			}
			u, ch := config.Use(use), changes[sent][use]
			e := out.ByRepo[repo][u]
			if ch.Model != nil {
				e.Model = strings.TrimSpace(*ch.Model)
			}
			if ch.Effort != nil {
				e.Effort = strings.TrimSpace(*ch.Effort)
			}
			if e.Effort != "" {
				if err := config.CheckEffort(e.Effort); err != nil {
					return refuse("effort", fmt.Sprintf("The effort of %s: %v.", use, err))
				}
			}
			switch {
			case strings.ContainsAny(e.Model, "= \t\r\n"):
				return refuse("model", fmt.Sprintf("The model of %s: %q is not a model name, since it holds a space or an equals sign.", use, e.Model))
			case strings.Contains(e.Model, "/") && e.Effort == "":
				return refuse("model", fmt.Sprintf("The model of %s: %q has a slash, so it needs an effort beside it; choose one.", use, e.Model))
			}
			if e == (config.ModelEntry{}) {
				delete(out.ByRepo[repo], u)
				continue
			}
			if out.ByRepo[repo] == nil {
				out.ByRepo[repo] = map[config.Use]config.ModelEntry{}
			}
			out.ByRepo[repo][u] = e
		}
	}
	return out, nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// settingsPost answers POST /api/settings, after guardWrite let it through: it changes settings. The body is
// a JSON object of key and value (a string, a number or true/false); every key is checked before any is
// written, and the answer is the new list. The value of models.by_repo may also be an object that changes some
// projects and leaves the others (see mergeModels); its refusal also names the "repo", "use" and "field".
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
	settingsMu.Lock()
	defer settingsMu.Unlock()
	keys := sortedKeys(body)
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
		case map[string]any:
			if k != modelsKey {
				refuseSetting(w, k, "The value of "+k+" must be a string, a number, true or false.")
				return
			}
			c, err := config.LoadFile(s.cfg)
			if err != nil {
				failJSON(w, err)
				return
			}
			m, no := mergeModels(c.Models, x)
			if no != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": no.msg, "key": k, "repo": no.repo, "use": no.use, "field": no.field})
				return
			}
			v = strings.Join(m.List(), "\n")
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
