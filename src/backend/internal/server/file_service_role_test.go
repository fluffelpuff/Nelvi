package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"nelvi/internal/cluster"
	"nelvi/internal/config"
	"nelvi/internal/eventbus"
	"nelvi/internal/filestore"
	"nelvi/internal/filetransfer"
)

func TestNewFileServiceDoesNotRequireControlPlaneInfrastructure(t *testing.T) {
	dataStore := testStore(t)
	blobs, err := filestore.NewLocalBlobStore(filepath.Join(t.TempDir(), "blobs"))
	if err != nil {
		t.Fatal(err)
	}
	app, err := NewFileService(config.Config{NodeKind: cluster.NodeFileService, EventReplayCapacity: 16}, Infrastructure{
		Persistence: dataStore,
		Blobs:       blobs,
		Events:      eventbus.NewLocal(16),
		Cluster:     cluster.NewLocal(),
		Node:        cluster.Node{ID: "file-test", Kind: cluster.NodeFileService, Version: version},
		Transfers:   filetransfer.NewLocal(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if app.installer != nil || app.narStore != nil || app.locks != nil || app.jobs != nil || app.workers != nil || app.services != nil || app.repositories != nil {
		t.Fatal("file service initialized control-plane-only infrastructure")
	}

	rr := httptest.NewRecorder()
	app.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/ws", nil))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("file-service /ws status = %d, want 404", rr.Code)
	}
}

func TestFileServiceHeartbeatDoesNotRequireControlPlaneInfrastructure(t *testing.T) {
	dataStore := testStore(t)
	blobs, err := filestore.NewLocalBlobStore(filepath.Join(t.TempDir(), "blobs"))
	if err != nil {
		t.Fatal(err)
	}
	registry := cluster.NewLocal()
	app, err := NewFileService(config.Config{NodeKind: cluster.NodeFileService, EventReplayCapacity: 16}, Infrastructure{
		Persistence: dataStore,
		Blobs:       blobs,
		Events:      eventbus.NewLocal(16),
		Cluster:     registry,
		Node:        cluster.Node{ID: "file-heartbeat-test", Kind: cluster.NodeFileService, Version: version},
		Transfers:   filetransfer.NewLocal(),
	})
	if err != nil {
		t.Fatal(err)
	}

	// This used to panic because heartbeat metadata unconditionally dereferenced
	// the core-only job queue and lock service.
	app.heartbeatNode()
	nodes, err := registry.List(context.Background(), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 1 {
		t.Fatalf("heartbeat nodes = %d, want 1", len(nodes))
	}
	metadata := nodes[0].Metadata
	if metadata["dataPlane"] != "files" || metadata["blob"] == nil || metadata["fileTransfers"] == nil {
		t.Fatalf("file-service heartbeat metadata = %#v", metadata)
	}
	if _, ok := metadata["jobQueue"]; ok {
		t.Fatalf("file-service heartbeat must not advertise jobQueue: %#v", metadata)
	}
	if _, ok := metadata["locks"]; ok {
		t.Fatalf("file-service heartbeat must not advertise locks: %#v", metadata)
	}

	// RunMaintenance performs an immediate heartbeat before entering the role loop.
	// A pre-closed stop channel makes the test deterministic and also exercises the
	// lock-free cluster cleanup path used by the file data plane.
	stop := make(chan struct{})
	close(stop)
	app.RunMaintenance(stop)
}
