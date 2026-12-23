package main

import (
	"context"
	"fmt"

	"nelvi/internal/config"
	"nelvi/internal/runtimeprovider"
)

func openConfiguredRuntimeProviderRegistry(cfg config.Config) (runtimeprovider.Registry, error) {
	policy, err := runtimeprovider.ParseNativeQuotaPolicy(cfg.NativeQuotaPolicy)
	if err != nil {
		return nil, err
	}
	backend := effectiveSharedBackend(cfg.ClusterBackend, cfg.PersistenceBackend)
	switch backend {
	case "local":
		return runtimeprovider.NewLocalWithQuota(policy), nil
	case "postgres", "postgresql":
		return runtimeprovider.NewPostgresWithQuota(context.Background(), cfg.PostgresDSN, cfg.PostgresPoolSize, policy)
	default:
		return nil, fmt.Errorf("unsupported runtime provider backend %q", backend)
	}
}
