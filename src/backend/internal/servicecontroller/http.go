package servicecontroller

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"nelvi/internal/buildinfo"
	"nelvi/internal/nar"
)

const maxDeployBody = nar.MaxArtifactBytes

type HTTPConfig struct {
	Token string
}

type httpAPI struct {
	controller Controller
	token      []byte
}

func NewHTTPHandler(controller Controller, cfg HTTPConfig) (http.Handler, error) {
	if controller == nil {
		return nil, errors.New("service controller is required")
	}
	if len(strings.TrimSpace(cfg.Token)) < 32 {
		return nil, errors.New("service controller token must contain at least 32 characters")
	}
	api := &httpAPI{controller: controller, token: []byte(strings.TrimSpace(cfg.Token))}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", api.health)
	mux.HandleFunc("GET /readyz", api.ready)
	mux.HandleFunc("GET /native-readyz", api.nativeReady)
	mux.HandleFunc("/v1/services", api.services)
	mux.HandleFunc("GET /v1/service-changes", api.changes)
	mux.HandleFunc("/v1/terminals", api.terminal)
	mux.HandleFunc("/v1/terminals/", api.terminal)
	mux.HandleFunc("POST /v1/native-runtime/update", api.nativeUpdate)
	mux.HandleFunc("POST "+nativeAPKMigrationPath, api.nativeAPKMigrate)
	mux.HandleFunc("POST /v1/native-images/prepare", api.prepareNativeImage)
	mux.HandleFunc("POST "+nativeAPKPreparePath, api.prepareNativeAPK)
	mux.HandleFunc("POST "+nativeAPKDiagnosticsPath, api.nativeAPKDiagnostics)
	mux.HandleFunc("POST /v1/native-images/container-references", api.nativeImageContainerReferences)
	mux.HandleFunc("POST /v1/native-images/reconcile-references", api.reconcileNativeImageReferences)
	mux.HandleFunc("POST /v1/native-images/retain", api.retainNativeImageClaims)
	mux.HandleFunc("/v1/native-fixture", api.nativeFixture)
	mux.HandleFunc("/v1/native-fixture/", api.nativeFixture)
	mux.HandleFunc("POST /v1/services/deploy", api.deploy)
	mux.HandleFunc("/v1/services/", api.service)
	return securityHeaders(mux), nil
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

func (a *httpAPI) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "component": "service-controller", "networkPolicy": "core-only-default", "optionalCapabilityPeer": "existing-file-service-only-when-declared", "networkIsolation": "per-service-internal-network"})
}

type runtimeReadinessChecker interface {
	RuntimeReadiness(context.Context) (RuntimeReadiness, error)
}

func (a *httpAPI) ready(w http.ResponseWriter, r *http.Request) {
	checker, ok := a.controller.(runtimeReadinessChecker)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "RUNTIME_READINESS_UNAVAILABLE", "Docker runtime readiness is unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	status, err := checker.RuntimeReadiness(ctx)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "DOCKER_RUNTIME_NOT_READY", "configured NService Docker runtime is not ready")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ready", "component": "service-controller", "version": buildinfo.Version,
		"engineVersion":            status.EngineVersion,
		"runtimeIsolationVerified": status.Isolated,
	})
}

func (a *httpAPI) services(w http.ResponseWriter, r *http.Request) {
	if !a.authorized(w, r) {
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}
	items, err := a.controller.List(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, "DOCKER_UNAVAILABLE", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"services": items})
}

// changeWait bounds one long poll well below the server's write timeout.
const changeWait = 4 * time.Minute

func (a *httpAPI) changes(w http.ResponseWriter, r *http.Request) {
	if !a.authorized(w, r) {
		return
	}
	watcher, ok := a.controller.(ChangeController)
	if !ok {
		writeError(w, http.StatusNotImplemented, "CHANGES_UNAVAILABLE", "controller does not report changes")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), changeWait)
	defer cancel()
	notice, err := watcher.WaitForChange(ctx, r.URL.Query().Get("cursor"))
	if err != nil {
		writeError(w, http.StatusBadGateway, "DOCKER_UNAVAILABLE", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, notice)
}

func (a *httpAPI) deploy(w http.ResponseWriter, r *http.Request) {
	if !a.authorized(w, r) {
		return
	}
	if contentType := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0])); contentType != "application/vnd.nelvi.nservice" && contentType != "application/octet-stream" {
		writeError(w, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", "upload a raw .nservice artifact")
		return
	}
	serviceToken := strings.TrimSpace(r.Header.Get("X-Nelvi-Service-Token"))
	if len(serviceToken) < 32 || strings.ContainsAny(serviceToken, "\r\n\x00") {
		writeError(w, http.StatusBadRequest, "SERVICE_TOKEN_REQUIRED", "a per-instance service token of at least 32 characters is required")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxDeployBody)
	artifact, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, "ARTIFACT_TOO_LARGE", "service artifact exceeds the NAR size limit")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Minute)
	defer cancel()
	deploymentContext := DeploymentContext{
		InstanceID:     strings.TrimSpace(r.Header.Get("X-Nelvi-Service-Instance-ID")),
		OrganizationID: strings.TrimSpace(r.Header.Get("X-Nelvi-Organization-ID")),
		UserID:         strings.TrimSpace(r.Header.Get("X-Nelvi-User-ID")),
		ServiceToken:   strings.TrimSpace(r.Header.Get("X-Nelvi-Service-Token")),
		StartNow:       strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Nelvi-Service-Start-Now")), "true"),
		SystemImage: SystemImageBinding{
			Reference:      strings.TrimSpace(r.Header.Get("X-Nelvi-System-Image")),
			ArtifactSHA256: strings.TrimSpace(r.Header.Get("X-Nelvi-System-Artifact")),
			DataPath:       strings.TrimSpace(r.Header.Get("X-Nelvi-System-Data-Path")),
		},
	}
	deployment, err := a.controller.Deploy(ctx, artifact, deploymentContext)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "DEPLOY_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, deployment)
}

func (a *httpAPI) service(w http.ResponseWriter, r *http.Request) {
	if !a.authorized(w, r) {
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/v1/services/")
	if path == "deploy" {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "route not found")
		return
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) == 0 || len(parts) > 2 || !nar.ValidIdentifier(parts[0]) {
		writeError(w, http.StatusBadRequest, "INVALID_SERVICE_ID", "invalid service id")
		return
	}
	id, err := url.PathUnescape(parts[0])
	if err != nil || !nar.ValidIdentifier(id) {
		writeError(w, http.StatusBadRequest, "INVALID_SERVICE_ID", "invalid service id")
		return
	}
	if len(parts) == 1 {
		switch r.Method {
		case http.MethodGet:
			item, getErr := a.controller.Get(r.Context(), id, strings.TrimSpace(r.URL.Query().Get("instanceId")))
			if getErr != nil {
				writeError(w, http.StatusNotFound, "SERVICE_NOT_FOUND", getErr.Error())
				return
			}
			writeJSON(w, http.StatusOK, item)
		case http.MethodDelete:
			if err := a.controller.Action(r.Context(), id, strings.TrimSpace(r.URL.Query().Get("instanceId")), "stop"); err != nil {
				writeError(w, http.StatusBadGateway, "SERVICE_STOP_FAILED", err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"id": id, "state": "stopped"})
		default:
			w.Header().Set("Allow", "GET, DELETE")
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		}
		return
	}
	if r.Method == http.MethodGet && parts[1] == "inspect" {
		inspector, ok := a.controller.(DiagnosticController)
		if !ok {
			writeError(w, http.StatusNotImplemented, "INSPECT_UNAVAILABLE", "controller does not support diagnostics")
			return
		}
		details, inspectErr := inspector.Diagnostics(r.Context(), id, strings.TrimSpace(r.URL.Query().Get("instanceId")))
		if inspectErr != nil {
			writeError(w, http.StatusBadGateway, "SERVICE_INSPECT_FAILED", inspectErr.Error())
			return
		}
		writeJSON(w, http.StatusOK, details)
		return
	}
	if r.Method == http.MethodGet && parts[1] == "logs" {
		tail := 100
		if raw := r.URL.Query().Get("tail"); raw != "" {
			parsed, parseErr := strconv.Atoi(raw)
			if parseErr != nil || parsed < 1 || parsed > maxLogTail {
				writeError(w, http.StatusBadRequest, "INVALID_TAIL", "tail must be between 1 and 2000")
				return
			}
			tail = parsed
		}
		logs, logErr := a.controller.Logs(r.Context(), id, strings.TrimSpace(r.URL.Query().Get("instanceId")), tail)
		if logErr != nil {
			writeError(w, http.StatusBadGateway, "SERVICE_LOGS_FAILED", logErr.Error())
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, logs)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST, GET")
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}
	action := parts[1]
	if action != "start" && action != "stop" && action != "restart" && action != "remove" {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "route not found")
		return
	}
	if action == "remove" && strings.TrimSpace(r.URL.Query().Get("instanceId")) == "" {
		writeError(w, http.StatusBadRequest, "INSTANCE_ID_REQUIRED", "removing a service requires an explicit instanceId")
		return
	}
	if err := a.controller.Action(r.Context(), id, strings.TrimSpace(r.URL.Query().Get("instanceId")), action); err != nil {
		writeError(w, http.StatusBadGateway, "SERVICE_ACTION_FAILED", err.Error())
		return
	}
	item, getErr := a.controller.Get(r.Context(), id, strings.TrimSpace(r.URL.Query().Get("instanceId")))
	if getErr != nil {
		writeJSON(w, http.StatusOK, map[string]any{"id": id, "action": action, "state": "accepted"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"service": item, "action": action})
}

func (a *httpAPI) authorized(w http.ResponseWriter, r *http.Request) bool {
	header := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(header, "Bearer ") {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "bearer token required")
		return false
	}
	provided := []byte(strings.TrimSpace(strings.TrimPrefix(header, "Bearer ")))
	if len(provided) != len(a.token) || subtle.ConstantTimeCompare(provided, a.token) != 1 {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "invalid bearer token")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{"code": code, "message": message})
}

func (s ServiceStatus) String() string {
	return fmt.Sprintf("%s %s %s", s.ID, s.Version, s.Status)
}

func (a *httpAPI) nativeUpdate(w http.ResponseWriter, r *http.Request) {
	if !a.authorized(w, r) {
		return
	}
	checker, ok := a.controller.(interface {
		CheckNativeUpdate(context.Context) (NativeUpdateStatus, error)
	})
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "NATIVE_UPDATE_UNAVAILABLE", "native manager unavailable")
		return
	}
	status, err := checker.CheckNativeUpdate(r.Context())
	if err != nil || status.Status != "current" || status.SessionRecordVersion < 1 {
		writeError(w, http.StatusServiceUnavailable, "NATIVE_UPDATE_UNVERIFIED", "native manager update not verified")
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (a *httpAPI) nativeReady(w http.ResponseWriter, r *http.Request) {
	checker, ok := a.controller.(interface {
		NativeV2RegistrationReady(context.Context) bool
		NativePublicInternetReady(context.Context) bool
	})
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if !ok || !checker.NativeV2RegistrationReady(ctx) || !checker.NativePublicInternetReady(ctx) {
		writeError(w, http.StatusServiceUnavailable, "NATIVE_V2_NOT_READY", "managed native runtime is not ready")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ready", "nativeRuntimeContract": "nelvi.native-runtime/v2"})
}
