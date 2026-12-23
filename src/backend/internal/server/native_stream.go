package server

import (
	"context"
	"errors"
	"nelvi/internal/authz"
	"net"
	"net/http"
	"strings"
	"time"

	"nelvi/internal/runtimeprovider"
	"nelvi/internal/store"
	"nelvi/internal/workspace"
)

const nativeFixtureStreamPrefix = "/_nelvi/native-fixture/"
const nativeAppStreamPrefix = "/_nelvi/native/"

// Fixture-only, direct Core endpoint. The production Native App Host must
// additionally enforce installed native NAPP identity and app-instance grants.
func (s *Server) nativeFixtureStreamProvider(ctx context.Context, user store.PublicUser, id string) (runtimeprovider.Provider, bool, error) {
	if !s.cfg.NativeFixtureStreamEnabled || s.runtime == nil || !runtimeprovider.ValidNativeStreamID(id) {
		return runtimeprovider.Provider{}, false, nil
	}
	authority, authorityErr := s.store.AuthorizationSnapshot(ctx, user.ID, user.OrganizationID, "")
	if authorityErr != nil {
		return runtimeprovider.Provider{}, false, authorityErr
	}
	if !authz.DecideSnapshot(authority, "nelvi.runtime.use").Allowed {
		return runtimeprovider.Provider{}, false, nil
	}
	user = authority.User
	session, err := s.runtime.GetSession(ctx, id)
	var orgCondition1 bool
	var orgReadErr1 error
	orgCondition1 = err != nil || session.Native != nil || session.UserID != user.ID || session.OrganizationID != user.OrganizationID || session.RuntimeKind != "native-linux" || session.AppID != "org.nelvi.dev.native-fixture" || session.State != runtimeprovider.SessionRunning
	if !orgCondition1 {
		orgCondition1, orgReadErr1 = s.organizationScopeAllowed(ctx, user, session.OrganizationID)
		if orgReadErr1 != nil {
			return runtimeprovider.Provider{}, false, orgReadErr1
		}
		orgCondition1 = !orgCondition1
	}
	if orgCondition1 {
		return runtimeprovider.Provider{}, false, nil
	}
	p, err := s.runtime.GetProvider(ctx, session.ProviderID)
	if err != nil || p.Kind != "native-linux" || p.State != runtimeprovider.ProviderOnline || p.LastSeenAt.Before(time.Now().UTC().Add(-s.cfg.RuntimeProviderTimeout)) || p.Metadata["developmentFixture"] != true {
		return runtimeprovider.Provider{}, false, nil
	}
	for _, cap := range p.Capabilities {
		if cap == "display.stream" {
			return p, true, nil
		}
	}
	return runtimeprovider.Provider{}, false, nil
}

// A stream attachment pins the existing runtime and Workspace incarnation.
// Lease renewal does not invalidate it, but ownership rotation or provider
// recovery does. This is connection-local evidence, not a second registry.
type nativeStreamFence struct {
	Runtime             runtimeprovider.NativeLifecycle
	WorkspaceID         string
	WorkspaceGeneration uint64
	ClientInstanceID    string
	ConnectionID        string
}

type nativeStreamAdmission struct {
	Provider runtimeprovider.Provider
	Fence    nativeStreamFence
}

func (s *Server) installedNativeStreamProvider(ctx context.Context, user store.PublicUser, authID, id string, host ...string) (nativeStreamAdmission, bool, error) {
	if s.runtime == nil || !runtimeprovider.ValidNativeStreamID(id) {
		return nativeStreamAdmission{}, false, nil
	}
	session, err := s.runtime.GetSession(ctx, id)
	if err != nil || session.RuntimeKind != "native-linux" || session.State != runtimeprovider.SessionRunning {
		return nativeStreamAdmission{}, false, nil
	}
	allowed, readErr := s.nativeBindingCurrent(ctx, user, session, authID)
	if readErr != nil {
		return nativeStreamAdmission{}, false, readErr
	}
	if !allowed {
		return nativeStreamAdmission{}, false, nil
	}
	authorityHost := ""
	if len(host) > 0 {
		authorityHost = host[0]
	}
	scope, err := s.workspaceAccessScope(ctx, user, authorityHost)
	if err != nil {
		return nativeStreamAdmission{}, false, err
	}
	if session.AccessScope != scope || (scope != "" && !session.Native.HasWorkspaceAdmission()) {
		return nativeStreamAdmission{}, false, nil
	}
	fence := nativeStreamFence{Runtime: session.NativeLifecycle}
	if session.Native.HasWorkspaceAdmission() {
		ws, err := s.workspace.GetSession(ctx, session.Native.WorkspaceSessionID)
		if errors.Is(err, workspace.ErrNotFound) {
			return nativeStreamAdmission{}, false, nil
		}
		if err != nil {
			return nativeStreamAdmission{}, false, err
		}
		if ws.AccessScope != scope || ws.UserID != user.ID || ws.OrganizationID != user.OrganizationID || !nativeWorkspaceExecutionCurrent(ws, session.Native.AppInstanceID, session.AppID, time.Now().UTC()) || ws.Lease.Generation < session.Native.WorkspaceGeneration {
			return nativeStreamAdmission{}, false, nil
		}
		fence.WorkspaceID = ws.ID
		fence.WorkspaceGeneration = ws.Lease.Generation
		fence.ClientInstanceID = ws.Lease.ClientInstanceID
		fence.ConnectionID = ws.Lease.ConnectionID
	}
	p, err := s.runtime.GetProvider(ctx, session.ProviderID)
	if err != nil || !runtimeprovider.NativeLifecycleCurrent(session, p) || p.Kind != "native-linux" || p.State != runtimeprovider.ProviderOnline || p.LastSeenAt.Before(time.Now().UTC().Add(-s.cfg.RuntimeProviderTimeout)) || p.Metadata["developmentFixture"] == true || !runtimeprovider.HasCapabilities(p, installedNativeCapabilities()) {
		return nativeStreamAdmission{}, false, nil
	}
	return nativeStreamAdmission{Provider: p, Fence: fence}, true, nil
}

func (a nativeStreamAdmission) sameAttachment(b nativeStreamAdmission) bool {
	return a.Provider.ID == b.Provider.ID && a.Provider.Endpoint == b.Provider.Endpoint && a.Fence == b.Fence
}

func (s *Server) handleNativeFixtureStream(w http.ResponseWriter, r *http.Request) {
	s.handleNativeStream(w, r, true)
}
func (s *Server) handleNativeAppStream(w http.ResponseWriter, r *http.Request) {
	s.handleNativeStream(w, r, false)
}
func (s *Server) handleNativeStream(w http.ResponseWriter, r *http.Request, fixture bool) {
	if fixture && (!s.cfg.NativeFixtureStreamEnabled || s.isConsumerWorkspace(r.Context())) {
		http.NotFound(w, r)
		return
	}
	prefix := nativeAppStreamPrefix
	if fixture {
		prefix = nativeFixtureStreamPrefix
	}
	id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, prefix), "/stream")
	if !strings.HasSuffix(r.URL.Path, "/stream") || !runtimeprovider.ValidNativeStreamID(id) || !runtimeprovider.NativeStreamUpgrade(r) || !s.webSessionOriginAllowed(r) {
		http.Error(w, "native stream denied", 403)
		return
	}
	token := s.webSessionToken(r)
	admin := isAdminWorkspace(r.Context())
	verify := func(ctx context.Context) (nativeStreamAdmission, bool, error) {
		ctx = adminWorkspaceContext(ctx, admin)
		user, item, ok, err := s.resumeSession(ctx, token)
		if err != nil {
			return nativeStreamAdmission{}, false, err
		}
		if token == "" || !ok || item.OrganizationID != user.OrganizationID {
			return nativeStreamAdmission{}, false, nil
		}
		allowed, err := s.workspaceHostAllows(ctx, r.Host, item.OrganizationID)
		if err != nil || !allowed {
			return nativeStreamAdmission{}, false, err
		}
		if fixture {
			p, ok, err := s.nativeFixtureStreamProvider(ctx, user, id)
			return nativeStreamAdmission{Provider: p}, ok, err
		}
		return s.installedNativeStreamProvider(ctx, user, item.ID, id, r.Host)
	}
	admission, ok, readErr := verify(r.Context())
	if readErr != nil {
		http.Error(w, "state unavailable", http.StatusServiceUnavailable)
		return
	}
	if !ok {
		http.Error(w, "native stream denied", 403)
		return
	}
	ip := s.clientIP(r)
	if !s.reserveWSIP(ip) {
		http.Error(w, "too many connections", 429)
		return
	}
	defer s.releaseWSIP(ip)
	ctx, cancel := context.WithTimeout(r.Context(), time.Hour)
	defer cancel()
	// Do not use the ordinary short RPC timeout for an upgraded stream.
	transport := &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: 5 * time.Second}).DialContext, ResponseHeaderTimeout: 10 * time.Second, DisableCompression: true}
	defer transport.CloseIdleConnections()
	proxy, err := runtimeprovider.NativeStreamProxy(admission.Provider.Endpoint, "/_nelvi/runtime/v1/sessions/"+id+"/stream", "NelviService "+s.runtimeClient.Token, transport)
	if err != nil {
		http.Error(w, "native stream unavailable", 503)
		return
	}
	go func() {
		tick := time.NewTicker(2 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				check, stop := context.WithTimeout(ctx, 2*time.Second)
				current, allowed, readErr := verify(check)
				stop()
				if readErr != nil || !allowed || !admission.sameAttachment(current) {
					cancel()
					return
				}
			}
		}
	}()
	proxy.ServeHTTP(w, r.WithContext(ctx))
}
