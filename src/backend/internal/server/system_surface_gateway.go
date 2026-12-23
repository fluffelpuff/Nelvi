package server

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strings"
	"time"

	"nelvi/internal/config"
	"nelvi/internal/distribution"
)

// A single Core-owned gateway, not an arbitrary reverse proxy: neither the
// browser nor the .napp can supply a URL, service identity, port, or route.
const systemSurfaceGatewayPrefix = "/_nelvi/system-ui/"
const systemSurfaceCookie = "__Secure-nelvi-system-ui"
const maxSystemSurfaceRequestBody = 8 << 20

type systemUIOrigins struct{ Workspace, Surface, SurfaceHost string }

func configuredSystemUIOrigins(cfg config.Config) (systemUIOrigins, bool) {
	workspace, e1 := url.Parse(cfg.WorkspacePublicOrigin)
	surface, e2 := url.Parse(cfg.SystemUIOrigin)
	if e1 != nil || e2 != nil || workspace == nil || surface == nil {
		return systemUIOrigins{}, false
	}
	for _, u := range []*url.URL{workspace, surface} {
		if u.Scheme != "https" || u.Host == "" || u.Hostname() == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" || strings.HasSuffix(u.Host, ".") {
			return systemUIOrigins{}, false
		}
	}
	if strings.EqualFold(workspace.Host, surface.Host) {
		return systemUIOrigins{}, false
	}
	return systemUIOrigins{Workspace: workspace.Scheme + "://" + workspace.Host, Surface: surface.Scheme + "://" + surface.Host, SurfaceHost: surface.Host}, true
}

func surfaceCookieHash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}
func constantTimeSurfaceSecret(a, b string) bool {
	return len(a) == 64 && len(b) == 64 && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}
func validSurfaceRoutePart(p string) bool {
	if p == "" {
		return true
	}
	if len(p) > 2048 || strings.ContainsAny(p, "\\\x00\r\n") || strings.Contains(p, "//") || strings.Contains(p, "%") || strings.HasPrefix(p, "/") || (path.Clean("/"+p) != "/"+strings.TrimSuffix(p, "/") && path.Clean("/"+p) != "/"+p) {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if part == "." || part == ".." {
			return false
		}
	}
	return true
}
func surfaceMethodAllowed(item distribution.SystemUISurface, method string) bool {
	// GET/HEAD are the only implicit public UI methods; all mutations need a
	// pinned distribution declaration in addition to an authorized Core session.
	if method == http.MethodGet || method == http.MethodHead {
		return true
	}
	for _, allowed := range item.Methods {
		if method == allowed {
			return true
		}
	}
	return false
}

// surfaceRequestOriginAllowed is a dedicated CSRF/Cross-Origin WebSocket gate.
// SameSite cookies alone are not an authorization boundary.
func surfaceRequestOriginAllowed(r *http.Request, origins systemUIOrigins, isWS bool) bool {
	if isWS {
		return r.Method == http.MethodGet && r.Header.Get("Origin") == origins.Surface
	}
	switch r.Method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return r.Header.Get("Origin") == origins.Surface
	default:
		return true
	}
}

func (s *Server) handleSystemSurfaceGateway(w http.ResponseWriter, r *http.Request) {
	origins, enabled := configuredSystemUIOrigins(s.cfg)
	if !enabled || (s.cfg.IngressProxySecret != "" && !s.trustedWorkspaceProxy(r)) || r.Host != origins.SurfaceHost || r.URL.RawPath != "" || r.URL.EscapedPath() != r.URL.Path {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if r.URL.Path == systemSurfaceGatewayPrefix+"bootstrap" {
		s.bootstrapSystemSurface(w, r, origins)
		return
	}
	if !strings.HasPrefix(r.URL.Path, systemSurfaceGatewayPrefix+"view/") {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodPost && r.Method != http.MethodPut && r.Method != http.MethodPatch && r.Method != http.MethodDelete {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	tail := strings.TrimPrefix(r.URL.Path, systemSurfaceGatewayPrefix+"view/")
	parts := strings.SplitN(tail, "/", 2)
	if len(parts) != 2 || !validSurfaceRoutePart(parts[1]) || len(parts[0]) != 64 {
		http.NotFound(w, r)
		return
	}
	if _, err := hex.DecodeString(parts[0]); err != nil {
		http.NotFound(w, r)
		return
	}
	cookie, err := r.Cookie(systemSurfaceCookie)
	if err != nil {
		http.Error(w, "surface denied", http.StatusForbidden)
		return
	}
	grant, ok, readErr := s.authorizeSystemSurfaceCookie(r.Context(), parts[0], cookie.Value)
	if readErr != nil {
		http.Error(w, "state unavailable", http.StatusServiceUnavailable)
		return
	}
	if !ok {
		http.Error(w, "surface denied", http.StatusForbidden)
		return
	}
	item, registered := s.distributionManifest.SystemUISurface(grant.ServiceID, grant.SurfaceID)
	if !registered || !surfaceMethodAllowed(item, r.Method) {
		http.Error(w, "method denied", http.StatusForbidden)
		return
	}
	if (r.Method != http.MethodGet && r.Method != http.MethodHead) && (r.ContentLength > maxSystemSurfaceRequestBody || r.ContentLength < 0 && r.Body == nil) {
		http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
		return
	}
	isWS := strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
	if !surfaceRequestOriginAllowed(r, origins, isWS) {
		http.Error(w, "surface origin denied", http.StatusForbidden)
		return
	}
	endpoint, ok, readErr := s.resolveSystemSurfaceEndpoint(r.Context(), grant)
	if readErr != nil {
		http.Error(w, "state unavailable", http.StatusServiceUnavailable)
		return
	}
	if !ok {
		s.dropSystemSurfaceSession(grant.ID)
		http.Error(w, "service unavailable", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	if isWS {
		if !s.acquireSystemSurfaceWS(grant.RouteID) {
			http.Error(w, "too many surface sockets", http.StatusTooManyRequests)
			return
		}
		defer s.releaseSystemSurfaceWS(grant.RouteID)
	}
	// Cancel in-flight streams and upgraded WebSockets when the Core session,
	// organization, immutable artifact, permissions, or NService state changes.
	done := make(chan struct{})
	go func() {
		tick := time.NewTicker(2 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-done:
				return
			case <-tick.C:
				if _, allowed, err := s.authorizeSystemSurfaceCookie(ctx, parts[0], cookie.Value); err != nil || !allowed {
					cancel()
					return
				}
			}
		}
	}()
	defer close(done)

	if r.Body != nil && !isWS {
		r.Body = http.MaxBytesReader(w, r.Body, maxSystemSurfaceRequestBody)
	}
	upstreamPath := strings.TrimSuffix(endpoint.Route, "/") + "/" + parts[1]
	transport := &http.Transport{Proxy: nil, DisableCompression: true, DisableKeepAlives: false, MaxIdleConnsPerHost: 8, IdleConnTimeout: 15 * time.Second,
		DialContext: restrictedSurfaceDial(endpoint.URL.Host)}
	defer transport.CloseIdleConnections()
	proxy := surfaceReverseProxy(endpoint.URL, upstreamPath, isWS, transport)
	proxy.ServeHTTP(w, r.WithContext(ctx))
}

// surfaceReverseProxy uses a caller-provided transport only inside Core; the
// production call always supplies restrictedSurfaceDial for the pinned target.
func surfaceReverseProxy(target *url.URL, upstreamPath string, isWS bool, transport http.RoundTripper) *httputil.ReverseProxy {
	destination := *target
	return &httputil.ReverseProxy{
		Transport: transport,
		Rewrite: func(req *httputil.ProxyRequest) {
			req.SetURL(&destination)
			req.Out.URL.Path = upstreamPath
			req.Out.URL.RawPath = ""
			req.Out.Host = destination.Host
			// Browser cookies, Core sessions, Host/Origin, and forwarded identities
			// must never be inherited by the container. Preserve only data-plane headers.
			req.Out.Header = make(http.Header)
			for _, h := range []string{"Accept", "Accept-Language", "Content-Type", "Range", "If-None-Match", "If-Modified-Since", "Sec-WebSocket-Protocol"} {
				if v := req.In.Header.Values(h); len(v) > 0 {
					req.Out.Header[h] = append([]string(nil), v...)
				}
			}
			if isWS {
				for _, h := range []string{"Sec-WebSocket-Key", "Sec-WebSocket-Version", "Sec-WebSocket-Extensions"} {
					if v := req.In.Header.Values(h); len(v) > 0 {
						req.Out.Header[h] = append([]string(nil), v...)
					}
				}
				req.Out.Header.Set("Connection", "Upgrade")
				req.Out.Header.Set("Upgrade", "websocket")
				req.Out.Header.Set("Origin", destination.Scheme+"://"+destination.Host)
			}
		},
		ModifyResponse: func(response *http.Response) error {
			if response.StatusCode == http.StatusSwitchingProtocols {
				// Preserve only the WebSocket handshake headers, not any
				// upstream cookies or arbitrary security/redirect headers.
				permitted := make(http.Header)
				for _, h := range []string{"Upgrade", "Connection", "Sec-WebSocket-Accept", "Sec-WebSocket-Protocol", "Sec-WebSocket-Extensions"} {
					if v := response.Header.Values(h); len(v) > 0 {
						permitted[h] = append([]string(nil), v...)
					}
				}
				response.Header = permitted
				return nil
			}
			if response.StatusCode >= 300 && response.StatusCode < 400 {
				return errors.New("surface redirects are not permitted")
			}
			permitted := make(http.Header)
			for _, h := range []string{"Content-Type", "Content-Length", "Content-Encoding", "Content-Range", "Accept-Ranges", "ETag", "Last-Modified"} {
				if v := response.Header.Values(h); len(v) > 0 {
					permitted[h] = append([]string(nil), v...)
				}
			}
			response.Header = permitted
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			http.Error(w, "system surface upstream unavailable", http.StatusBadGateway)
		},
	}
}

func (s *Server) authorizeSystemSurfaceCookie(ctx context.Context, routeID, cookie string) (systemSurfaceSession, bool, error) {
	if len(routeID) != 64 || len(cookie) != 64 {
		return systemSurfaceSession{}, false, nil
	}
	s.systemSurfaceMu.Lock()
	var grant systemSurfaceSession
	found := false
	for _, candidate := range s.systemSurfaceSessions {
		if candidate.RouteID == routeID && constantTimeSurfaceSecret(candidate.CookieHash, surfaceCookieHash(cookie)) && time.Now().Before(candidate.ExpiresAt) {
			grant = candidate
			found = true
			break
		}
	}
	s.systemSurfaceMu.Unlock()
	if !found {
		return systemSurfaceSession{}, false, nil
	}
	if _, ok, err := s.resolveSystemSurfaceEndpoint(ctx, grant); err != nil || !ok {
		return systemSurfaceSession{}, false, err
	}
	// A concurrently rotated/closed capability must not authenticate this access.
	s.systemSurfaceMu.Lock()
	current, still := s.systemSurfaceSessions[grant.ID]
	s.systemSurfaceMu.Unlock()
	return grant, still && current == grant, nil
}

func (s *Server) bootstrapSystemSurface(w http.ResponseWriter, r *http.Request, origins systemUIOrigins) {
	if r.Method != http.MethodPost || r.Header.Get("Origin") != origins.Workspace {
		http.Error(w, "bootstrap denied", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2048)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid bootstrap", http.StatusBadRequest)
		return
	}
	id, ticket := r.PostForm.Get("surfaceSessionId"), r.PostForm.Get("bootstrapTicket")
	if len(id) != 64 || len(ticket) != 64 {
		http.Error(w, "bootstrap denied", http.StatusForbidden)
		return
	}
	s.systemSurfaceMu.Lock()
	grant, found := s.systemSurfaceSessions[id]
	s.systemSurfaceMu.Unlock()
	if !found || !strings.EqualFold(grant.WorkspaceHost, strings.TrimPrefix(origins.Workspace, "https://")) || !constantTimeSurfaceSecret(grant.BootstrapTicket, ticket) || grant.CookieHash != "" || grant.RouteID == "" || !time.Now().Before(grant.ExpiresAt) {
		http.Error(w, "bootstrap denied", http.StatusForbidden)
		return
	}
	if _, ok, err := s.resolveSystemSurfaceEndpoint(r.Context(), grant); err != nil || !ok {
		http.Error(w, "service unavailable", http.StatusServiceUnavailable)
		return
	}
	secret, err := newScopedGrantID()
	if err != nil {
		http.Error(w, "bootstrap failed", http.StatusInternalServerError)
		return
	}
	s.systemSurfaceMu.Lock()
	original := grant
	current, still := s.systemSurfaceSessions[id]
	if still && current == original {
		grant.CookieHash = surfaceCookieHash(secret)
		grant.BootstrapTicket = "" // one use, even across concurrent requests
		s.systemSurfaceSessions[id] = grant
	}
	s.systemSurfaceMu.Unlock()
	if !still || current != original {
		http.Error(w, "bootstrap denied", http.StatusForbidden)
		return
	}
	route := systemSurfaceGatewayPrefix + "view/" + grant.RouteID + "/"
	http.SetCookie(w, &http.Cookie{Name: systemSurfaceCookie, Value: secret, Path: route, Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, Expires: time.Now().Add(12 * time.Hour)})
	w.Header().Set("Location", route)
	w.WriteHeader(http.StatusSeeOther)
}

// restrictedSurfaceDial never honors a proxy or a client-provided destination,
// and accepts only private Docker DNS results for the one pinned target.
func restrictedSurfaceDial(expected string) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		if network != "tcp" || address != expected {
			return nil, fmt.Errorf("unexpected service target")
		}
		host, port, err := net.SplitHostPort(expected)
		if err != nil {
			return nil, err
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		dialer := &net.Dialer{Timeout: 2 * time.Second, KeepAlive: 15 * time.Second}
		for _, ip := range ips {
			if !ip.IP.IsPrivate() {
				continue
			}
			conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(ip.IP.String(), port))
			if err == nil {
				return conn, nil
			}
		}
		return nil, fmt.Errorf("service target unavailable on private Docker network")
	}
}

func (s *Server) acquireSystemSurfaceWS(routeID string) bool {
	s.systemSurfaceWSMu.Lock()
	defer s.systemSurfaceWSMu.Unlock()
	if s.systemSurfaceWSCount == nil {
		s.systemSurfaceWSCount = map[string]int{}
	}
	if s.systemSurfaceWSCount[routeID] >= 8 {
		return false
	}
	s.systemSurfaceWSCount[routeID]++
	return true
}
func (s *Server) releaseSystemSurfaceWS(routeID string) {
	s.systemSurfaceWSMu.Lock()
	defer s.systemSurfaceWSMu.Unlock()
	if s.systemSurfaceWSCount[routeID] <= 1 {
		delete(s.systemSurfaceWSCount, routeID)
	} else {
		s.systemSurfaceWSCount[routeID]--
	}
}
