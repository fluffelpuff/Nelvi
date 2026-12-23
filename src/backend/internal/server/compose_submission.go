package server

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

func (s *Server) handleComposeSubmission(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", 405)
		return
	}
	if !s.serviceAuthorized(r) {
		http.Error(w, "unauthorized", 401)
		return
	}
	if r.ContentLength > 16*1024 {
		http.Error(w, "too large", 413)
		return
	}
	raw, e := io.ReadAll(io.LimitReader(r.Body, 16*1024+1))
	if e != nil || len(raw) > 16*1024 {
		http.Error(w, "too large", 413)
		return
	}
	var input struct {
		Host   string            `json:"host"`
		Path   string            `json:"path"`
		Slot   string            `json:"slot"`
		Values map[string]string `json:"values"`
	}
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.DisallowUnknownFields()
	if d.Decode(&input) != nil || d.Decode(new(any)) != io.EOF || input.Values == nil {
		http.Error(w, "invalid", 400)
		return
	}
	if e = s.store.SubmitPublishedComposeForm(r.Context(), input.Host, input.Path, input.Slot, input.Values); e != nil {
		if writePersistenceFailure(w, e) {
			return
		}
		http.Error(w, "not accepted", 404)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write([]byte(`{"ok":true}`))
}
