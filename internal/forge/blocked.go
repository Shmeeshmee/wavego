package forge

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// BlockedPhrases are the account reasons, as the forge words them in the annotation of a check that never
// started, that make the check blocked (v1.8 SPEC §4). Matching ignores case. This is the one list: a reason
// it does not name leaves the check a plain failure.
var BlockedPhrases = []string{
	"recent account payments have failed",
	"payments have failed",
	"payment failed",
	"spending limit",
	"billing",
	"included minutes",
	"minutes quota",
	"out of minutes",
	"run out of minutes",
	"actions minutes",
	"account is locked",
	"account has been locked",
	"actions is disabled",
	"actions has been disabled",
	"actions are disabled",
	"runners are disabled",
	"runners have been disabled",
}

// maxReason is the most characters of a blocked check's reason kept.
const maxReason = 200

// jobLink finds the job id in an Actions check's link: .../actions/runs/<run>/job/<job>. For GitHub Actions
// the job id is also the check run id.
var jobLink = regexp.MustCompile(`/actions/runs/\d+/job/(\d+)`)

// blockedPhrase returns the recognised phrase in msg, or "".
func blockedPhrase(msg string) string {
	m := strings.ToLower(msg)
	for _, p := range BlockedPhrases {
		if strings.Contains(m, p) {
			return p
		}
	}
	return ""
}

// cutReason trims the forge's words to at most maxReason characters, ending in "…" when cut.
func cutReason(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= maxReason {
		return s
	}
	r := []rune(s)
	return strings.TrimRight(string(r[:maxReason-1]), " ") + "…"
}

type ghAnnotation struct {
	Message string `json:"message"`
	Title   string `json:"title"`
}

type ghJob struct {
	Steps []struct {
		Status     string `json:"status"`
		Conclusion string `json:"conclusion"`
	} `json:"steps"`
}

// markBlocked sets Blocked and BlockedReason on a failed Actions check that never ran a step and whose
// annotation gives a recognised account reason. It reads the check's annotations once and, only when one
// names such a reason, the job's steps. A check whose annotations or job cannot be read stays a plain
// failure: a check is never called blocked on a guess (M4).
func (g *gh) markBlocked(c *core.Check, link string) {
	if c.State != core.CheckFail {
		return
	}
	m := jobLink.FindStringSubmatch(link)
	if m == nil {
		return
	}
	out, err := g.run("api", "repos/{owner}/{repo}/check-runs/"+m[1]+"/annotations")
	if err != nil || strings.TrimSpace(out) == "" {
		return
	}
	var as []ghAnnotation
	if decode(out, &as, "api annotations") != nil {
		return
	}
	reason := ""
	for _, a := range as {
		for _, s := range []string{a.Message, a.Title} {
			if blockedPhrase(s) != "" {
				reason = s
				break
			}
		}
		if reason != "" {
			break
		}
	}
	if reason == "" {
		return
	}
	out, err = g.run("api", "repos/{owner}/{repo}/actions/jobs/"+m[1])
	if err != nil {
		return
	}
	var j ghJob
	if decode(out, &j, "api jobs") != nil {
		return
	}
	for _, s := range j.Steps {
		if s.Status != "queued" && s.Status != "pending" && s.Status != "waiting" && s.Conclusion != "skipped" {
			return // a step ran: this is a failure, whatever the annotation says
		}
	}
	c.Blocked, c.BlockedReason = true, cutReason(reason)
}
