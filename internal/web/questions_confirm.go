package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// maxConfirm is the most defaults one request confirms.
const maxConfirm = 500

// confirmRefused is a default that was not confirmed, and why.
type confirmRefused struct {
	ID    string `json:"id"`
	Error string `json:"error"`
}

// questionsConfirm is POST /api/questions/confirm {"ids":[...]}: it confirms several defaults at once, each as
// its own Confirm button does, and says how many worked and what was refused (v2.28 SPEC S5). Only defaults: to
// confirm a flow's question lands a plan again, which is for its own button. The answer is {"done": [ids],
// "refused": [{"id", "error"}], "status"}; 400 only for a body that does not read.
func (s *Server) questionsConfirm(w http.ResponseWriter, r *http.Request) {
	in := s.inbox()
	if in == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": QuestionsUnavailable})
		return
	}
	var b struct {
		IDs []string `json:"ids"`
	}
	if err := bodyDecoder(w, r, maxAnswer).Decode(&b); err != nil {
		if refuseTooLarge(w, err) {
			return
		}
		failJSON(w, badRequest{`refused: the request is not a JSON object {"ids": [...]}: ` + err.Error()})
		return
	}
	if len(b.IDs) == 0 || len(b.IDs) > maxConfirm {
		failJSON(w, badRequest{"refused: give 1 to " + strconv.Itoa(maxConfirm) + " ids"})
		return
	}
	done, refused := []string{}, []confirmRefused{}
	seen := map[string]bool{}
	for _, id := range b.IDs {
		id = strings.TrimSpace(id)
		if seen[id] {
			continue
		}
		seen[id] = true
		if !strings.HasPrefix(id, "d:") {
			refused = append(refused, confirmRefused{id, "only a default is confirmed here; answer this question itself"})
			continue
		}
		if _, err := in.AnswerQuestion(r.Context(), core.AnswerRequest{ID: id, Verdict: core.ConfirmVerdict, By: core.AnsweredByPage}); err != nil {
			if errors.Is(err, context.Canceled) {
				return
			}
			refused = append(refused, confirmRefused{id, err.Error()})
			continue
		}
		done = append(done, id)
	}
	status := "Confirmed " + countWords(len(done), "default", "defaults") + "."
	if len(refused) > 0 {
		status += " " + strconv.Itoa(len(refused)) + " refused: " + refused[0].Error
	}
	writeJSON(w, http.StatusOK, map[string]any{"done": done, "refused": refused, "status": status})
}
