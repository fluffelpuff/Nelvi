package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"nelvi/internal/serviceruntime"
)

const maxServiceHostCallBytes = 1 << 20

type serviceHostCallRequest struct {
	Method string         `json:"method"`
	Params map[string]any `json:"params"`
}

func (s *Server) handleServiceHostCall(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if contentType := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0])); contentType != "application/json" {
		http.Error(w, "application/json required", http.StatusUnsupportedMediaType)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxServiceHostCallBytes)
	var input serviceHostCallRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		status := http.StatusBadRequest
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			status = http.StatusRequestEntityTooLarge
		}
		http.Error(w, "invalid service host-call request", status)
		return
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		http.Error(w, "request must contain exactly one JSON value", http.StatusBadRequest)
		return
	}
	input.Method = strings.TrimSpace(input.Method)
	if input.Method == "" || len(input.Method) > 128 {
		http.Error(w, "valid service method is required", http.StatusBadRequest)
		return
	}
	authorization := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(authorization, "Bearer ") {
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "service bearer token required", http.StatusUnauthorized)
		return
	}
	token := strings.TrimSpace(strings.TrimPrefix(authorization, "Bearer "))
	result, err := s.services.HostCall(r.Context(), token, input.Method, input.Params)
	if err != nil {
		if errors.Is(err, serviceruntime.ErrInvalidServiceToken) {
			http.Error(w, "invalid or inactive service token", http.StatusUnauthorized)
			return
		}
		writeServiceHostJSON(w, http.StatusForbidden, map[string]any{"error": "service host call denied", "message": err.Error()})
		return
	}
	writeServiceHostJSON(w, http.StatusOK, map[string]any{"ok": true, "result": result})
}

func writeServiceHostJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
