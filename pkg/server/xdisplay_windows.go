//go:build windows

package server

import "net/http"

// handleXDisplayWS is the Windows stub for GET /ws/xdisplay. X11 display
// streaming does not exist on Windows — the X display tile is impossible
// there (docs/NATIVE_WINDOWS_SUPPORT_PLAN.md §3.13/§4.3) — so the endpoint
// answers 410 Gone with an honest message instead of opening a dead socket.
// The frontend hides the tile on Windows; this is the server-side guarantee.
func (s *Server) handleXDisplayWS(w http.ResponseWriter, r *http.Request) {
	writePlain(w, http.StatusGone, "X display streaming is not available on Windows")
}
