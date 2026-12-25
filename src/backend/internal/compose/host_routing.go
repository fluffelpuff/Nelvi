package compose

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"path"
	"strings"
	"time"

	"nelvi/internal/store"
)

type HostResolver interface {
	ResolveComposeHost(context.Context, string) (store.ComposeSite, bool, error)
	PublicComposePageByHost(context.Context, string, string) (store.ComposePublicPage, bool, error)
}

// RoutedPublicHandler is a read-only, fail-closed data plane. The shared
// Store exposes only immutable public snapshots here; no draft/admin route.
// X-Forwarded-Host is deliberately ignored (no implicit proxy trust).
func RoutedPublicHandler(root, version string, ready func() bool, resolver HostResolver, guest ...GuestViewResolver) http.Handler {
	guestLimiter := &guestViewLimiter{}
	submissionLimiter := &guestViewLimiter{limit: 5}
	var submission SubmissionClient
	var visitor *visitorHandler
	if len(guest) == 1 {
		if backend, ok := guest[0].(SubmissionClient); ok {
			submission = backend
		}
		if backend, ok := guest[0].(VisitorClient); ok {
			visitor = &visitorHandler{resolver: resolver, backend: backend, limiter: &guestViewLimiter{}}
		}
	}
	assets := PublicHandler(root, version, ready)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Every response, including early 404s, carries a restrictive baseline;
		// the asset handler replaces the CSP with the document policy.
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		if r.URL.Path == "/_nelvi/compose/healthz" || r.URL.Path == "/_nelvi/compose/readyz" {
			assets.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/_nelvi/compose/submission" {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			if r.Method != http.MethodPost {
				w.Header().Set("Allow", "POST")
				http.Error(w, "method not allowed", 405)
				return
			}
			host, e := store.CanonicalComposeHost(r.Host)
			if e != nil || resolver == nil || submission == nil {
				http.NotFound(w, r)
				return
			}
			if _, ok, readErr := resolver.ResolveComposeHost(r.Context(), host); readErr != nil {
				http.Error(w, "state unavailable", http.StatusServiceUnavailable)
				return
			} else if !ok {
				http.NotFound(w, r)
				return
			}
			// No CORS; custom header + strict Origin and Fetch Metadata require same-origin JS.
			if r.Header.Get("X-Nelvi-Compose-Form") != "1" || r.Header.Get("Origin") == "" || !visitorSameOrigin(r) || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
				http.Error(w, "forbidden", 403)
				return
			}
			if r.ContentLength > 16*1024 {
				http.Error(w, "too large", 413)
				return
			}
			remote, _, e := net.SplitHostPort(r.RemoteAddr)
			if e != nil {
				remote = r.RemoteAddr
			}
			if !submissionLimiter.allow(remote) {
				http.Error(w, "rate limited", 429)
				return
			}
			body, e := io.ReadAll(io.LimitReader(r.Body, 16*1024+1))
			if e != nil || len(body) > 16*1024 {
				http.Error(w, "too large", 413)
				return
			}
			var input struct {
				Path    string            `json:"path"`
				Slot    string            `json:"slot"`
				Values  map[string]string `json:"values"`
				Website string            `json:"website"`
			}
			d := json.NewDecoder(bytes.NewReader(body))
			d.DisallowUnknownFields()
			if d.Decode(&input) != nil || d.Decode(new(any)) != io.EOF || len(input.Path) > 1024 || len(input.Slot) > 128 || input.Values == nil {
				http.Error(w, "invalid form", 400)
				return
			}
			if input.Website != "" {
				w.WriteHeader(201)
				_, _ = w.Write([]byte(`{"ok":true}`))
				return
			} // honeypot: no storage
			page, ok, readErr := resolver.PublicComposePageByHost(r.Context(), host, input.Path)
			if readErr != nil {
				http.Error(w, "state unavailable", http.StatusServiceUnavailable)
				return
			}
			if !ok {
				http.NotFound(w, r)
				return
			}
			if !store.ValidComposeSubmissionForm(store.ComposeFormNode(page.Document.Nodes, input.Slot)) {
				http.NotFound(w, r)
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			defer cancel()
			if e := submission.SubmitComposeForm(ctx, host, input.Path, input.Slot, input.Values); e != nil {
				http.Error(w, "form could not be submitted", 503)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(201)
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		if strings.HasPrefix(r.URL.Path, "/_nelvi/compose/visitor/") {
			host, err := store.CanonicalComposeHost(r.Host)
			if err != nil || resolver == nil {
				http.NotFound(w, r)
				return
			}
			if _, ok, readErr := resolver.ResolveComposeHost(r.Context(), host); readErr != nil {
				http.Error(w, "state unavailable", http.StatusServiceUnavailable)
				return
			} else if !ok || visitor == nil {
				http.NotFound(w, r)
				return
			}
			visitor.serve(w, r, host)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			assets.ServeHTTP(w, r)
			return
		}
		host, err := store.CanonicalComposeHost(r.Host)
		if err != nil || resolver == nil {
			http.NotFound(w, r)
			return
		}
		if _, ok, readErr := resolver.ResolveComposeHost(r.Context(), host); readErr != nil {
			http.Error(w, "state unavailable", http.StatusServiceUnavailable)
			return
		} else if !ok {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/_nelvi/compose/guest-view.json" {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
			if len(guest) != 1 || guest[0] == nil || len(r.URL.Query()) != 2 || len(r.URL.Query()["path"]) != 1 || len(r.URL.Query()["slot"]) != 1 {
				http.NotFound(w, r)
				return
			}
			pagePath, slot := r.URL.Query().Get("path"), r.URL.Query().Get("slot")
			page, found, readErr := resolver.PublicComposePageByHost(r.Context(), host, pagePath)
			if readErr != nil {
				http.Error(w, "state unavailable", http.StatusServiceUnavailable)
				return
			}
			if !found {
				http.NotFound(w, r)
				return
			}
			if _, found = locatePublishedAppSlot(page, slot); !found {
				http.NotFound(w, r)
				return
			}
			remote, _, err := net.SplitHostPort(r.RemoteAddr)
			if err != nil {
				remote = r.RemoteAddr
			}
			if !guestLimiter.allow(remote) {
				http.Error(w, "rate limited", http.StatusTooManyRequests)
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
			defer cancel()
			result, err := guest[0].ResolveGuestView(ctx, host, pagePath, slot)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_, _ = w.Write(result)
			return
		}
		if r.URL.Path == "/_nelvi/compose/app-mount.json" {
			// An app reference inside a published document is not authorization.
			// This endpoint validates the *actual* active snapshot and slot,
			// then fails closed. Future authenticated grants must be issued
			// by the Core, with an independent visitor principal and scopes.
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
			w.Header().Set("Vary", "Cookie, Authorization")
			pathValues, slotValues := r.URL.Query()["path"], r.URL.Query()["slot"]
			if len(r.URL.Query()) != 2 || len(pathValues) != 1 || len(slotValues) != 1 {
				http.NotFound(w, r)
				return
			}
			page, ok, readErr := resolver.PublicComposePageByHost(r.Context(), host, pathValues[0])
			if readErr != nil {
				http.Error(w, "state unavailable", http.StatusServiceUnavailable)
				return
			}
			if !ok {
				http.NotFound(w, r)
				return
			}
			if _, ok = locatePublishedAppSlot(page, slotValues[0]); !ok {
				http.NotFound(w, r)
				return
			}
			// Published slot verification is not execution authorization.
			// Until an independent, Core-issued native runtime grant exists,
			// NEVER expose an app id, runner origin, token or executable URL.
			// These public booleans describe the admin's active, immutable
			// publication slot. They never disclose app IDs, identities or grants.
			// The signed NAR and Core still independently authorize each request.
			var guestConfigured, visitorConfigured bool
			if admission, supported := resolver.(interface {
				ResolvePublishedComposeAppAdmission(context.Context, string, string, string) (string, string, bool, bool, bool, error)
			}); supported {
				_, _, guest, visitor, published, readErr := admission.ResolvePublishedComposeAppAdmission(r.Context(), host, pathValues[0], slotValues[0])
				if readErr != nil {
					http.Error(w, "state unavailable", http.StatusServiceUnavailable)
					return
				}
				if published {
					guestConfigured, visitorConfigured = guest, visitor
				}
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":              "COMPOSE_NATIVE_APP_AUTH_REQUIRED",
				"guestConfigured":   guestConfigured,
				"visitorConfigured": visitorConfigured,
			})
			return
		}
		if r.URL.Path == "/_nelvi/compose/page.json" {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
			pagePath := r.URL.Query().Get("path")
			if pagePath == "" || len(r.URL.Query()["path"]) != 1 {
				http.NotFound(w, r)
				return
			}
			page, ok, readErr := resolver.PublicComposePageByHost(r.Context(), host, pagePath)
			if readErr != nil {
				http.Error(w, "state unavailable", http.StatusServiceUnavailable)
				return
			}
			if !ok {
				http.NotFound(w, r)
				return
			}
			if len(page.Program) == 0 {
				// The Core is still compiling the page, for example after an update.
				w.Header().Set("Retry-After", "2")
				http.Error(w, "page is being prepared", http.StatusServiceUnavailable)
				return
			}
			_ = json.NewEncoder(w).Encode(page)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/_nelvi/") || strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/ws") {
			http.NotFound(w, r)
			return
		}
		// Only routes in an immutable publication may reach the SPA shell.
		// Assets are read-only build files and only accessible for published hosts.
		_, hasHome, readErr := resolver.PublicComposePageByHost(r.Context(), host, "/")
		if readErr != nil {
			http.Error(w, "state unavailable", http.StatusServiceUnavailable)
			return
		}
		if !hasHome {
			http.NotFound(w, r)
			return
		}
		clean := path.Clean("/" + r.URL.Path)
		if clean != r.URL.Path {
			http.NotFound(w, r)
			return
		}
		if clean == "/index.html" {
			assets.ServeHTTP(w, r)
			return
		}
		// Static files must be in the public bundle and use known file extensions.
		// PublicHandler still denies dot-files, API and all unknown files.
		ext := strings.ToLower(path.Ext(clean))
		if ext == ".js" || ext == ".css" || ext == ".ico" || ext == ".svg" || ext == ".png" || ext == ".jpg" || ext == ".jpeg" || ext == ".webp" || ext == ".woff" || ext == ".woff2" {
			assets.ServeHTTP(w, r)
			return
		}
		if _, ok, readErr := resolver.PublicComposePageByHost(r.Context(), host, clean); readErr != nil {
			http.Error(w, "state unavailable", http.StatusServiceUnavailable)
			return
		} else if !ok {
			http.NotFound(w, r)
			return
		}
		// The Angular shell is served for each published route, not arbitrary paths.
		clone := r.Clone(r.Context())
		clone.URL.Path = "/index.html"
		clone.URL.RawPath = ""
		assets.ServeHTTP(w, clone)
	})
}
