package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

func dispatchOrganizationTest(t *testing.T, s *Server, user store.PublicUser, method string, params any) protocol.Response {
	t.Helper()
	raw, _ := json.Marshal(params)
	rc := &requestContext{Context: context.Background(), server: s, client: &client{clientName: "test", clientInfo: protocol.ClientInfo{Name: "test", Version: "1", Kind: "web"}}, request: protocol.Request{ID: "organization-test", Method: method, Params: raw}, traceID: "trace", startedAt: time.Now().UTC()}
	result, handled := s.dispatchOrganizations(rc, user)
	if !handled {
		t.Fatalf("method %s not handled", method)
	}
	return result.response
}

func uploadOrganizationLogo(t *testing.T, s *Server, admin store.PublicUser) string {
	t.Helper()
	// 1x1 transparent PNG.
	content := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01, 0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4, 0x89, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x44, 0x41, 0x54, 0x08, 0xd7, 0x63, 0xf8, 0xcf, 0xc0, 0xf0, 0x1f, 0x00, 0x05, 0x00, 0x01, 0xff, 0x89, 0x99, 0x3d, 0x1d, 0x00, 0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae, 0x42, 0x60, 0x82}
	digest := sha256.Sum256(content)
	start := dispatchFileTest(t, s, admin, "files.upload.create", map[string]any{"scope": "temp", "path": "organization-logo.png", "size": len(content), "sha256": hex.EncodeToString(digest[:])})
	if !start.OK {
		t.Fatalf("upload ticket failed: %#v error=%+v", start, start.Error)
	}
	token := start.Result.(map[string]any)["transferToken"].(string)
	req := httptest.NewRequest(http.MethodPut, "/_nelvi/files/upload", bytes.NewReader(content))
	req.Header.Set("Authorization", "NelviFile "+token)
	rr := httptest.NewRecorder()
	s.fileDataHandler().ServeHTTP(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("logo upload=%d %s", rr.Code, rr.Body.String())
	}
	var created map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	return created["id"].(string)
}

func TestOrganizationBrandingOverlaysDistributionWithoutReplacingProductIdentity(t *testing.T) {
	s, dataStore, admin := fileTestServer(t)
	logoID := uploadOrganizationLogo(t, s, admin)

	response := dispatchOrganizationTest(t, s, admin, "organizations.branding.update", map[string]any{
		"accentColor": "#123456", "backgroundColor": "#234567", "logoFileId": logoID,
	})
	if !response.OK {
		t.Fatalf("branding update failed: %#v error=%+v", response, response.Error)
	}
	saved, ok := mustS1eFileByID(t, dataStore, logoID)
	if !ok || saved.Temporary || saved.ExpiresAt != nil || saved.Scope != store.FileScopeShared {
		t.Fatalf("organization logo was not promoted to durable storage: %#v", saved)
	}

	brand := mustEffectiveBrandingRead(t, s, admin)
	if brand["productName"] != s.distributionManifest.Branding.ProductName || brand["logoUrl"] != distributionAssetPrefix+s.distributionManifest.Branding.Logo || brand["iconUrl"] != distributionAssetPrefix+s.distributionManifest.Branding.Icon {
		t.Fatalf("organization branding replaced distribution identity: %#v", brand)
	}
	if brand["organizationName"] != "Default" || brand["accentColor"] != "#123456" || brand["defaultBackgroundColor"] != "#234567" {
		t.Fatalf("organization overlay not applied: %#v", brand)
	}
	logoURL, _ := brand["organizationLogoUrl"].(string)
	if !strings.HasPrefix(logoURL, "data:image/png;base64,") {
		t.Fatalf("organization logo is not exposed as an inline small-logo asset: %q", logoURL)
	}
	if got := mustS1fUserSettingsFor(t, s, admin).BackgroundColor; got != "#234567" {
		t.Fatalf("organization background should be the user default, got %q", got)
	}
	if _, err := s.updateUserSettingsFor(context.Background(), admin, "", "#abcdef", ""); err != nil {
		t.Fatal(err)
	}
	if got := mustS1fUserSettingsFor(t, s, admin).BackgroundColor; got != "#abcdef" {
		t.Fatalf("user background must override organization background, got %q", got)
	}

	response = dispatchOrganizationTest(t, s, admin, "organizations.branding.update", map[string]any{
		"accentColor": "", "backgroundColor": "", "clearLogo": true,
	})
	if !response.OK {
		t.Fatalf("branding clear failed: %#v error=%+v", response, response.Error)
	}
	brand = mustEffectiveBrandingRead(t, s, admin)
	if brand["accentColor"] != s.distributionManifest.Branding.AccentColor || brand["defaultBackgroundColor"] != s.distributionManifest.Defaults.BackgroundColor || brand["organizationLogoUrl"] != "" {
		t.Fatalf("cleared organization branding did not fall back to distribution: %#v", brand)
	}
	if _, ok := mustS1eFileByID(t, dataStore, logoID); ok {
		t.Fatal("replaced organization logo metadata was not removed")
	}
}

func TestOrganizationBrandingRejectsInvalidColors(t *testing.T) {
	s, _, admin := fileTestServer(t)
	response := dispatchOrganizationTest(t, s, admin, "organizations.branding.update", map[string]any{"accentColor": "red"})
	if response.OK || response.Error == nil || response.Error.Code != "ORGANIZATION_BRANDING_INVALID" {
		t.Fatalf("invalid organization accent accepted: %#v", response)
	}
}
