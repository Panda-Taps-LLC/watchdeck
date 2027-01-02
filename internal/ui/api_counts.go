package ui

import (
	"net/http"

	"github.com/Panda-Taps-LLC/watchdeck/internal/rulebook"
)

// GET /api/counts: the two numbers a program outside the page shows, such
// as the macOS menu bar app (desktop/macos). Needs is the number beside
// Home's "Needs you" heading (GET /api/needs count, user scope); Live is
// GET /api/status live. Numbers only: no item, project or path, and no
// nonce is minted, so polling this does not use up the page's.
type countsJSON struct {
	Needs int `json:"needs"`
	Live  int `json:"live"`
}

func (s *Server) handleCounts(w http.ResponseWriter, r *http.Request) {
	items, err := s.inboxItems(rulebook.Input{Paths: s.opts.Paths})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, countsJSON{Needs: len(items), Live: liveCount(s.opts.Paths)})
}
