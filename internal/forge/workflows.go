package forge

// WorkflowRun is one GitHub Actions run of a workflow file, as a deploy follows it (v2.18 D2). Package 1.1 of
// v2.18 adds the gh calls that read and start them in this file.
type WorkflowRun struct {
	ID                               int64
	HeadSHA, Status, Conclusion, URL string // status: queued|in_progress|completed; conclusion: success|failure|cancelled|skipped|...
	Blocked                          bool   // never started for an account reason
	BlockedReason                    string
}
