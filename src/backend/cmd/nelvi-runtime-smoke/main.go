package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"nelvi/internal/buildinfo"
	"nelvi/internal/runtimeprovider"
)

type smokeRuntime struct {
	token      string
	controller runtimeprovider.ControllerClient
	providerID string
	mu         sync.Mutex
	sessions   map[string]runtimeprovider.Session
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	token := strings.TrimSpace(os.Getenv("NELVI_SERVICE_TOKEN"))
	coreURL := env("NELVI_RUNTIME_CORE_URL", "http://nelvi-core:8080")
	providerID := env("NELVI_RUNTIME_PROVIDER_ID", "runtime-smoke-1")
	endpoint := env("NELVI_RUNTIME_PROVIDER_ENDPOINT", "http://nelvi-runtime-smoke:8090")
	kind := strings.ToLower(env("NELVI_RUNTIME_PROVIDER_KIND", "smoke"))
	caps := envList("NELVI_RUNTIME_PROVIDER_CAPABILITIES", []string{"test.session", "test.resize"})
	if token == "" {
		log.Fatal("NELVI_SERVICE_TOKEN is required")
	}

	r := &smokeRuntime{
		token:      token,
		controller: runtimeprovider.ControllerClient{CoreURL: coreURL, Token: token},
		providerID: providerID,
		sessions:   map[string]runtimeprovider.Session{},
	}
	provider := runtimeprovider.Provider{
		ID: providerID, NodeID: env("NELVI_RUNTIME_PROVIDER_NODE_ID", providerID+"-node"),
		Kind: kind, Version: buildinfo.Version, Endpoint: endpoint, Capabilities: caps,
		Priority: envInt("NELVI_RUNTIME_PROVIDER_PRIORITY", 10), MaxSessions: envInt("NELVI_RUNTIME_PROVIDER_MAX_SESSIONS", 4),
		State: runtimeprovider.ProviderOnline, Metadata: map[string]any{"purpose": "rc6.4-deployment-smoke", "nativeLinux": false},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/health/live", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("/health/ready", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ready\n"))
	})
	mux.HandleFunc("/_nelvi/runtime/v1/sessions", r.createSession)
	mux.HandleFunc("/_nelvi/runtime/v1/sessions/", r.sessionAction)

	server := &http.Server{Addr: env("NELVI_RUNTIME_ADDR", ":8090"), Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Printf("runtime smoke server: %v", err)
			stop()
		}
	}()
	go func() {
		if err := r.controller.RunRegistration(ctx, provider, envDuration("NELVI_RUNTIME_HEARTBEAT_INTERVAL", 10*time.Second)); err != nil {
			log.Printf("runtime registration loop: %v", err)
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = server.Shutdown(shutdownCtx)
}

func (r *smokeRuntime) createSession(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !r.authorized(req) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var s runtimeprovider.Session
	if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, 1<<20)).Decode(&s); err != nil {
		http.Error(w, "invalid session", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(s.ID) == "" {
		http.Error(w, "session id is required", http.StatusBadRequest)
		return
	}
	s.State = runtimeprovider.SessionRunning
	r.mu.Lock()
	r.sessions[s.ID] = s
	r.mu.Unlock()
	writeJSON(w, runtimeprovider.ProviderResponse{State: runtimeprovider.SessionRunning, Attachment: map[string]any{"transport": "smoke", "sessionId": s.ID}})
}

func (r *smokeRuntime) sessionAction(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !r.authorized(req) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	prefix := "/_nelvi/runtime/v1/sessions/"
	tail := strings.TrimPrefix(req.URL.Path, prefix)
	parts := strings.Split(strings.Trim(tail, "/"), "/")
	if len(parts) != 2 || parts[1] != "actions" {
		http.NotFound(w, req)
		return
	}
	r.mu.Lock()
	s, ok := r.sessions[parts[0]]
	r.mu.Unlock()
	if !ok {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}
	var in runtimeprovider.ActionRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, 1<<20)).Decode(&in); err != nil {
		http.Error(w, "invalid action", http.StatusBadRequest)
		return
	}
	state := s.State
	switch strings.ToLower(strings.TrimSpace(in.Action)) {
	case "start", "attach", "resize":
		state = runtimeprovider.SessionRunning
	case "suspend":
		state = runtimeprovider.SessionSuspended
	case "terminate":
		state = runtimeprovider.SessionTerminated
	default:
		http.Error(w, "unsupported action", http.StatusBadRequest)
		return
	}
	s.State = state
	r.mu.Lock()
	r.sessions[s.ID] = s
	r.mu.Unlock()
	writeJSON(w, runtimeprovider.ProviderResponse{State: state, Attachment: map[string]any{"transport": "smoke", "sessionId": s.ID}})
}

func (r *smokeRuntime) authorized(req *http.Request) bool {
	auth := strings.TrimSpace(req.Header.Get("Authorization"))
	if !strings.HasPrefix(auth, "NelviService ") {
		return false
	}
	got := strings.TrimSpace(strings.TrimPrefix(auth, "NelviService "))
	if got == "" || len(got) != len(r.token) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(r.token)) == 1
}
func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
func env(k, d string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return d
}
func envInt(k string, d int) int {
	if v, err := strconv.Atoi(strings.TrimSpace(os.Getenv(k))); err == nil && v >= 0 {
		return v
	}
	return d
}
func envDuration(k string, d time.Duration) time.Duration {
	if v, err := time.ParseDuration(strings.TrimSpace(os.Getenv(k))); err == nil && v > 0 {
		return v
	}
	return d
}
func envList(k string, d []string) []string {
	raw := strings.TrimSpace(os.Getenv(k))
	if raw == "" {
		return d
	}
	out := []string{}
	for _, v := range strings.Split(raw, ",") {
		if v = strings.ToLower(strings.TrimSpace(v)); v != "" {
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		return d
	}
	return out
}
