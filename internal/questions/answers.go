package questions

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// AnswersFile is the log of every answer to a run's questions, in the run folder (v2.12 SPEC Q4).
const AnswersFile = "answers.jsonl"

// Record is one line of answers.jsonl, or of a ticket's own answers file: who answered which question, when,
// how and with what.
type Record struct {
	Time     time.Time `json:"time"`
	ID       string    `json:"id"`
	Kind     string    `json:"kind"`
	Run      string    `json:"run,omitempty"`
	Pkg      string    `json:"pkg,omitempty"`
	Issue    int       `json:"issue,omitempty"`
	By       string    `json:"by"`
	Verdict  string    `json:"verdict"`
	Text     string    `json:"text,omitempty"`
	Question string    `json:"question,omitempty"` // the question, or the default item, it answers
	Asked    time.Time `json:"asked"`
}

// ReadAnswers reads the answers.jsonl of a run folder, oldest first; none when there is no file. A line that
// is not a record (a write cut short) is skipped.
func ReadAnswers(runDir string) ([]Record, error) {
	return readRecords(filepath.Join(runDir, AnswersFile))
}

func readRecords(path string) ([]Record, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("questions: read %s: %w", path, err)
	}
	defer f.Close()
	var out []Record
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() {
		var r Record
		if json.Unmarshal(sc.Bytes(), &r) == nil && r.ID != "" {
			out = append(out, r)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("questions: read %s: %w", path, err)
	}
	return out, nil
}

// appendRecord adds one line to path, creating the file and its folder, synced.
func appendRecord(path string, r Record) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("questions: record the answer: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("questions: record the answer: %w", err)
	}
	_, err = f.Write(append(b, '\n'))
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("questions: record the answer in %s: %w", path, err)
	}
	return nil
}

// lastByID keeps the latest record of each question.
func lastByID(recs []Record) map[string]Record {
	m := map[string]Record{}
	for _, r := range recs {
		if old, ok := m[r.ID]; !ok || !r.Time.Before(old.Time) {
			m[r.ID] = r
		}
	}
	return m
}

// answeredSince reports whether the question was answered at or after it was asked.
func answeredSince(last map[string]Record, id string, asked time.Time) bool {
	r, ok := last[id]
	return ok && !r.Time.Before(asked)
}

// ticketAnswersPath is a ticket's own answers file, beside its record in the tickets store:
// <home>/projects/<project>/tickets/<n>.answers.jsonl (the store's List reads only <n>.json).
func ticketAnswersPath(home, project string, n int) string {
	return filepath.Join(home, "projects", project, "tickets", strconv.Itoa(n)+".answers.jsonl")
}

// AnswerPath is where a package's pending answer waits for the supervisor: <run>/answers/<pkg>.md (SPEC Q3).
func AnswerPath(runDir, pkg string) string {
	return filepath.Join(runDir, "answers", pkg+".md")
}

// writeAtomic writes b to path through a temporary file in the same folder, synced and renamed.
func writeAtomic(path string, b []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".answer-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}
