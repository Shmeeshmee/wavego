package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/hidden"
	"github.com/Shmeeshmee/wavego/internal/questions"
)

// The Questions view (v2.12 SPEC Q9): GET /questions, its data at GET /api/questions, and the answer box's
// POST /api/questions/<id>/answer, a page write like stop and resume (the same token, origin and host check).
//
// The page reads and answers questions through its Control: when the Control also implements Questions, the
// view lists what it gives and the boxes answer through it; otherwise the view says it is not available, as the
// run page's buttons do without a Control.
//
// GET /questions takes ?run=<id> (the questions of one run), ?kind=<kind> (one kind) and ?all=1 (also those
// older than retention.questions); with ?part=list it answers only the two groups, as an HTML fragment, which
// the run page and the Tickets page put in their own Questions section (questions.js).

// Questions lists and answers the owner's open questions (internal/questions' List and Answer).
type Questions interface {
	ListQuestions(ctx context.Context, all bool) ([]core.Question, error)
	AnswerQuestion(ctx context.Context, r core.AnswerRequest) (core.AnswerResult, error)
}

// QuestionsUnavailable is the sentence of the view, and the refusal of an answer, when the page has no inbox.
const QuestionsUnavailable = "Questions are not available: this page was started without the inbox."

// The sentences of the two groups when they are empty.
const (
	QuestionsNoneWaiting = "Nothing waits on you."
	QuestionsNoneReview  = "No defaults to review."
)

// maxAnswer bounds the body of an answer: the text of a sentence or a page, never a file.
const maxAnswer = 64 << 10

// QuestionRow is one question as the view shows it: the question and its links, its time in the page's zone.
type QuestionRow struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Blocking bool   `json:"blocking"`
	Project  string `json:"project"`
	Repo     string `json:"repo,omitempty"`
	Run      string `json:"run,omitempty"`
	RunURL   string `json:"run_url,omitempty"`
	Pkg      string `json:"pkg,omitempty"`
	PkgURL   string `json:"pkg_url,omitempty"`
	Issue    int    `json:"issue,omitempty"`
	IssueURL string `json:"issue_url,omitempty"`
	// IssueText names the issue for a person: "issue #12", or a Jira ticket's key.
	IssueText string `json:"-"`
	// Flow, Plan, PR and PRURL are a flow question's (v2.14 SPEC F4): the flow, its stuck plan and its pull
	// request; FlowURL the flows page.
	Flow     string `json:"flow,omitempty"`
	FlowURL  string `json:"flow_url,omitempty"`
	Plan     string `json:"plan,omitempty"`
	PR       int    `json:"pr,omitempty"`
	PRURL    string `json:"pr_url,omitempty"`
	Asked    string `json:"asked"`
	Text     string `json:"text"`
	Default  string `json:"default,omitempty"`
	Cause    string `json:"cause,omitempty"`
	NextStep string `json:"next_step,omitempty"`
	// Items are the questions of a text that asks several, without their numbers (v2.28 SPEC S5).
	Items []string `json:"items,omitempty"`
	// Heading is what it is about: the run, the ticket or the flow. When is Asked as a person says it.
	Heading Heading `json:"heading"`
	When    Ago     `json:"-"`
	// WaitingFlow is the title of the flow that waits for a stopped run.
	WaitingFlow string `json:"waiting_flow,omitempty"`
	// Remove is its Remove button; nil for a question a package or a flow waits on.
	Remove *Removable `json:"-"`
	// AnswerPath is where its box posts: /api/questions/<id>/answer.
	AnswerPath string `json:"answer_path"`
}

// QuestionsPage is the data of /questions and /api/questions: "Waiting on you" (package, ticket, stopped and
// flow questions) and "To review" (defaults), each in the order List gave; Blocking counts the first group, the
// navigation's badge.
type QuestionsPage struct {
	Run      string        `json:"run,omitempty"`  // ?run=
	Kind     string        `json:"kind,omitempty"` // ?kind=
	All      bool          `json:"all,omitempty"`  // ?all=1
	Waiting  []QuestionRow `json:"waiting"`
	Review   []QuestionRow `json:"review"`
	Blocking int           `json:"blocking"`
	// Groups are the rows of Review by run, newest run first; Removed is how many the owner removed.
	Groups  []QuestionGroup `json:"groups"`
	Removed Removed         `json:"removed"`
	// RemoveOld takes the ticket and stopped-run questions asked more than questionOld ago, RemoveAll the
	// defaults; nil when there are none, or nothing can be removed here.
	RemoveOld *Bulk  `json:"-"`
	RemoveAll *Bulk  `json:"-"`
	Available bool   `json:"available"`
	Error     string `json:"error,omitempty"` // why the list could not be read, or that it is not available
}

// QuestionGroup is the defaults of one run.
type QuestionGroup struct {
	Run     string        `json:"run"`
	Heading Heading       `json:"heading"`
	Count   int           `json:"count"`
	Rows    []QuestionRow `json:"-"` // they are in Review
	Open    bool          `json:"-"` // on the page of one run
	Confirm *Bulk         `json:"-"`
	Remove  *Bulk         `json:"-"`
}

// Bulk is a button that does one thing to several questions, with a second click: Action is confirm or hide.
type Bulk struct {
	Action, Label, Sure string
	IDs                 []string
}

// List is the ids for the button's data-ids.
func (b Bulk) List() string {
	j, _ := json.Marshal(b.IDs)
	return string(j)
}

// questionOld is the age past which "Remove old ones" takes a question.
const questionOld = 3 * 24 * time.Hour

func (QuestionsPage) head() (string, string, bool) { return "Questions", "questions", false }

// Empty sentences for the template.
func (QuestionsPage) NoneWaiting() string { return QuestionsNoneWaiting }
func (QuestionsPage) NoneReview() string  { return QuestionsNoneReview }

// inbox is the page's Questions, or nil.
func (s *Server) inbox() Questions {
	q, _ := s.ctl.(Questions)
	return q
}

func (s *Server) questionRow(q core.Question, c *questionContext) QuestionRow {
	r := QuestionRow{ID: q.ID, Kind: string(q.Kind), Blocking: q.Blocking, Project: q.Project, Repo: q.Repo, Run: q.Run,
		Pkg: string(q.Pkg), Issue: q.Issue, IssueURL: q.URL, Asked: fmtTimeIn(q.Asked, s.loc), Text: q.Text,
		Default: q.Default, Cause: q.Cause, NextStep: q.NextStep, AnswerPath: "/api/questions/" + url.PathEscape(q.ID) + "/answer"}
	if q.Run != "" {
		r.RunURL = "/runs/" + url.PathEscape(q.Run)
		if q.Pkg != "" {
			r.PkgURL = r.RunURL + "/" + url.PathEscape(string(q.Pkg))
		}
	}
	if q.Kind == core.QuestionFlow {
		r.Flow, r.Plan, _ = questions.FlowOf(q.ID)
		r.FlowURL = "/flows?flow=" + url.QueryEscape(r.Flow)
		r.PR, r.PRURL = questions.FlowPR(q)
		r.Issue, r.IssueURL = 0, ""
		if !webURL(r.PRURL) {
			r.PRURL = ""
		}
	}
	if !webURL(r.IssueURL) {
		r.IssueURL = ""
	}
	if r.Issue != 0 {
		r.IssueText = "issue #" + strconv.Itoa(r.Issue)
		if t, ok := c.ticket(q.Project, q.Issue); ok && t.Key != "" {
			r.IssueText = t.Key
		}
	}
	r.When, r.Heading = s.ago(q.Asked), c.heading(q, r)
	if q.Kind == core.QuestionPackage || q.Kind == core.QuestionTicket {
		r.Items = severalQuestions(q.Text)
	}
	if q.Kind == core.QuestionStopped {
		r.WaitingFlow = c.waitingFlow(q.Run)
	}
	if hidden.QuestionRule(string(q.Kind)) == nil {
		r.Remove = s.removable(hidden.Question, q.Project, q.ID, "the question about "+r.Heading.Title)
	}
	return r
}

// questionMark is the number before one of several questions.
var questionMark = regexp.MustCompile(`^\s*\d+[.)]\s+`)

// severalQuestions are the questions of a text that asks more than one: one a line, or with numbers one a
// number, the lines between continuing it. nil for a single one.
func severalQuestions(text string) []string {
	var lines []string
	marked := false
	for _, l := range strings.Split(text, "\n") {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
			marked = marked || questionMark.MatchString(l)
		}
	}
	var out []string
	for _, l := range lines {
		if marked && len(out) > 0 && !questionMark.MatchString(l) {
			out[len(out)-1] += "\n" + l
			continue
		}
		out = append(out, strings.TrimSpace(questionMark.ReplaceAllString(l, "")))
	}
	if len(out) < 2 {
		return nil
	}
	return out
}

// webURL reports whether u is a web address a link may point at.
func webURL(u string) bool {
	return strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://")
}

// questionsView lists the open questions the owner did not remove and splits them in the two groups, kept by
// the request's filters.
func (s *Server) questionsView(r *http.Request) QuestionsPage {
	qv := r.URL.Query()
	p := QuestionsPage{Run: strings.TrimSpace(qv.Get("run")), Kind: strings.TrimSpace(qv.Get("kind")),
		Waiting: []QuestionRow{}, Review: []QuestionRow{}, Groups: []QuestionGroup{}}
	p.All, _ = strconv.ParseBool(qv.Get("all"))
	in := s.inbox()
	if in == nil {
		p.Error = QuestionsUnavailable
		return p
	}
	p.Available = true
	list, err := in.ListQuestions(r.Context(), p.All)
	if err != nil {
		p.Error = "the questions cannot be read: " + err.Error()
	}
	c := s.questionContext()
	removed := 0
	var old, defaults []string
	for _, q := range list {
		if (p.Run != "" && q.Run != p.Run) || (p.Kind != "" && string(q.Kind) != p.Kind) {
			continue
		}
		if own, out := c.hidden(q); out {
			if own {
				removed++
			}
			continue
		}
		row := s.questionRow(q, c)
		if q.Kind == core.QuestionDefault {
			p.Review = append(p.Review, row)
			defaults = append(defaults, q.ID)
			continue
		}
		p.Waiting = append(p.Waiting, row)
		if q.Blocking {
			p.Blocking++
		}
		if row.Remove != nil && !q.Asked.IsZero() && s.clk.Now().Sub(q.Asked) > questionOld {
			old = append(old, q.ID)
		}
	}
	p.Groups = c.groups(p.Review, p.Run != "")
	p.Removed = removedOf(hidden.Question, removed)
	p.RemoveOld = s.bulkRemove("Remove old ones", old)
	p.RemoveAll = s.bulkRemove("Remove all", defaults)
	return p
}

// bulkRemove is the button that removes the questions ids; nil without any, or when nothing can be removed.
func (s *Server) bulkRemove(label string, ids []string) *Bulk {
	if s.hidden == nil || len(ids) == 0 {
		return nil
	}
	return &Bulk{Action: "hide", Label: label, IDs: ids, Sure: "Yes, remove " + countWords(len(ids), "question", "questions")}
}

// questionsData is the data of the Questions view: the open questions in their two groups.
func (s *Server) questionsData(r *http.Request) (any, error) {
	return s.questionsView(r), nil
}

// questionsPage answers GET /questions: the view, or with ?part=list only its groups.
func (s *Server) questionsPage(w http.ResponseWriter, r *http.Request) {
	t, err := s.pageTemplate(nil, "templates/questions.html")
	if err != nil {
		http.Error(w, "web: template questions: "+err.Error(), http.StatusInternalServerError)
		return
	}
	p := s.questionsView(r)
	var b strings.Builder
	if r.URL.Query().Get("part") == "list" {
		err = t.ExecuteTemplate(&b, "qgroups", p)
	} else {
		pd := pageData{API: "/api/questions", D: p}
		if r.URL.RawQuery != "" {
			pd.API += "?" + r.URL.RawQuery
		}
		s.frame(&pd)
		pd.Title, pd.Nav, pd.Live = p.head()
		err = t.Execute(&b, pd)
	}
	if err != nil {
		http.Error(w, "web: render questions: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, b.String())
}

// answerBody is the JSON of an answer: the text and the verdict (answer, confirm or overrule; empty is answer).
type answerBody struct {
	Text    string `json:"text"`
	Verdict string `json:"verdict"`
}

// questionAnswer answers POST /api/questions/{id}/answer ({"text": ..., "verdict": ...}), after guardWrite let
// it through. The answer is {"id", "status"}: the sentence of what answering did, or {"error"}: the refusal.
func (s *Server) questionAnswer(w http.ResponseWriter, r *http.Request) {
	in := s.inbox()
	if in == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": QuestionsUnavailable})
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	var b answerBody
	if err := bodyDecoder(w, r, maxAnswer).Decode(&b); err != nil {
		if refuseTooLarge(w, err) {
			return
		}
		failJSON(w, badRequest{"refused: the answer is not a JSON object {\"text\", \"verdict\"}: " + err.Error()})
		return
	}
	switch b.Verdict = strings.TrimSpace(b.Verdict); b.Verdict {
	case "":
		b.Verdict = core.AnswerVerdict
	case core.AnswerVerdict, core.ConfirmVerdict, core.OverruleVerdict:
	default:
		failJSON(w, badRequest{"refused: the verdict " + strconv.Quote(b.Verdict) + " is not answer, confirm or overrule"})
		return
	}
	if _, _, ok := questions.FlowOf(id); ok {
		b.Text, b.Verdict = flowAnswer(b.Text, b.Verdict)
	}
	res, err := in.AnswerQuestion(r.Context(), core.AnswerRequest{ID: id, Text: b.Text, Verdict: b.Verdict, By: core.AnsweredByPage})
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		// what Answer refuses (an unknown or closed id, no text, a ticket no longer in question) is the
		// owner's to read, word for word
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	did := strings.TrimSpace(res.Did)
	if did == "" {
		did = "Answered."
	}
	if res.ID == "" {
		res.ID = id
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": res.ID, "status": did})
}

// flowAnswer is what the page's box sends for a flow question (v2.16 SPEC N3): Skip (overrule) ignores the
// note field, so its text is dropped; Retry with an empty field is confirm, the land again with no note; any
// other text is the note the land goes again with.
func flowAnswer(text, verdict string) (string, string) {
	text = strings.TrimSpace(text)
	switch {
	case verdict == core.OverruleVerdict:
		return "", verdict
	case text == "":
		return "", core.ConfirmVerdict
	}
	return text, verdict
}
