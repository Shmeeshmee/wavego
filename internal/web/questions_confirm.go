package web

import "net/http"

// questionsConfirm is POST /api/questions/confirm {"ids":[...]}: it confirms several defaults at once and says
// how many worked and what was refused (v2.28 SPEC S5). Package 1.3 fills it.
func (s *Server) questionsConfirm(w http.ResponseWriter, _ *http.Request) { notYet(w) }
