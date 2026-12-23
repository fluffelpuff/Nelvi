package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode"

	"nelvi/internal/cluster"
	"nelvi/internal/config"
	"nelvi/internal/filetransfer"
)

func openConfiguredCluster(cfg config.Config, version string) (cluster.Registry, cluster.Node, error) {
	backend := effectiveSharedBackend(cfg.ClusterBackend, cfg.PersistenceBackend)
	var registry cluster.Registry
	var err error
	switch backend {
	case "local":
		registry = cluster.NewLocal()
	case "postgres", "postgresql":
		registry, err = cluster.NewPostgres(context.Background(), cfg.PostgresDSN, cfg.PostgresPoolSize)
	default:
		return nil, cluster.Node{}, fmt.Errorf("unsupported NELVI_CLUSTER_BACKEND %q", cfg.ClusterBackend)
	}
	if err != nil {
		return nil, cluster.Node{}, err
	}
	kind := normalizedNodeKind(cfg.NodeKind)
	node := cluster.Node{ID: resolvedNodeID(cfg), Kind: kind, Version: version, Address: cfg.NodeAdvertiseAddr, StartedAt: time.Now().UTC(), LastSeenAt: time.Now().UTC(), Capabilities: nodeCapabilities(kind), Metadata: map[string]any{"persistence": cfg.PersistenceBackend, "eventBus": cfg.EventBusBackend, "blob": cfg.BlobBackend}}
	if err := registry.Heartbeat(context.Background(), node); err != nil {
		_ = registry.Close()
		return nil, cluster.Node{}, err
	}
	return registry, node, nil
}

func openConfiguredFileTransfers(cfg config.Config) (filetransfer.Registry, error) {
	backend := cfg.FileTransferBackend
	if backend == "" || backend == "auto" {
		backend = effectiveSharedBackend(cfg.ClusterBackend, cfg.PersistenceBackend)
	}
	switch backend {
	case "local":
		return filetransfer.NewLocal(), nil
	case "postgres", "postgresql":
		return filetransfer.NewPostgres(context.Background(), cfg.PostgresDSN, cfg.PostgresPoolSize)
	default:
		return nil, fmt.Errorf("unsupported NELVI_FILE_TRANSFER_BACKEND %q", cfg.FileTransferBackend)
	}
}

func effectiveSharedBackend(configured, persistence string) string {
	value := strings.ToLower(strings.TrimSpace(configured))
	if value == "" || value == "auto" {
		if p := strings.ToLower(strings.TrimSpace(persistence)); p == "postgres" || p == "postgresql" {
			return "postgres"
		}
		return "local"
	}
	return value
}

func normalizedNodeKind(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case cluster.NodeFileService:
		return cluster.NodeFileService
	case cluster.NodeWorker:
		return cluster.NodeWorker
	case cluster.NodeAppRuntime:
		return cluster.NodeAppRuntime
	case cluster.NodeSSHRuntime:
		return cluster.NodeSSHRuntime
	default:
		return cluster.NodeCore
	}
}

func nodeCapabilities(kind string) []string {
	switch kind {
	case cluster.NodeFileService:
		return []string{"file-data-plane"}
	case cluster.NodeWorker:
		return []string{"worker"}
	case cluster.NodeAppRuntime:
		return []string{"runtime-provider", "native-app-runtime"}
	case cluster.NodeSSHRuntime:
		return []string{"runtime-provider", "ssh-runtime"}
	default:
		return []string{"core-api", "event-consumer", "worker", "scheduler", "file-control-plane"}
	}
}

func resolvedNodeID(cfg config.Config) string {
	if value := sanitizeNodeID(cfg.NodeID); value != "" {
		return value
	}
	if hostname, err := os.Hostname(); err == nil {
		if value := sanitizeNodeID(hostname); value != "" {
			return normalizedNodeKind(cfg.NodeKind) + "-" + value
		}
	}
	raw := make([]byte, 8)
	_, _ = rand.Read(raw)
	return normalizedNodeKind(cfg.NodeKind) + "-" + hex.EncodeToString(raw)
}
func sanitizeNodeID(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range value {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-._")
}
