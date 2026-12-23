package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"nelvi/internal/config"
)

func TestUnsplashSearchUsesCoreCredentialAndLandscapeFilter(t *testing.T) {
	var gotAuth, gotPath, gotQuery string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"total": 1, "total_pages": 1,
			"results": []map[string]any{{
				"id": "photo-1", "width": 1920, "height": 1080, "color": "#123456",
				"urls":  map[string]string{"regular": "https://images.unsplash.com/photo-1", "small": "https://images.unsplash.com/photo-1-small", "thumb": "https://images.unsplash.com/photo-1-thumb"},
				"links": map[string]string{"html": "https://unsplash.com/photos/photo-1", "download_location": apiURL(r) + "/download/photo-1"},
				"user":  map[string]any{"name": "Photographer", "links": map[string]string{"html": "https://unsplash.com/@photographer"}},
			}},
		})
	}))
	defer api.Close()

	s := &Server{cfg: config.Config{UnsplashAccessKey: "core-only-key", UnsplashAPIURL: api.URL, UnsplashRequestTimeout: time.Second}}
	photos, total, pages, err := s.unsplashSearch(context.Background(), "mountains", 1, 18)
	if err != nil {
		t.Fatalf("search failed: %v", err)
	}
	if total != 1 || pages != 1 || len(photos) != 1 || photos[0].ID != "photo-1" {
		t.Fatalf("unexpected search result: total=%d pages=%d photos=%+v", total, pages, photos)
	}
	if gotAuth != "Client-ID core-only-key" {
		t.Fatalf("credential header mismatch: %q", gotAuth)
	}
	if gotPath != "/search/photos" {
		t.Fatalf("path mismatch: %q", gotPath)
	}
	values, _ := url.ParseQuery(gotQuery)
	if values.Get("query") != "mountains" || values.Get("orientation") != "landscape" || values.Get("content_filter") != "high" {
		t.Fatalf("unexpected query: %s", gotQuery)
	}
}

func TestUnsplashDownloadTrackingIsPinnedToConfiguredAPIOrigin(t *testing.T) {
	tracked := 0
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tracked++
		w.WriteHeader(http.StatusOK)
	}))
	defer api.Close()
	s := &Server{cfg: config.Config{UnsplashAccessKey: "core-only-key", UnsplashAPIURL: api.URL, UnsplashRequestTimeout: time.Second}}
	if err := s.unsplashTrackDownload(context.Background(), api.URL+"/photos/photo-1/download"); err != nil {
		t.Fatalf("tracking failed: %v", err)
	}
	if tracked != 1 {
		t.Fatalf("tracking request count=%d", tracked)
	}
	if err := s.unsplashTrackDownload(context.Background(), "https://example.com/steal"); err == nil {
		t.Fatal("cross-origin download location must be rejected")
	}
}

func TestUnsplashAttributionAddsReferralUTM(t *testing.T) {
	result := withUnsplashUTM("https://unsplash.com/@photographer?existing=1")
	if !strings.Contains(result, "utm_source=nelvi_workspace") || !strings.Contains(result, "utm_medium=referral") || !strings.Contains(result, "existing=1") {
		t.Fatalf("unexpected attribution URL: %s", result)
	}
}

func apiURL(r *http.Request) string { return "http://" + r.Host }
