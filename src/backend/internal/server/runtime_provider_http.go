package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"nelvi/internal/cluster"
	"nelvi/internal/runtimeprovider"
)

func (s *Server) handleRuntimeProviderRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.requireServiceAuth(w, r) {
		return
	}
	var p runtimeprovider.Provider
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&p); err != nil {
		http.Error(w, "invalid provider payload", http.StatusBadRequest)
		return
	}
	if runtimeprovider.HasCapabilities(p, []string{installedNativeCapability}) && (!s.installedProviderEnabled(p) || p.Kind != "native-linux" || p.Metadata["developmentFixture"] == true || !runtimeprovider.HasCapabilities(p, installedNativeCapabilities())) {
		http.Error(w, "installed native provider not enabled or incompatible", http.StatusForbidden)
		return
	}
	p.LastSeenAt = time.Now().UTC()
	if err := validateRuntimeEndpoint(p.Endpoint); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	stored, err := s.runtime.RegisterProvider(r.Context(), p)
	s.observeDependency("runtimeRegistry", err)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.heartbeatRuntimeClusterNode(r.Context(), stored); err != nil {
		_ = s.runtime.RemoveProvider(r.Context(), stored.ID)
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	s.broadcastRuntimeProviderUpdated(r.Context(), stored)
	writeRuntimeJSON(w, http.StatusOK, stored)
}

func (s *Server) handleRuntimeProviderHeartbeat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.requireServiceAuth(w, r) {
		return
	}
	var input struct {
		ProviderID string `json:"providerId"`
		State      string `json:"state,omitempty"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&input); err != nil {
		http.Error(w, "invalid heartbeat payload", http.StatusBadRequest)
		return
	}
	p, err := s.runtime.HeartbeatProvider(r.Context(), input.ProviderID, input.State)
	s.observeDependency("runtimeRegistry", err)
	if err != nil {
		if errors.Is(err, runtimeprovider.ErrNotFound) {
			http.Error(w, "runtime provider not found", http.StatusNotFound)
		} else {
			http.Error(w, err.Error(), http.StatusBadRequest)
		}
		return
	}
	if err := s.heartbeatRuntimeClusterNode(r.Context(), p); err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	s.broadcastRuntimeProviderUpdated(r.Context(), p)
	writeRuntimeJSON(w, http.StatusOK, p)
}

func (s *Server) handleRuntimeProviderUnregister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodDelete {
		w.Header().Set("Allow", "POST, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.requireServiceAuth(w, r) {
		return
	}
	var input struct {
		ProviderID string `json:"providerId"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&input); err != nil {
		http.Error(w, "invalid unregister payload", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(input.ProviderID) == "" {
		http.Error(w, "providerId is required", http.StatusBadRequest)
		return
	}
	provider, providerErr := s.runtime.GetProvider(r.Context(), input.ProviderID)
	s.observeDependency("runtimeRegistry", providerErr)
	s.failRuntimeSessionsForProvider(r.Context(), input.ProviderID, "runtime provider unregistered")
	if err := s.runtime.RemoveProvider(r.Context(), input.ProviderID); err != nil {
		s.observeDependency("runtimeRegistry", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	} else {
		s.observeDependency("runtimeRegistry", nil)
	}
	if provider.NodeID != "" {
		_ = s.cluster.Remove(r.Context(), provider.NodeID)
	}
	s.broadcast("nelvi.runtime.provider.removed", map[string]any{"provider": map[string]any{"id": input.ProviderID}})
	writeRuntimeJSON(w, http.StatusOK, map[string]any{"removed": true, "providerId": input.ProviderID})
}

func (s *Server) handleRuntimeSessionReport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.requireServiceAuth(w, r) {
		return
	}
	var input struct {
		ProviderID string         `json:"providerId"`
		SessionID  string         `json:"sessionId"`
		State      string         `json:"state"`
		Attachment map[string]any `json:"attachment,omitempty"`
		Error      string         `json:"error,omitempty"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&input); err != nil {
		http.Error(w, "invalid session report", http.StatusBadRequest)
		return
	}
	if !runtimeprovider.ValidSessionState(strings.ToLower(strings.TrimSpace(input.State))) {
		http.Error(w, "invalid runtime session state", http.StatusBadRequest)
		return
	}
	session, err := s.runtime.GetSession(r.Context(), input.SessionID)
	s.observeDependency("runtimeRegistry", err)
	if err != nil {
		http.Error(w, "runtime session not found", http.StatusNotFound)
		return
	}
	if session.ProviderID != strings.TrimSpace(input.ProviderID) {
		http.Error(w, "provider does not own runtime session", http.StatusForbidden)
		return
	}
	if session.Native != nil {
		http.Error(w, "installed native state is committed by Core lifecycle", http.StatusConflict)
		return
	}
	session.State = strings.ToLower(strings.TrimSpace(input.State))
	session.Attachment = input.Attachment
	session.LastError = strings.TrimSpace(input.Error)
	session, err = s.runtime.UpdateSession(r.Context(), session)
	s.observeDependency("runtimeRegistry", err)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.broadcastRuntimeSessionUpdated(session)
	if provider, providerErr := s.runtime.GetProvider(r.Context(), session.ProviderID); providerErr == nil {
		s.broadcastRuntimeProviderUpdated(r.Context(), provider)
	}
	writeRuntimeJSON(w, http.StatusOK, session)
}

func (s *Server) requireServiceAuth(w http.ResponseWriter, r *http.Request) bool {
	if strings.TrimSpace(s.cfg.ServiceToken) == "" {
		http.Error(w, "service authentication is not configured", http.StatusServiceUnavailable)
		return false
	}
	if !s.serviceAuthorized(r) {
		w.Header().Set("WWW-Authenticate", `NelviService realm="nelvi-internal"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return false
	}
	return true
}

func (s *Server) heartbeatRuntimeClusterNode(ctx context.Context, p runtimeprovider.Provider) error {
	kind := cluster.NodeAppRuntime
	if p.Kind == "ssh" {
		kind = cluster.NodeSSHRuntime
	}
	started := time.Now().UTC()
	if nodes, err := s.cluster.List(ctx, time.Time{}); err == nil {
		for _, node := range nodes {
			if node.ID == p.NodeID {
				started = node.StartedAt
				break
			}
		}
	}
	capabilities := append([]string{"runtime-provider"}, p.Capabilities...)
	metadata := map[string]any{"providerId": p.ID, "providerKind": p.Kind, "runtimeEndpoint": p.Endpoint}
	err := s.cluster.Heartbeat(ctx, cluster.Node{ID: p.NodeID, Kind: kind, Version: p.Version, Address: p.Endpoint, StartedAt: started, LastSeenAt: time.Now().UTC(), Capabilities: capabilities, Metadata: metadata})
	s.observeDependency("cluster", err)
	return err
}

func validateRuntimeEndpoint(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return errors.New("runtime provider endpoint must be an absolute URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("runtime provider endpoint must use http or https")
	}
	return nil
}

func writeRuntimeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

// Internal read-only decision, using the existing shared service authority.
// This does not grant an egress lease or enable the installed provider.
func (s *Server) handleNativeEgressAuthorization(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.requireServiceAuth(w, r) {
		return
	}
	var expected runtimeprovider.Session
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	d.DisallowUnknownFields()
	if d.Decode(&expected) != nil || d.Decode(new(any)) != io.EOF || !runtimeprovider.ValidNativeStreamID(expected.ID) {
		http.Error(w, "invalid native egress binding", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if s.nativeEgressAuthorized(ctx, expected) != nil || ctx.Err() != nil {
		http.Error(w, "native egress authorization denied", http.StatusForbidden)
		return
	}
	writeRuntimeJSON(w, http.StatusOK, map[string]bool{"authorized": true})
}
