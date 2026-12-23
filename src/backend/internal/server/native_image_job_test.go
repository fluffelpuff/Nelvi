package server

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nelvi/internal/config"
	"nelvi/internal/nar"
	"nelvi/internal/narstore"
	"nelvi/internal/protocol"
	"nelvi/internal/runtimeprovider"
	"nelvi/internal/store"
)

func TestNativePublisherImageJobSurvivesRequestCancellation(t *testing.T) {
	data := testStore(t)
	token := strings.Repeat("p", 32)
	s, err := newTestServer(t, config.Config{DataDir: t.TempDir(), BundleDir: t.TempDir(), EventReplayCapacity: 32, ServiceToken: token}, data)
	if err != nil {
		t.Fatal(err)
	}
	admin, ok := mustContextualUserRead(t, data, mustListUsers(t, data)[0].ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("missing admin")
	}
	source, err := s.repositories.Add("Native", "https://example.org/index.json")
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	spec := nar.NativeAppSpec{Image: "registry.example/editor@sha256:" + strings.Repeat("a", 64), ImageID: "sha256:" + strings.Repeat("b", 64), CPUMilli: 1000, MemoryMiB: 1024, PIDs: 256, Network: "none", Persistence: "none"}
	doc := nar.NewDocument(nar.FormatApp, "org.example.signed-native", "1.0.0", "Native")
	doc.Metadata.Publisher = "Publisher"
	doc.Permissions = []string{doc.ID + ".launch", "nelvi.runtime.use"}
	doc.App = &nar.AppSpec{Type: nar.AppTypeNativeLinux, Native: &spec, Targets: []string{"workspace"}, LaunchPermission: doc.Permissions[0], Windows: []nar.WindowDefinition{{ID: "main", Title: "Native", Initial: true}}}
	if err = nar.Sign(doc, priv, "native-key"); err != nil {
		t.Fatal(err)
	}
	raw, err := nar.Encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := narstore.InspectArtifact("native.napp", raw)
	if err != nil {
		t.Fatal(err)
	}
	if approved, err := s.approveNativeArtifactImages(context.Background(), preview, raw, source.ID); err != nil || len(approved) != 0 {
		t.Fatal("untrusted signature approved", approved, err)
	}
	if _, err = s.repositories.TrustKey(source.ID, "Publisher", "native-key", hex.EncodeToString(pub)); err != nil {
		t.Fatal(err)
	}
	approved, err := s.approveNativeArtifactImages(context.Background(), preview, raw, source.ID)
	if err != nil || approved[spec.Image] != spec.ImageID {
		t.Fatal("trusted image rejected", err)
	}
	authority := httptest.NewServer(http.HandlerFunc(s.handleNativeImageApproval))
	defer authority.Close()
	core := runtimeprovider.ControllerClient{CoreURL: authority.URL, Token: token}
	if pin, err := core.NativeImageApproval(context.Background(), spec.Image); err != nil || pin != spec.ImageID {
		t.Fatal("approval not served", pin, err)
	}
	wrong := runtimeprovider.ControllerClient{CoreURL: authority.URL, Token: strings.Repeat("x", 32)}
	if _, err = wrong.NativeImageApproval(context.Background(), spec.Image); err == nil {
		t.Fatal("unauthenticated approval accepted")
	}
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/native-images/retain" {
			_ = json.NewEncoder(w).Encode(map[string]bool{"retained": true})
			return
		}
		calls.Add(1)
		var got nar.NativeAppSpec
		if json.NewDecoder(r.Body).Decode(&got) != nil || got != spec {
			t.Error("unexpected spec")
			w.WriteHeader(400)
			return
		}
		time.Sleep(750 * time.Millisecond)
		_ = json.NewEncoder(w).Encode(map[string]string{"imageId": spec.ImageID})
	}))
	defer provider.Close()
	s.cfg.ServiceControllerURL = provider.URL
	s.cfg.ServiceControllerToken = token
	// Persist the job before the worker starts, then lose the initial request.
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	rc := &requestContext{Context: ctx, request: protocol.Request{ID: "native-test"}}
	err = s.awaitNativeImageJob(rc, admin, spec, spec.ImageID)
	pending, ok := err.(nativeImagePendingError)
	if !ok || pending.ID == "" {
		t.Fatal("durable job not returned", err)
	}
	snapshot, e := s.nativeImageReferenceSnapshot(context.Background())
	if e != nil || len(snapshot.Claims) != 1 || snapshot.Claims[0].ImageID != spec.ImageID {
		t.Fatal("retained prepare job not included", snapshot, e)
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() { s.workers.Run(stop); close(done) }()
	defer func() { close(stop); <-done }()
	retryCtx, retryCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer retryCancel()
	rc = &requestContext{Context: retryCtx, request: protocol.Request{ID: "native-test-retry"}}
	if err = s.awaitNativeImageJob(rc, admin, spec, spec.ImageID); err != nil {
		t.Fatal("job recovery failed", err)
	}
	job, ok := mustS1fGet(t, s.jobs, pending.ID)
	if !ok || job.State != store.JobSuccess || calls.Load() != 1 {
		t.Fatal("duplicate job execution", job.State, calls.Load())
	}
	record, ok, err := s.narStore.NativeImageApproval(spec.Image)
	if err != nil || !ok || record.Status != "ready" {
		t.Fatal("status not persisted", record, err)
	}
	if _, present, err := s.narStore.Get(doc.ID); err != nil || present {
		t.Fatal("preparation committed package unexpectedly", err)
	}
}
