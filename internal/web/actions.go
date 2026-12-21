package web

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/triage"
)

// Control is what the run page's buttons call (v2.0 SPEC §6): the same stop, resume and cancel the chat tools
// use. status is a sentence for the page.
type Control interface {
	Stop(run string, now bool) (status string, err error)
	Resume(run string) (status string, err error)
	Cancel(run string) (status string, err error)
}

// ---- saved views (SPEC §5)

// ViewRow is a saved view as /api/views lists it: the view and its Overview address.
type ViewRow struct {
	Name   string `json:"name"`
	Query  string `json:"query"`
	Range  string `json:"range"`
	From   string `json:"from"`
	To     string `json:"to"`
	Bucket string `json:"bucket"`
	Link   string `json:"link"`
}

// viewLink is the Overview address of a view: an ordinary one, so it also works as a bookmark.
func viewLink(v core.View) string {
	q := url.Values{}
	for _, kv := range [][2]string{{"q", v.Query}, {"range", v.Range}, {"from", v.From}, {"to", v.To}, {"bucket", v.Bucket}} {
		if kv[1] != "" {
			q.Set(kv[0], kv[1])
		}
	}
	if len(q) == 0 {
		return "/overview"
	}
	return "/overview?" + q.Encode()
}

func viewRows(vs []core.View) []ViewRow {
	out := make([]ViewRow, 0, len(vs))
	for _, v := range vs {
		out = append(out, ViewRow{Name: v.Name, Query: v.Query, Range: v.Range, From: v.From, To: v.To, Bucket: v.Bucket, Link: viewLink(v)})
	}
	return out
}

// sameView says whether v shows what the request o shows: the same filter, range and steps. A view and a
// request with no range at all both mean the Overview's default range.
func sameView(v core.View, o *ovReq) bool {
	norm := func(rng, from, to string) string {
		if rng == "" && from == "" && to == "" {
			return "7d"
		}
		return rng
	}
	return v.Query == o.q && v.Bucket == o.vals.Get("bucket") && v.From == o.vals.Get("from") && v.To == o.vals.Get("to") &&
		norm(v.Range, v.From, v.To) == norm(o.vals.Get("range"), o.vals.Get("from"), o.vals.Get("to"))
}

// viewsAPI answers GET /api/views: the saved views by name, each with its address.
func (s *Server) viewsAPI(w http.ResponseWriter, r *http.Request) {
	vs, err := s.st.Query().Views()
	if err != nil {
		failJSON(w, err)
		return
	}
	writeJSON(w, http.StatusOK, viewRows(vs))
}

// The limits of the bodies of the views and run action writes.
const (
	maxViewBody       = 16 << 10
	maxViewRemoveBody = 4 << 10
	maxActionBody     = 4 << 10
)

// refuseView answers 400 with the reason.
func refuseView(w http.ResponseWriter, msg string) {
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": sentence(upFirst(msg))})
}

// viewAnswer answers a view write: the new list, or the reason it was refused.
func (s *Server) viewAnswer(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrViewRefused) {
		refuseView(w, err.Error())
		return
	}
	if err != nil {
		failJSON(w, err)
		return
	}
	s.viewsAPI(w, nil)
}

// viewsPost answers POST /api/views, after guardWrite let it through: it saves the view of the body
// ({"name", "query", "range", "from", "to", "bucket"}), replacing one of the same name; the answer is the list.
func (s *Server) viewsPost(w http.ResponseWriter, r *http.Request) {
	var b ViewRow
	if err := bodyDecoder(w, r, maxViewBody).Decode(&b); err != nil {
		if refuseTooLarge(w, err) {
			return
		}
		refuseView(w, `The request must be a JSON object such as {"name": "my projects", "query": "project:example-app", "range": "7d"}.`)
		return
	}
	v := core.View{Name: b.Name, Query: strings.TrimSpace(b.Query), Range: strings.TrimSpace(b.Range), From: strings.TrimSpace(b.From),
		To: strings.TrimSpace(b.To), Bucket: strings.TrimSpace(b.Bucket)}
	if err := store.CheckViewName(v.Name); err != nil {
		refuseView(w, err.Error())
		return
	}
	if v.Range != "" && (v.From != "" || v.To != "") {
		refuseView(w, "A view has a range or from and to dates, not both.")
		return
	}
	// The Overview's own validation: a view the Overview would refuse with 400 cannot be saved.
	if err := checkOverviewParamsAt(s.clk.Now(), v.Query, v.Range, v.From, v.To, v.Bucket); err != nil {
		refuseView(w, err.Error())
		return
	}
	s.viewAnswer(w, s.st.Query().SaveView(v))
}

// viewsRemove answers POST /api/views/remove, after guardWrite let it through: it forgets the view named in
// the body ({"name"}); the answer is the list.
func (s *Server) viewsRemove(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Name string `json:"name"`
	}
	err := bodyDecoder(w, r, maxViewRemoveBody).Decode(&b)
	if refuseTooLarge(w, err) {
		return
	}
	if err != nil || strings.TrimSpace(b.Name) == "" {
		refuseView(w, `The request must name the view to remove, such as {"name": "my projects"}.`)
		return
	}
	s.viewAnswer(w, s.st.Query().RemoveView(b.Name))
}

// ---- stop and resume on the run page (SPEC §6)

// RunAction is one button of the run page: what it does, the sentence its question says, and where it posts.
type RunAction struct {
	Key      string `json:"key"`      // drain | stop | resume | cancel
	Label    string `json:"label"`    // the button
	Sentence string `json:"sentence"` // what will happen, asked once in the page
	Confirm  string `json:"confirm"`  // the second button, that does it
	Path     string `json:"path"`     // POST
	Now      bool   `json:"now,omitempty"`
}

// runActions are the buttons of a run in this status: an active run drains or stops now, a stopped, failed or
// interrupted plan run resumes, a waiting run is cancelled; a finished or cancelled run has none. The page
// never offers rollback, land, a start of a plan or a change of the allow list.
func runActions(id, status, kind, after string) []RunAction {
	base := "/api/runs/" + url.PathEscape(id) + "/"
	switch status {
	case core.RunRunning, core.RunDraining:
		return []RunAction{
			{Key: "drain", Label: "Drain", Confirm: "Yes, drain the run", Path: base + "stop",
				Sentence: "The running sessions finish their work and no new session starts; then the run stops, and it can be resumed later."},
			{Key: "stop", Label: "Stop now", Confirm: "Yes, stop it now", Path: base + "stop", Now: true,
				Sentence: "Every running session is stopped at once and the run stops; the unfinished packages run again when the run is resumed."},
		}
	case core.RunStopped, "failed", core.RunInterrupted:
		if kind == core.RunKindLand {
			return nil
		}
		return []RunAction{{Key: "resume", Label: "Resume", Confirm: "Yes, resume the run", Path: base + "resume",
			Sentence: "The run continues in the background from where it ended: the packages that did not finish start again; the finished ones are kept."}}
	case core.RunWaiting:
		what := "the run it waits for"
		if after != "" {
			what = "run " + after
		}
		return []RunAction{{Key: "cancel", Label: "Cancel", Confirm: "Yes, cancel the run", Path: base + "cancel",
			Sentence: "The run stops waiting for " + what + " and never starts; nothing has run yet, so nothing is lost."}}
	}
	return nil
}

// actionBody is what a run page button posts: the confirmation of its second click, and for stop whether now.
type actionBody struct {
	Now     bool `json:"now"`
	Confirm bool `json:"confirm"`
}

// runAction answers POST /api/runs/{id}/<what>, after guardWrite let it through: with the confirmation of the
// second click it calls the Control and answers {"status"} with the new status in words, or {"error"} with
// the reason in words.
func (s *Server) runAction(what string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var b actionBody
		if err := bodyDecoder(w, r, maxActionBody).Decode(&b); err != nil && !errors.Is(err, io.EOF) {
			if refuseTooLarge(w, err) {
				return
			}
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": `The request must be a JSON object such as {"confirm": true}.`})
			return
		}
		if !b.Confirm {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Nothing was done: the page asks first, and the action needs the confirmation of the second click."})
			return
		}
		if s.ctl == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Runs cannot be stopped or resumed from this page: wavego serve was started without that."})
			return
		}
		id := r.PathValue("id")
		if _, err := s.st.OpenRun(id); err != nil {
			failJSON(w, errNotFound(sentence(err.Error())))
			return
		}
		var status string
		var err error
		switch what {
		case "stop":
			status, err = s.ctl.Stop(id, b.Now)
		case "resume":
			status, err = s.ctl.Resume(id)
		case "cancel":
			status, err = s.ctl.Cancel(id)
		}
		if err != nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": sentence(upFirst(err.Error()))})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": sentence(upFirst(status))})
	}
}

// runStop answers POST /api/runs/{id}/stop ({"now": bool, "confirm": true}).
func (s *Server) runStop(w http.ResponseWriter, r *http.Request) { s.runAction("stop")(w, r) }

// runResume answers POST /api/runs/{id}/resume ({"confirm": true}).
func (s *Server) runResume(w http.ResponseWriter, r *http.Request) { s.runAction("resume")(w, r) }

// runCancel answers POST /api/runs/{id}/cancel ({"confirm": true}).
func (s *Server) runCancel(w http.ResponseWriter, r *http.Request) { s.runAction("cancel")(w, r) }

// ---- triage on the run page (SPEC §4, where it shows)

// TriageView is the triage block of the run page; nil when the run's last end had no triage.
type TriageView struct {
	Note       string  `json:"note,omitempty"` // the sentence when there is no diagnosis to show
	Cause      string  `json:"cause,omitempty"`
	Kind       string  `json:"kind,omitempty"`
	Next       string  `json:"next,omitempty"`
	Confidence string  `json:"confidence,omitempty"`
	CostUSD    float64 `json:"cost_usd,omitempty"`
}

// maxTriageFile is how much of triage.md the page reads.
const maxTriageFile = 64 << 10

// triageView builds the triage block from the folded state and the run folder's triage.md.
func triageView(st *core.TriageState, dir string) *TriageView {
	if st == nil {
		return nil
	}
	if !st.Done {
		return &TriageView{Note: "Triage is reading why the run ended; its diagnosis shows here when it is done."}
	}
	if !st.Finished {
		return &TriageView{Note: "Triage did not finish: its session failed or wrote no diagnosis. The report and the packages' logs below are all there is.", CostUSD: st.CostUSD}
	}
	v := &TriageView{Kind: st.Kind, Next: st.Next, Confidence: st.Confidence, CostUSD: st.CostUSD}
	md := readTriage(filepath.Join(dir, core.TriageFile))
	parsed := parseTriage(md)
	if res, err := triage.Parse(md); err == nil && res.Cause != "" {
		parsed = triageParts{cause: res.Cause, kind: res.Kind, next: res.Next, confidence: res.Confidence}
	}
	v.Cause = parsed.cause
	if v.Kind == "" {
		v.Kind = parsed.kind
	}
	if v.Next == "" {
		v.Next = parsed.next
	}
	if v.Confidence == "" {
		v.Confidence = parsed.confidence
	}
	if v.Cause == "" {
		v.Note = "The cause is not shown: " + core.TriageFile + " in the run folder is missing or names no cause."
	}
	return v
}

func readTriage(path string) []byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	b, _ := io.ReadAll(io.LimitReader(f, maxTriageFile))
	return b
}

// triageParts are the four parts of triage.md.
type triageParts struct{ cause, kind, next, confidence string }

// triageLabels are the parts' labels, as a heading ("## Cause") or a bold or plain label ("**Kind**: ...").
var triageLabels = []string{"cause", "kind", "next step", "confidence"}

// parseTriage reads the four parts of triage.md leniently: each starts at a line that begins with its label
// and runs to the next label.
func parseTriage(md []byte) triageParts {
	parts := map[string][]string{}
	cur := ""
	for _, line := range strings.Split(strings.ReplaceAll(string(md), "\r\n", "\n"), "\n") {
		l := strings.TrimLeft(line, "#*-_ \t")
		low := strings.ToLower(l)
		label := ""
		for _, k := range triageLabels {
			if strings.HasPrefix(low, k) {
				rest := low[len(k):]
				if rest == "" || strings.ContainsRune("*_:- \t", rune(rest[0])) {
					label = k
				}
			}
		}
		if label != "" {
			cur = label
			if rest := strings.TrimLeft(l[len(label):], "*_:-— \t"); rest != "" {
				parts[cur] = append(parts[cur], rest)
			}
			continue
		}
		if cur != "" {
			parts[cur] = append(parts[cur], line)
		}
	}
	get := func(k string) string { return strings.TrimSpace(strings.Join(parts[k], "\n")) }
	return triageParts{cause: get("cause"), kind: get("kind"), next: get("next step"), confidence: get("confidence")}
}
