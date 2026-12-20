package notify

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
)

// QuestionTitle is the desktop notification's title for a question (v2.12 SPEC Q8).
const QuestionTitle = "wavego: a question"

// QuestionLimit is how many characters of the question's text WAVEGO_QUESTION carries at most.
const QuestionLimit = 1000

// questionRunner runs notify-send and the owner's command for Question; tests replace it.
var questionRunner core.Runner = core.ExecRunner{}

// Question notifies the owner of a question through the channels of [notify] (v2.12 SPEC Q8); pageURL is the
// page's address, for WAVEGO_URL. With notify.questions false it sends nothing. A channel that is skipped (no
// notify-send, no session bus) is no error; one that failed is, for the caller to log: it never stops anything.
func Question(cfg config.Config, q core.Question, pageURL string) error {
	if !cfg.Notify.Questions {
		return nil
	}
	ctx := context.Background()
	var res []Result
	if cfg.Notify.Desktop {
		res = append(res, desktopText(ctx, questionRunner, QuestionTitle, QuestionText(q)))
	}
	if strings.TrimSpace(cfg.Notify.Command) != "" {
		res = append(res, run(ctx, questionRunner, Result{Kind: "command"}, append(QuestionEnv(q, pageURL), "sh", "-c", cfg.Notify.Command)))
	}
	var errs []error
	for _, r := range res {
		if !r.OK && !strings.HasPrefix(r.Detail, "skipped") {
			errs = append(errs, errors.New("notify "+q.ID+": "+r.Kind+": "+r.Detail))
		}
	}
	return errors.Join(errs...)
}

// QuestionText is the desktop notification's text: "<project> <run or #issue>: <first question line>".
func QuestionText(q core.Question) string {
	where := q.Run
	if q.Kind == core.QuestionTicket || (where == "" && q.Issue > 0) {
		where = "#" + strconv.Itoa(q.Issue)
	}
	var head []string
	for _, s := range []string{q.Project, where} {
		if s != "" {
			head = append(head, s)
		}
	}
	return strings.Join(head, " ") + ": " + firstTextLine(q.Text)
}

// QuestionEnv is the owner's command's environment for a question: WAVEGO_STATUS=question, the question's id,
// its text cut to QuestionLimit characters, its address on the page, and the run and the project.
func QuestionEnv(q core.Question, pageURL string) []string {
	url := ""
	if pageURL != "" {
		url = strings.TrimRight(pageURL, "/") + "/questions#" + q.ID
	}
	return []string{
		"WAVEGO_STATUS=question",
		"WAVEGO_QUESTION_ID=" + q.ID,
		"WAVEGO_QUESTION=" + cut(q.Text, QuestionLimit),
		"WAVEGO_URL=" + url,
		"WAVEGO_RUN_ID=" + q.Run,
		"WAVEGO_PROJECT=" + q.Project,
	}
}

// firstTextLine is the first line of s that is not blank, trimmed.
func firstTextLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return ""
}

// cut keeps the first n characters of s.
func cut(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
