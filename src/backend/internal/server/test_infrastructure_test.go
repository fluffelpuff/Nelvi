package server

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nelvi/internal/bundle"
	"nelvi/internal/cluster"
	"nelvi/internal/config"
	"nelvi/internal/eventbus"
	"nelvi/internal/filestore"
	"nelvi/internal/filetransfer"
	"nelvi/internal/lockservice"
	"nelvi/internal/narstore"
	"nelvi/internal/persistence"
	"nelvi/internal/workspace"
)

func newTestServer(t *testing.T, cfg config.Config, repository persistence.Repository) (*Server, error) {
	t.Helper()
	if strings.TrimSpace(cfg.DistributionDir) == "" {
		cfg.DistributionDir = filepath.Join("..", "..", "..", "distributions", "nelvi")
	}
	if strings.TrimSpace(cfg.DataDir) == "" {
		cfg.DataDir = t.TempDir()
	}
	filesDir := strings.TrimSpace(cfg.FilesDir)
	if filesDir == "" {
		filesDir = filepath.Join(cfg.DataDir, "files")
	}
	blobs, err := filestore.NewLocalBlobStore(filepath.Join(filesDir, "blobs"))
	if err != nil {
		return nil, err
	}
	bundles, err := bundle.NewManager(cfg.BundleDir, cfg.DataDir)
	if err != nil {
		return nil, err
	}
	// Server tests historically used unpacked fixture directories. Production
	// no longer discovers those in 1.0 RC1, so tests import them through the
	// same validated managed installer used by real deployments.
	if err := installManagedFixtureBundles(cfg.BundleDir, bundles); err != nil {
		return nil, err
	}
	// Keep fixture bundles unassigned unless a test explicitly assigns them.
	// This preserves organization-boundary tests without reintroducing runtime
	// legacy discovery.
	if err := repository.InitializeOrganizationBundles(context.Background(), nil); err != nil {
		return nil, err
	}
	narComponents, err := narstore.New(filepath.Join(cfg.DataDir, "nar-store"))
	if err != nil {
		return nil, err
	}
	workspaceStore, err := workspace.OpenLocal(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	return New(cfg, Infrastructure{
		Persistence: repository,
		Workspace:   workspaceStore,
		Blobs:       blobs,
		Bundles:     bundles,
		NAR:         narComponents,
		Events:      eventbus.NewLocal(cfg.EventReplayCapacity),
		Locks:       lockservice.NewLocal(),
		Cluster:     cluster.NewLocal(),
		Node:        cluster.Node{ID: "test-core", Kind: cluster.NodeCore, Version: version},
		Transfers:   filetransfer.NewLocal(),
	})
}

func installManagedFixtureBundles(root string, manager *bundle.Manager) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		if _, err := os.Stat(filepath.Join(dir, "nelvi-bundle.json")); err != nil {
			continue
		}
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		err := filepath.WalkDir(dir, func(path string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				return nil
			}
			rel, err := filepath.Rel(dir, path)
			if err != nil {
				return err
			}
			w, err := zw.Create(filepath.ToSlash(rel))
			if err != nil {
				return err
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			_, err = w.Write(raw)
			return err
		})
		if err != nil {
			_ = zw.Close()
			return err
		}
		if err := zw.Close(); err != nil {
			return err
		}
		raw := buf.Bytes()
		sum := sha256.Sum256(raw)
		review, err := manager.PrepareFile(entry.Name()+".nelvi", bytes.NewReader(raw), int64(len(raw)), hex.EncodeToString(sum[:]))
		if err != nil {
			return err
		}
		if _, err := manager.Install(context.Background(), review.StageID, entry.Name()); err != nil {
			return err
		}
	}
	return nil
}
