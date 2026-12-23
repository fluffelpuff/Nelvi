// Nelvi Compose is an optional public data-plane process. Administrative
// actions stay exclusively in Nelvi Workspace and its Core authorization.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"nelvi/internal/buildinfo"
	"nelvi/internal/cluster"
	composeweb "nelvi/internal/compose"
	"nelvi/internal/postgresstate"
	"nelvi/internal/startup"
	"nelvi/internal/store"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	addr := env("NELVI_COMPOSE_ADDR", ":4300")
	root := env("NELVI_COMPOSE_PUBLIC_DIR", "/srv/nelvi-compose")
	advertise := env("NELVI_COMPOSE_ADVERTISE_ADDR", "http://localhost:4300")
	backend := strings.ToLower(env("NELVI_CLUSTER_BACKEND", "postgres"))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	// Do not crash-loop if the inner Docker engine starts Compose before
	// PostgreSQL is reachable. Each attempt is bounded and shutdown cancels it.
	dsn := strings.TrimSpace(os.Getenv("NELVI_POSTGRES_DSN"))
	var registry cluster.Registry
	var err error
	switch backend {
	case "local":
		registry = cluster.NewLocal()
	case "postgres", "postgresql":
		if dsn == "" {
			return errors.New("NELVI_POSTGRES_DSN is required")
		}
		registry, err = startup.Retry(ctx, "Compose cluster registry", 250*time.Millisecond, 5*time.Second, func() (cluster.Registry, error) {
			attempt, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			return cluster.NewPostgres(attempt, dsn, 4)
		})
	default:
		return fmt.Errorf("unsupported cluster backend %q", backend)
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("Compose cluster registry: %w", err)
	}
	defer registry.Close()
	hostname, err := os.Hostname()
	if err != nil {
		return err
	}
	nodeID := env("NELVI_COMPOSE_NODE_ID", "compose-"+hostname)
	if !safeNodeID(nodeID) {
		return fmt.Errorf("invalid Compose node ID")
	}
	if !strings.HasPrefix(advertise, "http://") && !strings.HasPrefix(advertise, "https://") {
		return fmt.Errorf("Compose advertise address must use http or https")
	}
	started := time.Now().UTC()
	var ready atomic.Bool
	beat := func() {
		c, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		err := registry.Heartbeat(c, cluster.Node{ID: nodeID, Kind: cluster.NodeCompose, Version: buildinfo.Version, Address: advertise, StartedAt: started, LastSeenAt: time.Now().UTC(), Capabilities: []string{"compose-public-web"}})
		ready.Store(err == nil)
		if err != nil {
			log.Printf("Compose cluster heartbeat failed: %v", err)
		}
	}
	beat()
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = registry.Remove(c, nodeID)
	}()
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				beat()
			}
		}
	}()
	// Read the same revisioned website/domain state as every Core node. The
	// public listener never exposes the store's administration methods.
	var hostResolver composeweb.HostResolver
	if backend == "postgres" || backend == "postgresql" {
		type routingState struct {
			backend  *postgresstate.Backend
			resolver *store.Store
		}
		state, err := startup.Retry(ctx, "Compose routing state", 250*time.Millisecond, 5*time.Second, func() (routingState, error) {
			attempt, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			stateBackend, e := postgresstate.OpenExisting(attempt, dsn, 3)
			if e != nil {
				return routingState{}, e
			}
			resolver, _, e := store.OpenWithBackend(stateBackend, "", "", "")
			if e != nil {
				_ = stateBackend.Close()
				return routingState{}, e
			}
			return routingState{stateBackend, resolver}, nil
		})
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("Compose routing state: %w", err)
		}
		defer state.backend.Close()
		hostResolver = state.resolver
	}
	// Only the Compose server knows the service credential; it is never sent
	// to public pages. An absent/weak token disables the guest view endpoint.
	var guestResolver composeweb.GuestViewResolver
	if token := strings.TrimSpace(os.Getenv("NELVI_SERVICE_TOKEN")); len(token) >= 32 {
		guestResolver = composeweb.CoreVisitorClient{CoreGuestViewClient: composeweb.CoreGuestViewClient{Endpoint: env("NELVI_COMPOSE_CORE_INTERNAL_URL", "http://nelvi-core:8080"), ServiceToken: token}}
	}
	server := &http.Server{Addr: addr, Handler: composeweb.RoutedPublicHandler(root, buildinfo.Version, ready.Load, hostResolver, guestResolver), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10}
	done := make(chan error, 1)
	go func() {
		log.Printf("Nelvi Compose %s listening on %s (node %s)", buildinfo.Version, addr, nodeID)
		done <- server.ListenAndServe()
	}()
	select {
	case err := <-done:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return server.Shutdown(shutdown)
	}
}
func env(k, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return fallback
}
func safeNodeID(v string) bool {
	if len(v) == 0 || len(v) > 128 {
		return false
	}
	for _, c := range v {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}
