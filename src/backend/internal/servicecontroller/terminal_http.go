package servicecontroller

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
)

func (a *httpAPI) terminal(w http.ResponseWriter, r *http.Request) {
	if !a.authorized(w, r) {
		return
	}
	controller, ok := a.controller.(TerminalController)
	if !ok {
		writeError(w, 503, "TERMINAL_UNAVAILABLE", "terminal runtime unavailable")
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/v1/terminals")
	if rest == "/cleanup" && r.Method == http.MethodPost {
		cleaner, ok := a.controller.(interface{ TerminalCleanup(context.Context) error })
		if !ok {
			writeError(w, 503, "TERMINAL_CLEANUP_UNAVAILABLE", "terminal cleanup unavailable")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		if err := cleaner.TerminalCleanup(ctx); err != nil {
			writeError(w, 502, "TERMINAL_CLEANUP_FAILED", err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"cleaned": true})
		return
	}
	if rest == "" || rest == "/" {
		if r.Method != http.MethodPost {
			writeError(w, 405, "METHOD_NOT_ALLOWED", "POST required")
			return
		}
		var request TerminalOpen
		if err := json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&request); err != nil {
			writeError(w, 400, "INVALID_TERMINAL_REQUEST", "invalid dimensions")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
		defer cancel()
		opened, err := controller.TerminalOpen(ctx, request.Cols, request.Rows)
		if err != nil {
			writeError(w, 503, "TERMINAL_OPEN_FAILED", err.Error())
			return
		}
		writeJSON(w, 201, opened)
		return
	}
	segments := strings.Split(strings.TrimPrefix(rest, "/"), "/")
	if len(segments) < 1 || len(segments) > 2 || len(segments[0]) != 32 || !terminalSessionIDValid(segments[0]) {
		writeError(w, 404, "NOT_FOUND", "terminal not found")
		return
	}
	id := segments[0]
	if len(segments) == 1 && r.Method == http.MethodDelete {
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		if err := controller.TerminalClose(ctx, id); err != nil {
			writeError(w, 502, "TERMINAL_CLOSE_FAILED", err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"closed": true})
		return
	}
	if len(segments) == 2 && segments[1] == "write" && r.Method == http.MethodPost {
		var request TerminalFrame
		if err := json.NewDecoder(io.LimitReader(r.Body, 384<<10)).Decode(&request); err != nil {
			writeError(w, 400, "INVALID_TERMINAL_FRAME", "invalid frame")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		if err := controller.TerminalWrite(ctx, id, request); err != nil {
			writeError(w, 502, "TERMINAL_WRITE_FAILED", err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"sent": true})
		return
	}
	if len(segments) == 2 && segments[1] == "events" && r.Method == http.MethodGet {
		events, err := controller.TerminalEvents(r.Context(), id)
		if err != nil {
			writeError(w, 404, "TERMINAL_NOT_FOUND", err.Error())
			return
		}
		if releaser, ok := a.controller.(interface{ TerminalReleaseEvents(string) }); ok {
			defer releaser.TerminalReleaseEvents(id)
		}
		// Connection remains open for the duration of the Bash session, which may
		// exceed the ordinary NService request deadline.
		_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		flusher, ok := w.(http.Flusher)
		if !ok {
			writeError(w, 500, "STREAM_UNAVAILABLE", "streaming unsupported")
			return
		}
		w.WriteHeader(200)
		flusher.Flush()
		encoder := json.NewEncoder(w)
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case item, ok := <-events:
				if !ok {
					return
				}
				if encoder.Encode(item) != nil {
					return
				}
				flusher.Flush()
			case <-ticker.C:
				if encoder.Encode(TerminalFrame{Type: "heartbeat"}) != nil {
					return
				}
				flusher.Flush()
			}
		}
	}
	writeError(w, 404, "NOT_FOUND", "terminal route not found")
}
func terminalSessionIDValid(id string) bool {
	for _, r := range id {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}

var _ = context.Canceled
