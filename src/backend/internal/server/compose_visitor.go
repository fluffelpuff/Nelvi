package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"nelvi/internal/nar"
	"net/http"
	"strings"
	"sync"
	"time"

	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

// Visitor sessions are a separate, deliberately narrow identity boundary.
// A visitor is NEVER a Workspace WebSocket principal or a Compose admin.
const composeVisitorTTL = 5 * time.Minute
const composeVisitorMaxSessions = 4096

// These IDs are derived from the authenticated Core session, never from request parameters.
type visitorEntityScope struct {
	UserID string
	AppID  string
}

type composeVisitorSession struct {
	UserID, OrganizationID, AppID, Host, Path, Slot string
	ExpiresAt                                       time.Time
}

type composeVisitorSessions struct {
	mu    sync.Mutex
	items map[string]composeVisitorSession
}

func (s *composeVisitorSessions) issue(v composeVisitorSession) (string, bool) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", false
	}
	id := hex.EncodeToString(raw)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.items == nil {
		s.items = make(map[string]composeVisitorSession)
	}
	for k, old := range s.items {
		if !time.Now().Before(old.ExpiresAt) {
			delete(s.items, k)
		}
	}
	if len(s.items) >= composeVisitorMaxSessions {
		return "", false
	}
	s.items[id] = v
	return id, true
}
func (s *composeVisitorSessions) get(id string) (composeVisitorSession, bool) {
	if len(id) != 64 {
		return composeVisitorSession{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.items[id]
	if ok && !time.Now().Before(v.ExpiresAt) {
		delete(s.items, id)
		return composeVisitorSession{}, false
	}
	return v, ok
}
func (s *composeVisitorSessions) revoke(id string) { s.mu.Lock(); delete(s.items, id); s.mu.Unlock() }
func (s *composeVisitorSessions) revokeUser(userID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, v := range s.items {
		if v.UserID == userID {
			delete(s.items, id)
		}
	}
}

// Public visitor bridge: a fixed entity-only allowlist. Each method must pass
// signed app declarations, IAM, tenant and live publication checks per call.
// Mutations additionally require caller-generated idempotency keys.
func composeVisitorMethodAllowed(method string) bool {
	switch method {
	case "entities.get", "entities.query", "entities.create", "entities.update", "entities.delete":
		return true
	default:
		return false
	}
}

func (s *Server) composeVisitorAuthorized(ctx context.Context, v composeVisitorSession) (store.PublicUser, bool, error) {
	visitor, ok, err := s.store.ComposeVisitorByID(ctx, v.UserID, v.OrganizationID, v.AppID)
	if err != nil {
		return store.PublicUser{}, false, err
	}
	if ok {
		appID, allowed, err := s.eligiblePublishedComposeVisitorApp(ctx, v.Host, v.Path, v.Slot)
		if err != nil {
			return store.PublicUser{}, false, err
		}
		app, valid := s.appAuthorization(appID)
		return visitor, allowed && valid && appID == v.AppID && app.LaunchPermission == "", nil
	}
	user, ok, err := s.store.ContextualUser(ctx, v.UserID, v.OrganizationID)
	if err != nil {
		return store.PublicUser{}, false, err
	}
	if !ok || user.Kind != store.PrincipalHuman || !user.Enabled || user.OrganizationID != v.OrganizationID {
		return store.PublicUser{}, false, nil
	}
	appID, allowed, err := s.allowedPublishedComposeApp(ctx, user, v.Host, v.Path, v.Slot)
	return user, allowed && appID == v.AppID, err
}

// composeInitialView returns the program of the initial window of a signed app
// that may run on public websites.
func (s *Server) composeInitialView(appID string, guest bool) (map[string]any, bool) {
	app, err := s.narStore.AppComponent(appID, true)
	if err != nil || app.Document == nil || app.Document.App == nil || app.Document.Signature == nil || !appAllowsTarget(app.Document.App.Targets, "compose") || guest && !app.Document.App.GuestAccess {
		return nil, false
	}
	for _, win := range app.Document.App.Windows {
		if !win.Initial || win.UI == "" {
			continue
		}
		ui, ok := app.Document.Resource(win.UI)
		if !ok || ui.Type != nar.ResourceTypeNexa || len(ui.Content) == 0 || len(ui.Content) > nar.MaxNexaProgramBytes {
			return nil, false
		}
		return map[string]any{"appId": appID, "windowId": win.ID, "title": win.Title, "program": ui.Content}, true
	}
	return nil, false
}

func (s *Server) composeVisitorInitialView(appID string) (map[string]any, bool) {
	view, ok := s.composeInitialView(appID, false)
	if ok {
		view["mode"] = "authenticated-visitor"
	}
	return view, ok
}

func (s *Server) handleComposeVisitor(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", 405)
		return
	}
	if !s.serviceAuthorized(r) {
		http.Error(w, "unauthorized", 401)
		return
	}
	if r.ContentLength > 64*1024 {
		http.Error(w, "request too large", 413)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 64*1024+1))
	if err != nil || len(raw) > 64*1024 {
		http.Error(w, "request too large", 413)
		return
	}
	var input struct {
		Action, Host, Path, Slot, Username, Password, DisplayName, RecoveryCode, Session, Method, IdempotencyKey string
		Params                                                                                                   json.RawMessage
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&input); err != nil {
		http.Error(w, "invalid request", 400)
		return
	}
	if err = dec.Decode(new(any)); err != io.EOF {
		http.Error(w, "invalid request", 400)
		return
	}
	deny := func() { http.Error(w, "visitor authorization denied", 401) }
	if len(input.Host) > 253 || len(input.Path) > 1024 || len(input.Slot) > 128 || len(input.Username) > 256 || len(input.Password) > 4096 || len(input.DisplayName) > 160 || len(input.RecoveryCode) > 128 {
		returnDeny(w)
		return
	}
	if input.Action == "login" || input.Action == "register" || input.Action == "recover" {
		principal := input.Host + "\x00" + input.Path + "\x00" + input.Slot + "\x00" + input.Username
		allowed, limitErr := s.authAttempts.allow("visitor-"+input.Action, principal, principal)
		if limitErr != nil || !allowed {
			http.Error(w, "rate limited", http.StatusTooManyRequests)
			return
		}
	}
	if input.Action == "register" || input.Action == "recover" {
		if input.Session != "" || input.Method != "" || input.IdempotencyKey != "" || len(input.Params) != 0 || input.Username == "" || input.Password == "" {
			deny()
			return
		}
		if input.Action == "register" && input.RecoveryCode != "" || input.Action == "recover" && (input.DisplayName != "" || input.RecoveryCode == "") {
			deny()
			return
		}
		appID, org, _, siteAllowsVisitors, published, admissionErr := s.store.ResolvePublishedComposeAppAdmission(r.Context(), input.Host, input.Path, input.Slot)
		if admissionErr != nil {
			http.Error(w, "state unavailable", http.StatusServiceUnavailable)
			return
		}
		eligible, allowed, readErr := s.eligiblePublishedComposeVisitorApp(r.Context(), input.Host, input.Path, input.Slot)
		if readErr != nil {
			http.Error(w, "state unavailable", http.StatusServiceUnavailable)
			return
		}
		app, valid := s.appAuthorization(appID)
		if !published || !siteAllowsVisitors || !allowed || eligible != appID || !valid || app.LaunchPermission != "" {
			deny()
			return
		}
		if input.Action == "recover" {
			code, userID, err := s.store.ResetComposeVisitorPassword(r.Context(), org, appID, input.Username, input.RecoveryCode, input.Password)
			if err != nil {
				deny()
				return
			}
			// Invalidate live sessions for this username on this Core instance.
			s.composeVisitors.revokeUser(userID)
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_ = json.NewEncoder(w).Encode(map[string]any{"recoveryCode": code})
			return
		}
		if _, ok := s.composeVisitorInitialView(appID); !ok {
			deny()
			return
		}
		user, code, err := s.store.RegisterComposeVisitor(r.Context(), org, appID, input.Username, input.DisplayName, input.Password)
		if err != nil {
			deny()
			return
		}
		view, _ := s.composeVisitorInitialView(appID)
		v := composeVisitorSession{UserID: user.ID, OrganizationID: org, AppID: appID, Host: input.Host, Path: input.Path, Slot: input.Slot, ExpiresAt: time.Now().Add(composeVisitorTTL)}
		id, ok := s.composeVisitors.issue(v)
		if !ok {
			http.Error(w, "visitor capacity reached", 429)
			return
		}
		view["session"] = id
		view["expiresAt"] = v.ExpiresAt.UTC().Format(time.RFC3339Nano)
		view["recoveryCode"] = code // returned once; not stored as plaintext
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(view)
		return
	}
	if input.Action == "login" {
		if input.DisplayName != "" || input.RecoveryCode != "" || input.Session != "" || input.Method != "" || input.IdempotencyKey != "" || len(input.Params) != 0 || input.Username == "" || input.Password == "" {
			deny()
			return
		}
		appID, org, found, admissionErr := s.store.ResolvePublishedComposeApp(r.Context(), input.Host, input.Path, input.Slot)
		if admissionErr != nil {
			http.Error(w, "state unavailable", http.StatusServiceUnavailable)
			return
		}
		if !found {
			deny()
			return
		}
		user, ok, readErr := s.store.AuthenticateComposeVisitor(r.Context(), org, appID, input.Username, input.Password)
		if readErr != nil {
			http.Error(w, "state unavailable", http.StatusServiceUnavailable)
			return
		}
		if ok {
			allowedID, allowed, readErr := s.eligiblePublishedComposeVisitorApp(r.Context(), input.Host, input.Path, input.Slot)
			if readErr != nil {
				http.Error(w, "state unavailable", http.StatusServiceUnavailable)
				return
			}
			app, valid := s.appAuthorization(appID)
			if !allowed || allowedID != appID || !valid || app.LaunchPermission != "" {
				deny()
				return
			}
		} else {
			base, authenticated, readErr := s.store.Authenticate(r.Context(), input.Username, input.Password)
			if readErr != nil {
				http.Error(w, "state unavailable", http.StatusServiceUnavailable)
				return
			}
			if !authenticated || base.Kind != store.PrincipalHuman {
				deny()
				return
			}
			user, ok, readErr = s.store.ContextualUser(r.Context(), base.ID, org)
			if readErr != nil {
				http.Error(w, "state unavailable", http.StatusServiceUnavailable)
				return
			}
			if !ok || user.OrganizationID != org {
				deny()
				return
			}
			allowedID, allowed, readErr := s.allowedPublishedComposeApp(r.Context(), user, input.Host, input.Path, input.Slot)
			if readErr != nil {
				http.Error(w, "state unavailable", http.StatusServiceUnavailable)
				return
			}
			if !allowed || allowedID != appID {
				deny()
				return
			}
		}
		view, ok := s.composeVisitorInitialView(appID)
		if !ok {
			deny()
			return
		}
		v := composeVisitorSession{UserID: user.ID, OrganizationID: org, AppID: appID, Host: input.Host, Path: input.Path, Slot: input.Slot, ExpiresAt: time.Now().Add(composeVisitorTTL)}
		id, ok := s.composeVisitors.issue(v)
		if !ok {
			http.Error(w, "visitor capacity reached", 429)
			return
		}
		view["session"] = id
		view["expiresAt"] = v.ExpiresAt.UTC().Format(time.RFC3339Nano)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(view)
		return
	}
	if input.Username != "" || input.Password != "" || input.DisplayName != "" || input.RecoveryCode != "" {
		deny()
		return
	}
	v, ok := s.composeVisitors.get(input.Session)
	if !ok || v.Host != input.Host || v.Path != input.Path || v.Slot != input.Slot {
		deny()
		return
	}
	if input.Action == "logout" {
		if input.IdempotencyKey != "" || input.Method != "" || len(input.Params) != 0 {
			http.Error(w, "invalid logout", 400)
			return
		}
		s.composeVisitors.revoke(input.Session)
		w.WriteHeader(204)
		return
	}
	user, ok, readErr := s.composeVisitorAuthorized(r.Context(), v)
	if readErr != nil {
		http.Error(w, "state unavailable", http.StatusServiceUnavailable)
		return
	}
	if !ok {
		s.composeVisitors.revoke(input.Session)
		deny()
		return
	}
	if input.Action != "call" || !composeVisitorMethodAllowed(input.Method) || len(input.Params) > 32*1024 {
		http.Error(w, "capability denied", 403)
		return
	}
	if len(input.Params) == 0 {
		input.Params = []byte(`{}`)
	}
	if !json.Valid(input.Params) {
		http.Error(w, "invalid params", 400)
		return
	}
	mutating := input.Method == "entities.create" || input.Method == "entities.update" || input.Method == "entities.delete"
	if mutating {
		// Reject ambiguous writes and force safe retries through Core's existing
		// transactional idempotency store. The key is outside entity data.
		if input.IdempotencyKey == "" || !protocol.ValidateIdempotencyKey(input.IdempotencyKey) {
			http.Error(w, "idempotency key required", 400)
			return
		}
	} else if input.IdempotencyKey != "" {
		http.Error(w, "idempotency key not allowed", 400)
		return
	}
	request := protocol.Request{ID: "compose-visitor", Method: input.Method, Params: input.Params, IdempotencyKey: input.IdempotencyKey, Context: &protocol.ClientContext{AppID: v.AppID, ComposeGrant: "visitor-scoped"}}
	// App permission declarations and tenant-scoped IAM remain enforced.
	if denied := s.authorizeAppContext(r.Context(), request, user); denied != nil {
		if writePersistenceProtocolFailure(w, denied.Error) {
			return
		}
		http.Error(w, "capability denied", 403)
		return
	}
	result, handled := s.dispatchCoreModel(&requestContext{Context: r.Context(), server: s, request: request, visitorScope: &visitorEntityScope{UserID: user.ID, AppID: v.AppID}}, user)
	if !handled || !result.response.OK {
		if writePersistenceProtocolFailure(w, result.response.Error) {
			return
		}
		http.Error(w, "Core request denied", 403)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(result.response.Result)
}
func returnDeny(w http.ResponseWriter) { http.Error(w, "visitor authorization denied", 401) }
