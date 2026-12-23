package compose

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Visitor authentication lives in Core; the public process never stores user
// passwords, Core session tokens or principal permissions. No Workspace token
// or user-supplied Core endpoint is accepted.
type VisitorClient interface {
	InvokeVisitor(ctx context.Context, data json.RawMessage) (json.RawMessage, int, error)
}
type CoreVisitorClient struct{ CoreGuestViewClient }

func (c CoreVisitorClient) SubmitComposeForm(ctx context.Context, host, page, slot string, values map[string]string) error {
	return c.CoreGuestViewClient.SubmitComposeForm(ctx, host, page, slot, values)
}
func (c CoreVisitorClient) InvokeVisitor(ctx context.Context, data json.RawMessage) (json.RawMessage, int, error) {
	endpoint, err := url.Parse(c.Endpoint)
	if err != nil || endpoint.Scheme != "http" && endpoint.Scheme != "https" || endpoint.Host == "" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" || endpoint.Path != "" || len(c.ServiceToken) < 32 {
		return nil, 0, errors.New("visitor Core unavailable")
	}
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(c.Endpoint, "/")+"/_nelvi/internal/compose/visitor", bytes.NewReader(data))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "NelviService "+c.ServiceToken)
	req.Header.Set("Content-Type", "application/json")
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	safe := *client
	safe.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := safe.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 && resp.StatusCode != 204 {
		return nil, resp.StatusCode, errors.New("visitor denied")
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAppViewBytes+1))
	if err != nil || len(raw) > maxAppViewBytes || resp.StatusCode == 200 && !json.Valid(raw) {
		return nil, 0, errors.New("invalid visitor response")
	}
	return raw, resp.StatusCode, nil
}
func composeVisitorCookieName(host, page, slot string) string {
	sum := sha256.Sum256([]byte(host + "\x00" + page + "\x00" + slot))
	return "nelvi_compose_v_" + hex.EncodeToString(sum[:12])
}
func writeVisitorCookie(w http.ResponseWriter, host, page, slot, token string, expires time.Time, clear bool) {
	secure := !(host == "localhost" || strings.HasPrefix(host, "localhost:") || strings.HasSuffix(host, ".localhost"))
	cookie := &http.Cookie{Name: composeVisitorCookieName(host, page, slot), Value: token, Path: "/_nelvi/compose/visitor", HttpOnly: true, Secure: secure, SameSite: http.SameSiteStrictMode, Expires: expires, MaxAge: 0}
	if clear {
		cookie.Value = ""
		cookie.MaxAge = -1
		cookie.Expires = time.Unix(0, 0)
	}
	http.SetCookie(w, cookie)
}
func (h *visitorHandler) serve(w http.ResponseWriter, r *http.Request, host string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
	w.Header().Set("Vary", "Cookie")
	if r.Method != "POST" {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", 405)
		return
	}
	// No CORS. Custom header forces same-origin preflight on cross-origin JS.
	if r.Header.Get("X-Nelvi-Compose-Visitor") != "1" || r.Header.Get("Origin") != "" && !visitorSameOrigin(r) {
		http.Error(w, "forbidden", 403)
		return
	}
	if r.ContentLength > 36*1024 {
		http.Error(w, "request too large", 413)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 36*1024+1))
	if err != nil || len(raw) > 36*1024 {
		http.Error(w, "request too large", 413)
		return
	}
	var input struct {
		Path, Slot, Username, Password, DisplayName, RecoveryCode, Method, IdempotencyKey string
		Params                                                                            json.RawMessage
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&input); err != nil {
		http.Error(w, "invalid request", 400)
		return
	}
	if err = decoder.Decode(new(any)); err != io.EOF {
		http.Error(w, "invalid request", 400)
		return
	}
	if len(input.Path) > 1024 || len(input.Slot) > 128 || len(input.Username) > 256 || len(input.Password) > 4096 || len(input.DisplayName) > 160 || len(input.RecoveryCode) > 128 {
		http.Error(w, "invalid request", 400)
		return
	}
	page, found, readErr := h.resolver.PublicComposePageByHost(r.Context(), host, input.Path)
	if readErr != nil {
		http.Error(w, "state unavailable", http.StatusServiceUnavailable)
		return
	}
	if !found {
		http.NotFound(w, r)
		return
	}
	if _, found = locatePublishedAppSlot(page, input.Slot); !found {
		http.NotFound(w, r)
		return
	}
	action := strings.TrimPrefix(r.URL.Path, "/_nelvi/compose/visitor/")
	if action != "login" && action != "register" && action != "recover" && action != "call" && action != "logout" {
		http.NotFound(w, r)
		return
	}
	if action != "login" && action != "register" && action != "recover" && (input.Username != "" || input.Password != "" || input.DisplayName != "" || input.RecoveryCode != "") {
		http.Error(w, "forbidden", 403)
		return
	}
	if (action == "login" || action == "register" || action == "recover") && (input.Username == "" || input.Password == "" || input.Method != "" || input.IdempotencyKey != "" || len(input.Params) != 0 || action == "login" && (input.DisplayName != "" || input.RecoveryCode != "") || action == "register" && input.RecoveryCode != "" || action == "recover" && (input.DisplayName != "" || input.RecoveryCode == "")) {
		http.Error(w, "invalid login", 400)
		return
	}
	if action == "call" && !composeVisitorMethodAllowed(input.Method) {
		http.Error(w, "capability denied", 403)
		return
	}
	if action == "call" {
		mutating := input.Method == "entities.create" || input.Method == "entities.update" || input.Method == "entities.delete"
		if mutating && !visitorIdempotencyKeyValid(input.IdempotencyKey) || !mutating && input.IdempotencyKey != "" {
			http.Error(w, "invalid idempotency key", 400)
			return
		}
	}
	if action != "call" && (input.Method != "" || input.IdempotencyKey != "" || len(input.Params) != 0) {
		http.Error(w, "invalid request", 400)
		return
	}
	if action == "login" || action == "register" || action == "recover" {
		remote, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			remote = r.RemoteAddr
		}
		if !h.limiter.allow(remote) {
			http.Error(w, "rate limited", 429)
			return
		}
	}
	token := ""
	if action != "login" && action != "register" && action != "recover" {
		cookie, err := r.Cookie(composeVisitorCookieName(host, input.Path, input.Slot))
		if err != nil || len(cookie.Value) != 64 {
			http.Error(w, "visitor unauthorized", 401)
			return
		}
		token = cookie.Value
	}
	coreRequest := map[string]any{"action": action, "host": host, "path": input.Path, "slot": input.Slot}
	switch action {
	case "login", "register", "recover":
		coreRequest["username"] = input.Username
		coreRequest["password"] = input.Password
		if action == "register" {
			coreRequest["displayName"] = input.DisplayName
		}
		if action == "recover" {
			coreRequest["recoveryCode"] = input.RecoveryCode
		}
	case "call":
		coreRequest["session"] = token
		coreRequest["method"] = input.Method
		coreRequest["params"] = input.Params
		if input.IdempotencyKey != "" {
			coreRequest["idempotencyKey"] = input.IdempotencyKey
		}
	case "logout":
		coreRequest["session"] = token
	}
	outgoing, _ := json.Marshal(coreRequest)
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	body, status, err := h.backend.InvokeVisitor(ctx, outgoing)
	if err != nil {
		if status == 401 || status == 403 || status == 429 {
			http.Error(w, "visitor denied", status)
		} else {
			http.Error(w, "visitor unavailable", 503)
		}
		return
	}
	if action == "logout" {
		writeVisitorCookie(w, host, input.Path, input.Slot, "", time.Time{}, true)
		w.WriteHeader(204)
		return
	}
	if action == "login" || action == "register" {
		var response struct {
			Session   string `json:"session"`
			ExpiresAt string `json:"expiresAt"`
		}
		if err := json.Unmarshal(body, &response); err != nil || len(response.Session) != 64 {
			http.Error(w, "invalid Core session", 503)
			return
		}
		expires, err := time.Parse(time.RFC3339Nano, response.ExpiresAt)
		if err != nil || !time.Now().Before(expires) {
			http.Error(w, "invalid Core expiry", 503)
			return
		}
		var view map[string]json.RawMessage
		if err = json.Unmarshal(body, &view); err != nil {
			http.Error(w, "invalid Core view", 503)
			return
		}
		delete(view, "session") // Never deliver opaque Core session to JavaScript.
		body, _ = json.Marshal(view)
		writeVisitorCookie(w, host, input.Path, input.Slot, response.Session, expires, false)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(body)
}
func visitorSameOrigin(r *http.Request) bool {
	origin, err := url.Parse(r.Header.Get("Origin"))
	if err != nil || origin.User != nil || origin.RawQuery != "" || origin.Fragment != "" || origin.Path != "" || origin.Host != r.Host {
		return false
	}
	if origin.Scheme == "https" {
		return true
	}
	return origin.Scheme == "http" && (strings.HasPrefix(r.Host, "localhost:") || r.Host == "localhost" || strings.HasSuffix(r.Host, ".localhost"))
}
func composeVisitorMethodAllowed(method string) bool {
	switch method {
	case "entities.get", "entities.query", "entities.create", "entities.update", "entities.delete":
		return true
	default:
		return false
	}
}

type visitorHandler struct {
	resolver HostResolver
	backend  VisitorClient
	limiter  *guestViewLimiter
}

// Same syntactic constraints as Core protocol keys; only calls with valid keys
// traverse the gateway. The Core independently validates them again.
func visitorIdempotencyKeyValid(key string) bool {
	if len(key) == 0 || len(key) > 128 {
		return false
	}
	for i, c := range key {
		alphanumeric := c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z'
		if alphanumeric || i > 0 && (c == '.' || c == '_' || c == ':' || c == '-') {
			continue
		}
		return false
	}
	return true
}
