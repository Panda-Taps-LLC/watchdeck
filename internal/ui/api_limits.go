package ui

import (
	"net/http"

	"github.com/Panda-Taps-LLC/watchdeck/internal/planlimits"
)

// limitsJSON is GET /api/limits: each provider's newest plan limits, as its
// own tool reported them (planlimits.Current). Limits is never null; it is
// empty when nothing was reported.
type limitsJSON struct {
	Limits []planlimits.Limits `json:"limits"`
}

func (s *Server) limitsRoutes() []route {
	return []route{{"GET /api/limits", http.HandlerFunc(s.handleLimits)}}
}

func (s *Server) handleLimits(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, limitsJSON{Limits: planlimits.Current(s.opts.Paths.StateDir, s.opts.Now())})
}
