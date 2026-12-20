package pr

import (
	"fmt"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// ForIssue returns req as the pull request of a run that closes issue n (SPEC v2.8 §5 C1): the title ends with
// "(#n)" and the body starts with "Closes #n" and then the summary. With n <= 0 req is returned unchanged.
func ForIssue(req core.PRRequest, n int, summary string) core.PRRequest {
	if n <= 0 {
		return req
	}
	suffix := fmt.Sprintf("(#%d)", n)
	title := strings.TrimSpace(req.Title)
	if !strings.HasSuffix(title, suffix) {
		if title == "" {
			title = suffix
		} else {
			title += " " + suffix
		}
	}
	req.Title = title
	var b strings.Builder
	fmt.Fprintf(&b, "Closes #%d\n\n", n)
	if s := strings.TrimSpace(summary); s != "" {
		b.WriteString(s + "\n\n")
	}
	b.WriteString(req.Body)
	req.Body = b.String()
	return req
}
