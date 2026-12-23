package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"nelvi/internal/config"
	"nelvi/internal/distribution"
)

func TestDistributionBrandingRuntimeContract(t *testing.T) {
	root := t.TempDir()
	brandingDir := filepath.Join(root, "branding")
	if err := os.MkdirAll(brandingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	logo := []byte("runtime-logo")
	icon := []byte("runtime-icon")
	if err := os.WriteFile(filepath.Join(brandingDir, "logo.png"), logo, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(brandingDir, "icon.png"), icon, 0o644); err != nil {
		t.Fatal(err)
	}
	manifest := distribution.Manifest{
		Schema:  distribution.SchemaV1,
		ID:      "example.distro",
		Name:    "Example Distribution",
		Version: "1.0.0",
		Branding: distribution.Branding{
			ProductName: "Example OS",
			Logo:        "branding/logo.png",
			Icon:        "branding/icon.png",
			AccentColor: "#123456",
		},
		Defaults: distribution.Defaults{Theme: "dark", BackgroundColor: "#20242a", Wallpaper: "mesh"},
	}
	s := &Server{cfg: config.Config{DistributionDir: root}, distributionManifest: manifest}

	brand := s.distributionBranding()
	if brand["productName"] != "Example OS" || brand["accentColor"] != "#123456" || brand["organizationName"] != "" || brand["organizationLogoUrl"] != "" || brand["logoUrl"] != distributionAssetPrefix+"branding/logo.png" || brand["iconUrl"] != distributionAssetPrefix+"branding/icon.png" || brand["defaultTheme"] != "dark" || brand["defaultBackgroundColor"] != "#20242a" || brand["defaultWallpaperId"] != "mesh" {
		t.Fatalf("bootstrap branding does not use distribution base: %#v", brand)
	}

	rr := httptest.NewRecorder()
	s.handleDistributionBranding(rr, httptest.NewRequest(http.MethodGet, distributionBrandingEndpoint, nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("branding status = %d, body=%s", rr.Code, rr.Body.String())
	}
	var payload struct {
		Distribution struct {
			ID string `json:"id"`
		} `json:"distribution"`
		Branding     distribution.Branding `json:"branding"`
		Defaults     distribution.Defaults `json:"defaults"`
		AssetBaseURL string                `json:"assetBaseUrl"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Distribution.ID != "example.distro" || payload.Branding.ProductName != "Example OS" || payload.Defaults.Theme != "dark" || payload.Defaults.Wallpaper != "mesh" || payload.AssetBaseURL != distributionAssetPrefix {
		t.Fatalf("unexpected branding payload: %#v", payload)
	}

	assets := s.distributionBrandingAssetHandler()
	assetRR := httptest.NewRecorder()
	assets.ServeHTTP(assetRR, httptest.NewRequest(http.MethodGet, distributionAssetPrefix+"branding/logo.png", nil))
	if assetRR.Code != http.StatusOK || assetRR.Body.String() != string(logo) {
		t.Fatalf("logo asset status=%d body=%q", assetRR.Code, assetRR.Body.String())
	}
	if assetRR.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Fatalf("logo cache policy = %q", assetRR.Header().Get("Cache-Control"))
	}

	missingRR := httptest.NewRecorder()
	assets.ServeHTTP(missingRR, httptest.NewRequest(http.MethodGet, distributionAssetPrefix+"branding/not-selected.png", nil))
	if missingRR.Code != http.StatusNotFound {
		t.Fatalf("unselected branding asset status = %d, want 404", missingRR.Code)
	}
}
