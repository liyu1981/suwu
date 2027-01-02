//go:build !windows

package server

import (
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"suwu/pkg/auth"
	"suwu/pkg/xdisplay"

	"github.com/coder/websocket"
)

// handleXDisplayWS handles GET /ws/xdisplay — streams a remote X11 display
// (usually a headless Xorg with dummy driver) to the browser and injects
// the browser's mouse/keyboard events back into the display.
func (s *Server) handleXDisplayWS(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writePlain(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	q := r.URL.Query()
	params := xdisplay.StreamParams{
		Display:     q.Get("display"),
		WindowTitle: q.Get("title"),
	}
	if params.Display == "" {
		params.Display = ":99"
	} else if !strings.HasPrefix(params.Display, ":") {
		params.Display = ":" + params.Display
	}
	// Default: capture the full desktop so composited overlays (popup menus,
	// tooltips) are visible. desktop=0 also uses full desktop; this is the
	// only mode that works correctly with a compositor like picom.
	// Single-window mode (desktop=1) captures the window directly and misses
	// override-redirect overlays like Chromium's burger menu.
	params.Mode = xdisplay.CaptureFullDesktop
	if q.Get("desktop") == "0" {
		params.Mode = xdisplay.CaptureFullDesktop
	}
	if fps, err := strconv.Atoi(q.Get("fps")); err == nil && fps > 0 {
		params.FPS = fps
	}
	if v, err := strconv.Atoi(q.Get("quality")); err == nil && v > 0 {
		params.Quality = v
	}
	if w, err := strconv.Atoi(q.Get("w")); err == nil && w > 0 {
		params.Width = w
	}
	if h, err := strconv.Atoi(q.Get("h")); err == nil && h > 0 {
		params.Height = h
	}

	d := auth.ValidateWebSocketRequest(s.cfg, r.Host, r.Header.Get("Origin"), q.Get("token"))
	if !d.OK {
		writePlain(w, d.Status, d.Reason)
		return
	}
	s.clients.Touch(r.RemoteAddr)

	// Origin and host were already validated; skip the library's own origin
	// check so our auth logic remains authoritative.
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}

	connMu.Lock()
	conns[conn] = struct{}{}
	connMu.Unlock()
	defer func() {
		connMu.Lock()
		delete(conns, conn)
		connMu.Unlock()
	}()
	defer conn.Close(websocket.StatusInternalError, "")

	slog.Debug("graphic stream", "display", params.Display, "title", params.WindowTitle, "fps", params.FPS)
	xdisplay.HandleStream(r.Context(), conn, params)
}
