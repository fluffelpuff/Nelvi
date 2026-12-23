package server

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
)

// The service-authenticated endpoint returns the signed program of a guest app.
// It carries no Core grants, credentials or private resources: a guest program
// runs in the sandbox of the browser VM without any Core method.
func (s *Server) handleComposeGuestView(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.serviceAuthorized(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if r.ContentLength > 4096 {
		http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
		return
	}
	var input struct {
		Host string `json:"host"`
		Path string `json:"path"`
		Slot string `json:"slot"`
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 4097))
	if err != nil || len(body) > 4096 {
		http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
		return
	}
	decoder := json.NewDecoder(strings.NewReader(string(body)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	if len(input.Host) > 253 || len(input.Path) > 1024 || len(input.Slot) > 128 {
		http.NotFound(w, r)
		return
	}
	appID, allowed, readErr := s.eligiblePublishedComposeGuestApp(r.Context(), input.Host, input.Path, input.Slot)
	if readErr != nil {
		http.Error(w, "state unavailable", http.StatusServiceUnavailable)
		return
	}
	if !allowed {
		http.NotFound(w, r)
		return
	}
	view, ok := s.composeInitialView(appID, true)
	if !ok {
		http.NotFound(w, r)
		return
	}
	view["mode"] = "guest"
	view["expiresAt"] = time.Now().UTC().Add(2 * time.Minute).Format(time.RFC3339Nano)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(view)
}
