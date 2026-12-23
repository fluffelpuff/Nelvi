package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"nelvi/internal/buildinfo"
	"nelvi/internal/bundle"
	"nelvi/internal/cluster"
	"nelvi/internal/composepage"
	"nelvi/internal/config"
	"nelvi/internal/filetransfer"
	"nelvi/internal/lockservice"
	"nelvi/internal/narstore"
	"nelvi/internal/runtimeprovider"
	secretservice "nelvi/internal/secrets"
	"nelvi/internal/server"
	"nelvi/internal/store"
	"nelvi/internal/workspace"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "host-maintenance" {
		if err := runHostDeploymentCommand(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "schema" {
		if err := runSchemaCommand(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "backup" {
		if err := runBackupCommand(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "admin" {
		if err := runAdminCommand(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "secrets-keygen" {
		key, err := secretservice.GenerateMasterKey()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println(key)
		return
	}
	if len(os.Args) > 1 && os.Args[1] == composepage.SandboxCommand {
		fmt.Fprintln(os.Stderr, composepage.RunSandboxed(os.Args[2:]))
		os.Exit(1)
	}
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		if err := runHealthcheck(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	cfg := config.Load()
	if err := selectManagedDistribution(&cfg); err != nil {
		log.Fatalf("Nelvi distribution: %v", err)
	}
	if cfg.MetricsToken == "" && cfg.MetricsTokenFile != "" {
		raw, err := os.ReadFile(cfg.MetricsTokenFile)
		if err != nil {
			log.Fatalf("Nelvi metrics token file: %v", err)
		}
		cfg.MetricsToken = strings.TrimSpace(string(raw))
		if cfg.MetricsToken == "" {
			log.Fatalf("Nelvi metrics token file is empty")
		}
	}
	if cfg.ServiceToken != "" || cfg.ServiceTokenFile != "" {
		token, err := secretValue(cfg.ServiceToken, cfg.ServiceTokenFile)
		if err != nil {
			log.Fatalf("Nelvi service token: %v", err)
		}
		if len(token) < 32 {
			log.Fatalf("Nelvi service token must contain at least 32 characters")
		}
		cfg.ServiceToken = token
	}
	if cfg.UnsplashAccessKey == "" && cfg.UnsplashAccessKeyFile != "" {
		raw, err := os.ReadFile(cfg.UnsplashAccessKeyFile)
		if err != nil {
			log.Fatalf("Nelvi Unsplash access key file: %v", err)
		}
		cfg.UnsplashAccessKey = strings.TrimSpace(string(raw))
	}
	if cfg.BootstrapPassword == "" {
		if secretFile := strings.TrimSpace(os.Getenv("NELVI_BOOTSTRAP_PASSWORD_FILE")); secretFile != "" {
			raw, err := os.ReadFile(secretFile)
			if err != nil {
				log.Fatalf("Nelvi bootstrap password file: %v", err)
			}
			cfg.BootstrapPassword = strings.TrimSpace(string(raw))
			if cfg.BootstrapPassword == "" {
				log.Fatalf("Nelvi bootstrap password file is empty")
			}
		}
	}

	type persistenceStartup struct {
		store     *store.Store
		locks     lockservice.Service
		workspace workspace.Store
	}
	persistenceResult, err := retryStartup(context.Background(), "persistence", cfg.StartupRetryMinInterval, cfg.StartupRetryMaxInterval, func() (persistenceStartup, error) {
		dataStore, persistenceLocks, workspaceStore, openErr := openConfiguredPersistence(cfg)
		return persistenceStartup{store: dataStore, locks: persistenceLocks, workspace: workspaceStore}, openErr
	})
	if err != nil {
		log.Fatalf("Nelvi persistence: %v", err)
	}
	dataStore, persistenceLocks, workspaceStore := persistenceResult.store, persistenceResult.locks, persistenceResult.workspace
	defer dataStore.Close()

	// Both runtime roles need the shared file-data-plane dependencies. Everything
	// below the file-service branch is control-plane-only and is intentionally not
	// initialized by the file-service process.
	events, err := openConfiguredEventBus(cfg)
	if err != nil {
		log.Fatalf("Nelvi event bus: %v", err)
	}
	defer events.Close()
	type clusterStartup struct {
		registry cluster.Registry
		node     cluster.Node
	}
	clusterResult, err := retryStartup(context.Background(), "cluster registry", cfg.StartupRetryMinInterval, cfg.StartupRetryMaxInterval, func() (clusterStartup, error) {
		registry, node, openErr := openConfiguredCluster(cfg, buildinfo.Version)
		return clusterStartup{registry: registry, node: node}, openErr
	})
	if err != nil {
		log.Fatalf("Nelvi cluster registry: %v", err)
	}
	clusterRegistry, node := clusterResult.registry, clusterResult.node
	defer clusterRegistry.Close()
	transfers, err := retryStartup(context.Background(), "file transfer registry", cfg.StartupRetryMinInterval, cfg.StartupRetryMaxInterval, func() (filetransfer.Registry, error) {
		return openConfiguredFileTransfers(cfg)
	})
	if err != nil {
		log.Fatalf("Nelvi file transfer registry: %v", err)
	}
	defer transfers.Close()
	blobs, err := openConfiguredBlobStore(cfg)
	if err != nil {
		log.Fatalf("Nelvi blob store: %v", err)
	}

	if node.Kind == cluster.NodeFileService {
		app, err := server.NewFileService(cfg, server.Infrastructure{
			Persistence: dataStore,
			Blobs:       blobs,
			Events:      events,
			Cluster:     clusterRegistry,
			Node:        node,
			Transfers:   transfers,
		})
		if err != nil {
			log.Fatalf("Nelvi file service: %v", err)
		}
		server.LogStartup(cfg)
		runHTTPServer(cfg, app, false)
		return
	}

	runtimeRegistry, err := retryStartup(context.Background(), "runtime provider registry", cfg.StartupRetryMinInterval, cfg.StartupRetryMaxInterval, func() (runtimeprovider.Registry, error) {
		return openConfiguredRuntimeProviderRegistry(cfg)
	})
	if err != nil {
		log.Fatalf("Nelvi runtime provider registry: %v", err)
	}
	defer runtimeRegistry.Close()

	locks, err := openConfiguredLocks(cfg, persistenceLocks)
	if err != nil {
		log.Fatalf("Nelvi lock service: %v", err)
	}
	if closer, ok := locks.(interface{ Close() error }); ok {
		defer closer.Close()
	}

	var bundles *bundle.Manager
	if cfg.SafeMode || cfg.RecoveryMode {
		bundles, err = bundle.NewRecoveryManager(cfg.BundleDir, cfg.DataDir)
	} else {
		bundles, err = bundle.NewManager(cfg.BundleDir, cfg.DataDir)
	}
	if err != nil {
		log.Fatalf("Nelvi bundle store: %v", err)
	}
	narComponents, err := narstore.New(cfg.NARStoreDir)
	if err != nil {
		log.Fatalf("Nelvi NAR component store: %v", err)
	}
	jobs, err := openConfiguredJobQueue(cfg, dataStore, node.ID)
	if err != nil {
		log.Fatalf("Nelvi job queue: %v", err)
	}
	defer jobs.Close()

	dataStore.SetComposePageCompiler(&composepage.Compiler{})
	app, err := server.New(cfg, server.Infrastructure{
		Persistence: dataStore,
		Workspace:   workspaceStore,
		Blobs:       blobs,
		Bundles:     bundles,
		NAR:         narComponents,
		Events:      events,
		Locks:       locks,
		Jobs:        jobs,
		Cluster:     clusterRegistry,
		Node:        node,
		Transfers:   transfers,
		Runtime:     runtimeRegistry,
	})
	if err != nil {
		log.Fatalf("Nelvi core registry: %v", err)
	}
	server.LogStartup(cfg)
	go func() {
		// Published pages are compiled again after a change of the Nexa compiler.
		if err := dataStore.RefreshComposePrograms(context.Background()); err != nil {
			log.Printf("Nelvi Compose pages: %v", err)
		}
	}()
	runHTTPServer(cfg, app, true)
}

func runHTTPServer(cfg config.Config, app *server.Server, isCore bool) {
	httpServer := &http.Server{
		Addr:              cfg.Addr,
		Handler:           app.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       90 * time.Second,
		MaxHeaderBytes:    cfg.HTTPMaxHeaderBytes,
	}
	var hostServer *http.Server
	var adminServer *http.Server
	if isCore {
		if cfg.WorkspaceAdminAddr != "" {
			adminListener, err := net.Listen("tcp", cfg.WorkspaceAdminAddr)
			if err != nil {
				log.Fatalf("Nelvi Admin Workspace listener: %v", err)
			}
			adminServer = &http.Server{Handler: app.AdminWorkspaceHandler(), ReadHeaderTimeout: httpServer.ReadHeaderTimeout, IdleTimeout: httpServer.IdleTimeout, MaxHeaderBytes: httpServer.MaxHeaderBytes}
			go func() {
				if err := adminServer.Serve(adminListener); err != nil && !errors.Is(err, http.ErrServerClosed) {
					log.Fatalf("Nelvi Admin Workspace: %v", err)
				}
			}()
		}
		var hostListener net.Listener
		var hostCleanup func()
		var err error
		hostServer, hostListener, hostCleanup, err = app.StartHostDeploymentSocket()
		if err != nil {
			log.Fatalf("Nelvi host-only maintenance channel: %v", err)
		}
		defer hostCleanup()
		go func() {
			if err := hostServer.Serve(hostListener); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Printf("Nelvi host-only maintenance channel: %v", err)
			}
		}()
	}
	stopMaintenance := make(chan struct{})
	maintenanceDone := make(chan struct{})
	go func() {
		defer close(maintenanceDone)
		app.RunMaintenance(stopMaintenance)
	}()
	go func() {
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("Nelvi HTTP server: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	app.BeginShutdown()
	close(stopMaintenance)
	grace := cfg.ShutdownGracePeriod
	if grace <= 0 {
		grace = 20 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	if hostServer != nil {
		_ = hostServer.Shutdown(ctx)
	}
	if adminServer != nil {
		if err := adminServer.Shutdown(ctx); err != nil {
			_ = adminServer.Close()
		}
	}
	if err := httpServer.Shutdown(ctx); err != nil {
		_ = httpServer.Close()
	}
	// Hijacked WebSocket connections are outside http.Server; close them
	// explicitly so clients reconnect at once.
	app.CloseWebSockets()
	select {
	case <-maintenanceDone:
	case <-ctx.Done():
		log.Printf("Nelvi shutdown grace period exceeded; maintenance stopped after HTTP shutdown timeout")
	}
}

func runHealthcheck() error {
	url := os.Getenv("NELVI_HEALTHCHECK_URL")
	if url == "" {
		url = "http://127.0.0.1:8080/health/ready"
	}
	client := &http.Client{Timeout: 2 * time.Second}
	request, err := http.NewRequest(http.MethodHead, url, nil)
	if err != nil {
		return err
	}
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("Nelvi healthcheck: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("Nelvi healthcheck: HTTP %d", response.StatusCode)
	}
	return nil
}
