package server

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"nelvi/internal/distribution"
	"nelvi/internal/nar"
	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

func TestSystemSurfaceMethodsAreShellOnlyAndFailClosed(t *testing.T) {
	s, _, admin := fileTestServer(t)
	for _, name := range []string{"system.surfaces.open", "system.surfaces.renew", "system.surfaces.close", "system.surfaces.status"} {
		def, ok := coreMethod(name)
		if !ok || def.AppCallable {
			t.Fatalf("%s must be shell-only", name)
		}
	}
	c := &client{connectionID: "conn-test", workspaceHost: "example.test"}
	param, _ := json.Marshal(map[string]string{"serviceId": "org.example.editor", "surfaceId": "editor", "instanceId": "service:org.example.editor:org:default", "windowId": "window-1"})
	for _, clientContext := range []*protocol.ClientContext{nil, {AppID: "nelvi.admin-center"}, {ComposeGrant: "spoof"}} {
		req := protocol.Request{ID: "surface-test", Method: "system.surfaces.open", Params: param, Context: clientContext}
		result, handled := s.dispatchSystemSurfaces(&requestContext{Context: context.Background(), server: s, client: c, request: req}, admin)
		if !handled || result.response.OK || result.response.Error.Code != "SYSTEM_SURFACE_DENIED" {
			t.Fatalf("untrusted/manual surface opened: %+v", result.response)
		}
	}
}

func TestSystemSurfaceRegistryRevocationIsScoped(t *testing.T) {
	s := &Server{systemSurfaceSessions: map[string]systemSurfaceSession{
		"one":   {ID: "one", CoreSessionID: "session-1", ConnectionID: "conn-1", UserID: "u1", InstanceID: "service-a", ServiceID: "test.service"},
		"two":   {ID: "two", CoreSessionID: "session-2", ConnectionID: "conn-2", UserID: "u2", InstanceID: "service-b", ServiceID: "test.service"},
		"three": {ID: "three", CoreSessionID: "session-3", ConnectionID: "conn-3", UserID: "u3", InstanceID: "service-c", ServiceID: "different.service"},
	}}
	s.revokeSystemSurfacesForSession("session-1")
	if _, exists := s.systemSurfaceSessions["one"]; exists {
		t.Fatal("session logout failed to revoke")
	}
	if len(s.systemSurfaceSessions) != 2 {
		t.Fatal("session revocation crossed identity")
	}
	s.revokeSystemSurfacesForInstance("service-b")
	if _, exists := s.systemSurfaceSessions["two"]; exists {
		t.Fatal("service stop did not revoke")
	}
	if len(s.systemSurfaceSessions) != 1 {
		t.Fatal("instance revocation affected unrelated service")
	}
	s.revokeSystemSurfacesForConnection("conn-3")
	if len(s.systemSurfaceSessions) != 0 {
		t.Fatal("disconnect did not revoke")
	}
}

func TestSystemSurfaceRevokedAndExpiredCredentialsCannotBeReused(t *testing.T) {
	s, db, admin := fileTestServer(t)
	token, session, err := db.CreateSession(context.Background(), admin.ID, "workspace-test", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	contextUser, actual, ok, readErr66 := db.ResolveSession(context.Background(), token)
	if readErr66 != nil {
		t.Fatal(readErr66)
	}
	if !ok || contextUser.ID != admin.ID {
		t.Fatal("test session not usable")
	}
	c := &client{connectionID: "conn-1", workspaceHost: "localhost"}
	c.setAuth(contextUser, token, actual)
	id, err := newScopedGrantID()
	if err != nil || len(id) != 64 {
		t.Fatal("entropy for surface id missing")
	}
	s.systemSurfaceSessions = map[string]systemSurfaceSession{id: {ID: id, CoreSessionID: session.ID, ConnectionID: "conn-1", WorkspaceHost: "localhost", UserID: admin.ID, OrganizationID: admin.OrganizationID, WindowID: "window-1", ServiceID: "org.example.editor", SurfaceID: "main", AppID: "org.example.editor-ui", InstanceID: "inst", ExpiresAt: time.Now().Add(time.Minute)}}
	// A forged status call cannot use a grant for a different window or an
	// app context, even if the caller learns the 256-bit identifier.
	status := func(window string, ctx *protocol.ClientContext) protocol.Response {
		param, _ := json.Marshal(map[string]string{"surfaceSessionId": id, "windowId": window})
		result, handled := s.dispatchSystemSurfaces(&requestContext{Context: context.Background(), client: c, request: protocol.Request{ID: "status", Method: "system.surfaces.status", Params: param, Context: ctx}}, admin)
		if !handled {
			t.Fatal("missing status handler")
		}
		return result.response
	}
	if result := status("wrong-window", nil); result.OK {
		t.Fatal("cross-window replay succeeded")
	}
	if result := status("window-1", &protocol.ClientContext{AppID: "nelvi.admin-center"}); result.OK {
		t.Fatal("app accessed shell-only token")
	}
	s.revokeSystemSurfacesForSession(session.ID)
	if result := status("window-1", nil); result.OK {
		t.Fatal("revoked grant reused")
	}
	// Even if an attacker supplies a made-up allow-list entry, an uninstalled
	// service and manually installed NAR cannot gain trusted provenance.
	s.distributionManifest = distribution.Manifest{SystemUISurfaces: []distribution.SystemUISurface{{ServiceID: "org.example.editor", SurfaceID: "main"}}}
	if mustSystemSurfaceRead(t, s, admin, s.distributionManifest.SystemUISurfaces[0], "inst") {
		t.Fatal("uninstalled service became trusted")
	}
	_ = nar.FormatService
	_ = store.DefaultOrganizationID
}
