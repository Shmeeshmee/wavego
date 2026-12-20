package core

import "time"

// QuestionKind is the kind of an open question to the owner (v2.12 SPEC Q1).
type QuestionKind string

// The kinds of question.
const (
	QuestionPackage QuestionKind = "package" // a package session ended with STATUS: question; blocking
	QuestionTicket  QuestionKind = "ticket"  // a ticket in state question; blocking
	QuestionDefault QuestionKind = "default" // an item under QUESTIONS FOR A PERSON of a report; not blocking
	QuestionStopped QuestionKind = "stopped" // a plan run that ended stopped or interrupted; blocking
	QuestionFlow    QuestionKind = "flow"    // a flow plan stuck after its land; blocking (v2.14 SPEC F4)
)

// Question is one open question of the inbox (v2.12 SPEC Q4).
type Question struct {
	ID       string       `json:"id"`
	Kind     QuestionKind `json:"kind"`
	Blocking bool         `json:"blocking"`
	Project  string       `json:"project"`
	Repo     string       `json:"repo"`
	Run      string       `json:"run,omitempty"`
	Pkg      PackageID    `json:"pkg,omitempty"`
	Issue    int          `json:"issue,omitempty"`
	URL      string       `json:"url,omitempty"` // the issue's
	Text     string       `json:"text"`
	Default  string       `json:"default,omitempty"`
	Cause    string       `json:"cause,omitempty"`     // stopped: triage's cause
	NextStep string       `json:"next_step,omitempty"` // stopped: triage's next step
	Asked    time.Time    `json:"asked"`
}

// AnswerRequest answers one question. Verdict is answer | confirm | overrule; By is page | chat | cli.
type AnswerRequest struct{ ID, Text, Verdict, By string }

// AnswerResult says what answering a question did.
type AnswerResult struct{ ID, Did string }

// The verdicts of an AnswerRequest.
const (
	AnswerVerdict   = "answer"
	ConfirmVerdict  = "confirm"
	OverruleVerdict = "overrule"
)

// Who answered a question (AnswerRequest.By, PkgAnsweredData.By).
const (
	AnsweredByPage = "page"
	AnsweredByChat = "chat"
	AnsweredByCLI  = "cli"
)

// PkgQuestionData is the data of pkg.question: a package session ended with STATUS: question (Q2).
type PkgQuestionData struct {
	Questions []string `json:"questions"`
	Default   string   `json:"default"`
	Session   string   `json:"session"`
}

// PkgAnsweredData is the data of pkg.answered: the supervisor picked up the owner's answer (Q3).
type PkgAnsweredData struct {
	Text string `json:"text"`
	By   string `json:"by"`
}
