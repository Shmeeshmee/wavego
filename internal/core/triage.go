package core

// TriageStartedData is the data of triage.started: the triage session of a run that just ended began
// (v2.0 SPEC §4).
type TriageStartedData struct {
	Session string `json:"session"`
}

// TriageFinishedData is the data of triage.finished: what the triage session wrote in <run>/triage.md.
// Finished false: the session failed or wrote nothing, and the other fields are empty.
type TriageFinishedData struct {
	Kind       string  `json:"kind"`       // plan error | code error | flaky test | environment | memory | rate limit | unknown
	Next       string  `json:"next"`       // the next step, in a few words
	Confidence string  `json:"confidence"` // high | medium | low
	Finished   bool    `json:"finished"`
	CostUSD    float64 `json:"cost_usd"`
}

// TriageState is the triage of the run's last end, folded from triage.started and triage.finished.
type TriageState struct {
	Session                string
	Done                   bool // triage.finished was written
	Finished               bool // the session wrote a diagnosis
	Kind, Next, Confidence string
	CostUSD                float64
}

// TriageFile is the triage session's diagnosis in the run folder.
const TriageFile = "triage.md"
