package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"nelvi/internal/cluster"
	"nelvi/internal/config"
	"nelvi/internal/eventbus"
	"nelvi/internal/filestore"
	"nelvi/internal/filetransfer"
	"nelvi/internal/store"
)

type unhealthyEventBus struct{ eventbus.Bus }

func (b unhealthyEventBus) Health(context.Context) error { return errors.New("event bus unavailable") }

type unhealthyBlobStore struct{ filestore.BlobStore }

func (b unhealthyBlobStore) Health(context.Context) error {
	return errors.New("blob store unavailable")
}

func TestRC62HealthEndpointsAndShutdownSemantics(t *testing.T) {
	srv := openObservabilityTestServer(t, config.Config{})
	for _, path := range []string{"/health/live", "/health/ready", "/healthz", "/readyz"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status=%d body=%s", path, rec.Code, rec.Body.String())
		}
	}

	srv.BeginShutdown()
	readyReq := httptest.NewRequest(http.MethodGet, "/health/ready", nil)
	readyRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(readyRec, readyReq)
	if readyRec.Code != http.StatusServiceUnavailable || !strings.Contains(readyRec.Body.String(), "stopping") {
		t.Fatalf("ready during shutdown status=%d body=%s", readyRec.Code, readyRec.Body.String())
	}
	liveReq := httptest.NewRequest(http.MethodGet, "/health/live", nil)
	liveRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(liveRec, liveReq)
	if liveRec.Code != http.StatusOK || !strings.Contains(liveRec.Body.String(), "stopping") {
		t.Fatalf("live during shutdown status=%d body=%s", liveRec.Code, liveRec.Body.String())
	}
}

func TestRC62InternalServiceStatusRequiresServiceCredential(t *testing.T) {
	srv := openObservabilityTestServer(t, config.Config{ServiceToken: "0123456789abcdef0123456789abcdef"})

	req := httptest.NewRequest(http.MethodGet, "/_nelvi/internal/status", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing token status=%d body=%s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/_nelvi/internal/status", nil)
	req.Header.Set("Authorization", "NelviService 0123456789abcdef0123456789abcdef")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"role":"core"`) {
		t.Fatalf("authorized status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestRC62CoreReadinessStaysUpWhenOptionalEventBusIsDown(t *testing.T) {
	srv := openObservabilityTestServer(t, config.Config{})
	srv.eventBus = unhealthyEventBus{Bus: srv.eventBus}
	// RC6.49 readiness no longer probes dependencies. Rebuild the health baseline
	// after swapping the test dependency so the cached state is unavailable.
	srv.initializeHealthManager()
	req := httptest.NewRequest(http.MethodGet, "/health/ready", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected degraded core to remain ready, got %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"status":"degraded"`) || !strings.Contains(body, `"eventBus":{"status":"unavailable","required":false`) {
		t.Fatalf("degradation not reported: %s", body)
	}
}

func TestRC62FileServiceRequiresBlobDataPlane(t *testing.T) {
	data := t.TempDir()
	repo, _, err := store.Open(data, "admin", "test-password-123")
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	blobs, err := filestore.NewLocalBlobStore(filepath.Join(data, "blobs"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{NodeKind: cluster.NodeFileService, DataDir: data}
	srv, err := NewFileService(cfg, Infrastructure{
		Persistence: repo,
		Blobs:       unhealthyBlobStore{BlobStore: blobs},
		Events:      eventbus.NewLocal(32),
		Cluster:     cluster.NewLocal(),
		Node:        cluster.Node{ID: "file-test", Kind: cluster.NodeFileService, Version: version},
		Transfers:   filetransfer.NewLocal(),
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/health/ready", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"blobStore":{"status":"unavailable","required":true`) {
		t.Fatalf("expected hard file data-plane failure, got %d: %s", rec.Code, rec.Body.String())
	}
}

type countingEventBus struct {
	eventbus.Bus
	healthCalls atomic.Int64
}

func (b *countingEventBus) Health(ctx context.Context) error {
	b.healthCalls.Add(1)
	return b.Bus.Health(ctx)
}

func TestRC649ReadyUsesCachedHealthWithoutDependencyProbe(t *testing.T) {
	srv := openObservabilityTestServer(t, config.Config{})
	counted := &countingEventBus{Bus: srv.eventBus}
	srv.eventBus = counted
	srv.initializeHealthManager()
	baseline := counted.healthCalls.Load()
	if baseline != 1 {
		t.Fatalf("expected one initial event bus probe, got %d", baseline)
	}
	for i := 0; i < 5; i++ {
		req := httptest.NewRequest(http.MethodGet, "/health/ready", nil)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("ready status=%d body=%s", rec.Code, rec.Body.String())
		}
	}
	if got := counted.healthCalls.Load(); got != baseline {
		t.Fatalf("readiness triggered dependency probes: before=%d after=%d", baseline, got)
	}
}

func TestRC649ExplicitHealthProbeIsActiveAndAuthenticated(t *testing.T) {
	srv := openObservabilityTestServer(t, config.Config{ServiceToken: "0123456789abcdef0123456789abcdef"})
	counted := &countingEventBus{Bus: srv.eventBus}
	srv.eventBus = counted
	srv.initializeHealthManager()
	baseline := counted.healthCalls.Load()

	unauthorized := httptest.NewRequest(http.MethodPost, "/_nelvi/internal/health/probe", nil)
	unauthorizedRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(unauthorizedRec, unauthorized)
	if unauthorizedRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized probe status=%d", unauthorizedRec.Code)
	}
	if got := counted.healthCalls.Load(); got != baseline {
		t.Fatalf("unauthorized probe touched dependency: before=%d after=%d", baseline, got)
	}

	req := httptest.NewRequest(http.MethodPost, "/_nelvi/internal/health/probe", nil)
	req.Header.Set("Authorization", "NelviService 0123456789abcdef0123456789abcdef")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("authorized probe status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := counted.healthCalls.Load(); got != baseline+1 {
		t.Fatalf("explicit probe count=%d want=%d", got, baseline+1)
	}
}
