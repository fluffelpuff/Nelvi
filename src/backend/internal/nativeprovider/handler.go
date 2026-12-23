// Package nativeprovider implements the common Core-to-Native provider endpoint.
package nativeprovider

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"io"
	"log"
	"nelvi/internal/runtimeprovider"
	"net/http"
	"strings"
)

type Backend interface {
	NativeFixtureCreate(context.Context, runtimeprovider.Session) (runtimeprovider.ProviderResponse, error)
	NativeFixtureAction(context.Context, string, runtimeprovider.ActionRequest) (runtimeprovider.ProviderResponse, error)
}
type Handler struct {
	Token, ID  string
	Controller Backend
	Installed  bool
	Registered bool
}

func (p Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if len(p.Token) < 32 || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("NelviService "+p.Token)) != 1 {
		http.Error(w, "unauthorized", 401)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/stream") {
		p.stream(w, r)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", 405)
		return
	}
	const root = "/_nelvi/runtime/v1/sessions"
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	decoder.DisallowUnknownFields()
	var reply runtimeprovider.ProviderResponse
	var err error
	if r.URL.Path == root+"/inventory" {
		backend, ok := p.Controller.(interface {
			NativeInventory(context.Context) ([]runtimeprovider.NativeContainerIdentity, error)
		})
		var empty struct{}
		if !p.Installed || !p.Registered || !ok || decoder.Decode(&empty) != nil || decoder.Decode(new(any)) != io.EOF {
			http.Error(w, "native inventory unavailable", 400)
			return
		}
		var inventory []runtimeprovider.NativeContainerIdentity
		inventory, err = backend.NativeInventory(r.Context())
		if err == nil {
			reply.NativeInventory = &inventory
		}
	} else if r.URL.Path == root {
		var s runtimeprovider.Session
		if decoder.Decode(&s) != nil || decoder.Decode(new(any)) != io.EOF || s.ProviderID != p.ID || s.RuntimeKind != "native-linux" || (p.Installed && (s.Native == nil || s.AppID == "org.nelvi.dev.native-fixture")) || (!p.Installed && (s.Native != nil || s.AppID != "org.nelvi.dev.native-fixture")) {
			http.Error(w, "invalid native fixture session", 400)
			return
		}
		reply, err = p.Controller.NativeFixtureCreate(r.Context(), s)
	} else if strings.HasPrefix(r.URL.Path, root+"/") {
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, root+"/"), "/")
		if len(parts) != 2 || parts[1] != "actions" {
			http.NotFound(w, r)
			return
		}
		var in runtimeprovider.ActionRequest
		if decoder.Decode(&in) != nil || decoder.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid action", 400)
			return
		}
		if in.Action == runtimeprovider.NativeEgressActivationAction && (!p.Registered || in.NativeSession == nil || in.NativeSession.ProviderID != p.ID || in.NativeSession.ID != parts[0]) {
			http.Error(w, "invalid native egress activation", 400)
			return
		}
		if in.NativeSession != nil && (!p.Installed || !p.Registered || in.NativeSession.ProviderID != p.ID || in.NativeSession.ID != parts[0] || in.NativeOrphan != nil) {
			http.Error(w, "invalid session binding", 400)
			return
		}
		if in.NativeOrphan != nil && (!p.Installed || !p.Registered || in.Action != "terminate" || in.NativeOrphan.SessionID != parts[0]) {
			http.Error(w, "invalid orphan binding", 400)
			return
		}
		reply, err = p.Controller.NativeFixtureAction(r.Context(), parts[0], in)
	} else {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		log.Printf("native fixture operation failed: %v", err)
		w.WriteHeader(503)
		reply = runtimeprovider.ProviderResponse{Error: "native fixture operation failed; see runtime logs"}
	}
	_ = json.NewEncoder(w).Encode(reply)
}

// Private Core-to-provider stream. No browser credentials or arbitrary target.
func (p Handler) stream(w http.ResponseWriter, r *http.Request) {
	const prefix = "/_nelvi/runtime/v1/sessions/"
	id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, prefix), "/stream")
	if !strings.HasPrefix(r.URL.Path, prefix) || !runtimeprovider.ValidNativeStreamID(id) || !runtimeprovider.NativeStreamUpgrade(r) || r.Header.Get("Origin") != "" {
		http.Error(w, "invalid private native stream", 400)
		return
	}
	c, ok := p.Controller.(interface {
		NativeFixtureStream(http.ResponseWriter, *http.Request, string)
	})
	if !ok {
		http.Error(w, "native stream unavailable", 503)
		return
	}
	c.NativeFixtureStream(w, r, id)
}
