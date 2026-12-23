package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	backupsvc "nelvi/internal/backup"
	"nelvi/internal/buildinfo"
	"nelvi/internal/bundle"
	"nelvi/internal/config"
	"nelvi/internal/postgresstate"
	secretservice "nelvi/internal/secrets"
	"nelvi/internal/store"
	"nelvi/internal/workspace"
)

type recoverySnapshotTarget struct {
	cfg config.Config
	pg  *postgresstate.Backend
}

func openRecoverySnapshotTarget(cfg config.Config) (*recoverySnapshotTarget, error) {
	t := &recoverySnapshotTarget{cfg: cfg}
	switch strings.ToLower(strings.TrimSpace(cfg.PersistenceBackend)) {
	case "", "local":
		return t, nil
	case "postgres", "postgresql":
		pg, err := postgresstate.Open(context.Background(), cfg.PostgresDSN, cfg.PostgresPoolSize)
		if err != nil {
			return nil, err
		}
		t.pg = pg
		return t, nil
	default:
		return nil, fmt.Errorf("unsupported NELVI_PERSISTENCE_BACKEND %q", cfg.PersistenceBackend)
	}
}
func (t *recoverySnapshotTarget) Close() {
	if t.pg != nil {
		_ = t.pg.Close()
	}
}
func (t *recoverySnapshotTarget) ExportSnapshot(ctx context.Context) ([]byte, error) {
	if t.pg != nil {
		raw, found, _, err := t.pg.LoadVersioned(ctx)
		if err != nil {
			return nil, err
		}
		if !found {
			return nil, os.ErrNotExist
		}
		return raw, nil
	}
	return os.ReadFile(filepath.Join(t.cfg.DataDir, "nelvi-state.json"))
}
func (t *recoverySnapshotTarget) RestoreSnapshot(ctx context.Context, raw []byte) error {
	if err := store.ValidateSnapshot(raw); err != nil {
		return err
	}
	if t.pg != nil {
		guard, err := t.pg.AcquireState(ctx)
		if err != nil {
			return err
		}
		defer guard.Release()
		current, found, _, err := guard.LoadVersioned(ctx)
		if err != nil {
			return err
		}
		if !found {
			current = nil
		}
		raw, err = store.PrepareInstallationRestore(raw, current, t.cfg.Edition)
		if err != nil {
			return err
		}
		_, err = guard.SaveVersioned(ctx, raw)
		return err
	}
	if err := os.MkdirAll(t.cfg.DataDir, 0700); err != nil {
		return err
	}
	path := filepath.Join(t.cfg.DataDir, "nelvi-state.json")
	current, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	raw, err = store.PrepareInstallationRestore(raw, current, t.cfg.Edition)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(t.cfg.DataDir, ".nelvi-state-restore-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	if d, err := os.Open(t.cfg.DataDir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

func runBackupCommand(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: nelvi backup <create|verify|inspect|restore> ...")
	}
	cfg := config.Load()
	if cfg.BackupDir == "" {
		cfg.BackupDir = filepath.Join(cfg.DataDir, "backups")
	}
	switch args[0] {
	case "verify", "inspect":
		if len(args) != 2 {
			return fmt.Errorf("usage: nelvi backup %s <file>", args[0])
		}
		manifest, err := backupsvc.Verify(context.Background(), args[1])
		if err != nil {
			return err
		}
		fmt.Printf("backup: valid\nformat: %s v%d\nnelvi: %s\ncreated: %s\nstate: v%d\nblobs: %d\nworkspaces: %d\n", manifest.Format, manifest.Version, manifest.NelviVersion, manifest.CreatedAt.Format(time.RFC3339), manifest.StateVersion, manifest.BlobCount, manifest.WorkspaceSessionCount)
		if manifest.SecretsKeyFingerprint != "" {
			fmt.Printf("secrets-key-fingerprint: %s\n", manifest.SecretsKeyFingerprint)
		}
		return nil
	case "create":
		fs := flag.NewFlagSet("backup create", flag.ContinueOnError)
		out := fs.String("out", "", "destination .nelvi-backup file")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *out == "" && fs.NArg() > 0 {
			*out = fs.Arg(0)
		}
		if *out == "" {
			*out = filepath.Join(cfg.BackupDir, "nelvi-"+time.Now().UTC().Format("20060102T150405Z")+".nelvi-backup")
		}
		repo, _, workspaceStore, err := openConfiguredPersistence(cfg)
		if err != nil {
			return err
		}
		defer repo.Close()
		blobs, err := openConfiguredBlobStore(cfg)
		if err != nil {
			return err
		}
		bundles, err := bundle.NewManager(cfg.BundleDir, cfg.DataDir)
		if err != nil {
			return err
		}
		fingerprint, err := secretsKeyFingerprint(cfg)
		if err != nil {
			return err
		}
		workspaceBackup, workspaceClose, err := workspaceBackupTarget(cfg, workspaceStore, nil)
		if err != nil {
			return err
		}
		defer workspaceClose()
		mgr, err := backupsvc.NewWithWorkspace(repo, workspaceBackup, blobs, bundles, buildinfo.Version, fingerprint)
		if err != nil {
			return err
		}
		manifest, err := mgr.Create(context.Background(), *out)
		if err != nil {
			return err
		}
		fmt.Printf("backup created: %s\nentries: %d\nblobs: %d\nworkspaces: %d\n", *out, len(manifest.Entries), manifest.BlobCount, manifest.WorkspaceSessionCount)
		return nil
	case "restore":
		fs := flag.NewFlagSet("backup restore", flag.ContinueOnError)
		ignoreKey := fs.Bool("ignore-secrets-key", false, "restore even if configured secrets key fingerprint differs")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return errors.New("usage: nelvi backup restore [--ignore-secrets-key] <file>")
		}
		path := fs.Arg(0)
		manifest, err := backupsvc.Verify(context.Background(), path)
		if err != nil {
			return err
		}
		currentFingerprint, err := secretsKeyFingerprint(cfg)
		if err != nil {
			return err
		}
		if !*ignoreKey && manifest.SecretsKeyFingerprint != "" && currentFingerprint != manifest.SecretsKeyFingerprint {
			return fmt.Errorf("secrets master key does not match backup fingerprint %s", manifest.SecretsKeyFingerprint)
		}
		target, err := openRecoverySnapshotTarget(cfg)
		if err != nil {
			return err
		}
		defer target.Close()
		blobs, err := openConfiguredBlobStore(cfg)
		if err != nil {
			return err
		}
		bundles, err := bundle.NewRecoveryManager(cfg.BundleDir, cfg.DataDir)
		if err != nil {
			return err
		}
		workspaceBackup, workspaceClose, err := workspaceBackupTarget(cfg, nil, target.pg)
		if err != nil {
			return err
		}
		defer workspaceClose()
		mgr, err := backupsvc.NewWithWorkspace(target, workspaceBackup, blobs, bundles, buildinfo.Version, currentFingerprint)
		if err != nil {
			return err
		}
		if _, err := mgr.Restore(context.Background(), path); err != nil {
			return err
		}
		fmt.Printf("backup restored: %s\nrestart Nelvi before serving traffic\n", path)
		return nil
	default:
		return fmt.Errorf("unknown backup command %q", args[0])
	}
}

func workspaceBackupTarget(cfg config.Config, existing workspace.Store, existingPostgres *postgresstate.Backend) (workspace.BackupStore, func(), error) {
	if existing != nil {
		if backupStore, ok := existing.(workspace.BackupStore); ok {
			return backupStore, func() {}, nil
		}
		return nil, func() {}, errors.New("configured workspace store does not support backup")
	}
	if existingPostgres != nil {
		return existingPostgres, func() {}, nil
	}
	switch strings.ToLower(strings.TrimSpace(cfg.PersistenceBackend)) {
	case "", "local":
		store, err := workspace.OpenLocal(cfg.DataDir)
		if err != nil {
			return nil, func() {}, err
		}
		return store, func() {}, nil
	case "postgres", "postgresql":
		pg, err := postgresstate.Open(context.Background(), cfg.PostgresDSN, cfg.PostgresPoolSize)
		if err != nil {
			return nil, func() {}, err
		}
		return pg, func() { _ = pg.Close() }, nil
	default:
		return nil, func() {}, fmt.Errorf("unsupported NELVI_PERSISTENCE_BACKEND %q", cfg.PersistenceBackend)
	}
}

func secretsKeyFingerprint(cfg config.Config) (string, error) {
	key, configured, err := secretservice.LoadMasterKey(cfg.SecretsMasterKey, cfg.SecretsMasterKeyFile)
	if err != nil {
		return "", err
	}
	if !configured {
		return "", nil
	}
	sum := sha256.Sum256(key)
	for i := range key {
		key[i] = 0
	}
	return hex.EncodeToString(sum[:8]), nil
}
