// Command nelvi-smoke-server exists only for repository integration tests. It
// runs the production Core and File Service handlers on separate listeners while
// sharing local in-process persistence, transfers, blobs, events and cluster
// state. This preserves the RC6 split architecture without requiring Postgres,
// Redis or S3 for the WebSocket smoke test.
package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"nelvi/internal/buildinfo"
	"nelvi/internal/bundle"
	"nelvi/internal/cluster"
	"nelvi/internal/config"
	"nelvi/internal/eventbus"
	"nelvi/internal/filestore"
	"nelvi/internal/filetransfer"
	"nelvi/internal/lockservice"
	"nelvi/internal/narstore"
	"nelvi/internal/server"
	"nelvi/internal/store"
	"nelvi/internal/workspace"
)

func main() {
	cfg := config.Load()
	fileAddr := strings.TrimSpace(os.Getenv("NELVI_FILE_SERVICE_ADDR"))
	if fileAddr == "" {
		log.Fatal("NELVI_FILE_SERVICE_ADDR is required")
	}

	dataStore, _, err := store.Open(cfg.DataDir, cfg.BootstrapUser, cfg.BootstrapPassword, store.InstallationOptions{Edition: cfg.Edition, PrimaryOrganization: cfg.PrimaryOrganizationName})
	if err != nil {
		log.Fatalf("persistence: %v", err)
	}
	defer dataStore.Close()
	workspaceStore, err := workspace.OpenLocal(cfg.DataDir)
	if err != nil {
		log.Fatalf("workspace persistence: %v", err)
	}

	blobs, err := filestore.NewLocalBlobStore(filepath.Join(cfg.DataDir, "files", "blobs"))
	if err != nil {
		log.Fatalf("blobs: %v", err)
	}
	bundles, err := bundle.NewManager(cfg.BundleDir, cfg.DataDir)
	if err != nil {
		log.Fatalf("bundles: %v", err)
	}
	narComponents, err := narstore.New(cfg.NARStoreDir)
	if err != nil {
		log.Fatalf("nar: %v", err)
	}
	events := eventbus.NewLocal(cfg.EventReplayCapacity)
	defer events.Close()
	transfers := filetransfer.NewLocal()
	defer transfers.Close()
	clusterRegistry := cluster.NewLocal()
	defer clusterRegistry.Close()

	coreNode := cluster.Node{ID: "smoke-core", Kind: cluster.NodeCore, Version: buildinfo.Version, StartedAt: time.Now().UTC(), LastSeenAt: time.Now().UTC()}
	fileNode := cluster.Node{ID: "smoke-file-service", Kind: cluster.NodeFileService, Version: buildinfo.Version, StartedAt: time.Now().UTC(), LastSeenAt: time.Now().UTC(), Capabilities: []string{"file-data-plane"}}
	_ = clusterRegistry.Heartbeat(context.Background(), coreNode)
	_ = clusterRegistry.Heartbeat(context.Background(), fileNode)

	core, err := server.New(cfg, server.Infrastructure{
		Persistence: dataStore,
		Workspace:   workspaceStore,
		Blobs:       blobs,
		Bundles:     bundles,
		NAR:         narComponents,
		Events:      events,
		Locks:       lockservice.NewLocal(),
		Cluster:     clusterRegistry,
		Node:        coreNode,
		Transfers:   transfers,
	})
	if err != nil {
		log.Fatalf("core: %v", err)
	}

	fileCfg := cfg
	fileCfg.NodeKind = cluster.NodeFileService
	fileCfg.Addr = fileAddr
	fileService, err := server.NewFileService(fileCfg, server.Infrastructure{
		Persistence: dataStore,
		Blobs:       blobs,
		Events:      events,
		Cluster:     clusterRegistry,
		Node:        fileNode,
		Transfers:   transfers,
	})
	if err != nil {
		log.Fatalf("file service: %v", err)
	}

	coreHTTP := &http.Server{Addr: cfg.Addr, Handler: core.Handler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: cfg.HTTPMaxHeaderBytes}
	fileHTTP := &http.Server{Addr: fileAddr, Handler: fileService.Handler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: cfg.HTTPMaxHeaderBytes}
	coreStop := make(chan struct{})
	fileStop := make(chan struct{})
	go core.RunMaintenance(coreStop)
	go fileService.RunMaintenance(fileStop)
	go serve("core", coreHTTP)
	go serve("file-service", fileHTTP)

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	core.BeginShutdown()
	fileService.BeginShutdown()
	close(coreStop)
	close(fileStop)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = coreHTTP.Shutdown(ctx)
	_ = fileHTTP.Shutdown(ctx)
}

func serve(name string, srv *http.Server) {
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("%s: %v", name, err)
	}
}
