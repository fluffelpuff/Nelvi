package main

import (
	"context"
	"fmt"
	"strings"

	"nelvi/internal/buildinfo"
	"nelvi/internal/cluster"
	"nelvi/internal/config"
	"nelvi/internal/lockservice"
	"nelvi/internal/postgresstate"
	"nelvi/internal/store"
	"nelvi/internal/workspace"
)

func openConfiguredPersistence(cfg config.Config) (*store.Store, lockservice.Service, workspace.Store, error) {
	artifact := buildinfo.Version
	if buildinfo.BuildMode == "DEV" {
		artifact += "-dev"
	}
	options := store.InstallationOptions{Edition: cfg.Edition, PrimaryOrganization: cfg.PrimaryOrganizationName, DomainIndependentAdmin: cfg.WorkspaceAdminAddr != "", DeploymentArtifact: artifact}
	switch strings.ToLower(strings.TrimSpace(cfg.PersistenceBackend)) {
	case "", "local":
		s, _, err := store.Open(cfg.DataDir, cfg.BootstrapUser, cfg.BootstrapPassword, options)
		if err != nil {
			return nil, nil, nil, err
		}
		if strings.EqualFold(strings.TrimSpace(cfg.NodeKind), cluster.NodeFileService) {
			return s, lockservice.NewLocal(), nil, nil
		}
		workspaces, err := workspace.OpenLocal(cfg.DataDir)
		if err != nil {
			_ = s.Close()
			return nil, nil, nil, err
		}
		return s, lockservice.NewLocal(), workspaces, nil
	case "postgres", "postgresql":
		open := postgresstate.Open
		if strings.EqualFold(strings.TrimSpace(cfg.NodeKind), cluster.NodeFileService) {
			open = postgresstate.OpenExisting
		}
		backend, err := open(context.Background(), cfg.PostgresDSN, cfg.PostgresPoolSize)
		if err != nil {
			return nil, nil, nil, err
		}
		s, _, err := store.OpenWithBackend(backend, cfg.DataDir, cfg.BootstrapUser, cfg.BootstrapPassword, options)
		if err != nil {
			_ = backend.Close()
			return nil, nil, nil, err
		}
		if strings.EqualFold(strings.TrimSpace(cfg.NodeKind), cluster.NodeFileService) {
			return s, backend, nil, nil
		}
		return s, backend, backend, nil
	default:
		return nil, nil, nil, fmt.Errorf("unsupported NELVI_PERSISTENCE_BACKEND %q", cfg.PersistenceBackend)
	}
}
