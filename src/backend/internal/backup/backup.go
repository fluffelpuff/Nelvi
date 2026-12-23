package backup

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"nelvi/internal/bundle"
	"nelvi/internal/filestore"
	"nelvi/internal/store"
	"nelvi/internal/workspace"
)

const (
	FormatVersion         = 1
	CompatibilityBaseline = "nelvi-1.0"
)

type Entry struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

type Manifest struct {
	Format                string    `json:"format"`
	Version               int       `json:"version"`
	CompatibilityBaseline string    `json:"compatibilityBaseline"`
	NelviVersion          string    `json:"nelviVersion"`
	CreatedAt             time.Time `json:"createdAt"`
	StateVersion          int       `json:"stateVersion"`
	BlobBackend           string    `json:"blobBackend"`
	SecretsEncrypted      bool      `json:"secretsEncrypted"`
	SecretsKeyFingerprint string    `json:"secretsKeyFingerprint,omitempty"`
	Entries               []Entry   `json:"entries"`
	BlobCount             int       `json:"blobCount"`
	WorkspaceSessionCount int       `json:"workspaceSessionCount,omitempty"`
}

type SnapshotStore interface {
	ExportSnapshot(context.Context) ([]byte, error)
	RestoreSnapshot(context.Context, []byte) error
}

type Manager struct {
	repo           SnapshotStore
	workspaces     workspace.BackupStore
	blobs          filestore.BlobStore
	bundles        bundle.Store
	nelviVersion   string
	keyFingerprint string
}

func New(repo SnapshotStore, blobs filestore.BlobStore, bundles bundle.Store, nelviVersion, keyFingerprint string) (*Manager, error) {
	return NewWithWorkspace(repo, nil, blobs, bundles, nelviVersion, keyFingerprint)
}

func NewWithWorkspace(repo SnapshotStore, workspaces workspace.BackupStore, blobs filestore.BlobStore, bundles bundle.Store, nelviVersion, keyFingerprint string) (*Manager, error) {
	if repo == nil || blobs == nil || bundles == nil {
		return nil, errors.New("backup requires persistence, blob and bundle stores")
	}
	return &Manager{repo: repo, workspaces: workspaces, blobs: blobs, bundles: bundles, nelviVersion: strings.TrimSpace(nelviVersion), keyFingerprint: strings.TrimSpace(keyFingerprint)}, nil
}

func (m *Manager) Create(ctx context.Context, destination string) (Manifest, error) {
	destination = strings.TrimSpace(destination)
	if destination == "" {
		return Manifest{}, errors.New("backup destination is required")
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0700); err != nil {
		return Manifest{}, err
	}
	stateRaw, err := m.repo.ExportSnapshot(ctx)
	if err != nil {
		return Manifest{}, fmt.Errorf("export persistence: %w", err)
	}
	if err := store.ValidateSnapshot(stateRaw); err != nil {
		return Manifest{}, err
	}
	blobKeys, err := referencedBlobKeys(stateRaw, m.bundles)
	if err != nil {
		return Manifest{}, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(destination), ".nelvi-backup-*.tmp")
	if err != nil {
		return Manifest{}, err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	zw := zip.NewWriter(tmp)
	manifest := Manifest{Format: "nelvi-backup", Version: FormatVersion, CompatibilityBaseline: CompatibilityBaseline, NelviVersion: m.nelviVersion, CreatedAt: time.Now().UTC(), StateVersion: store.SupportedStateVersion(), BlobBackend: m.blobs.Backend(), SecretsEncrypted: true, SecretsKeyFingerprint: m.keyFingerprint, BlobCount: len(blobKeys)}
	if err := addBytes(zw, "state/nelvi-state.json", stateRaw, &manifest); err != nil {
		zw.Close()
		tmp.Close()
		return Manifest{}, err
	}
	if m.workspaces != nil {
		workspaceRaw, err := m.workspaces.ExportWorkspaceBackup(ctx)
		if err != nil {
			zw.Close()
			tmp.Close()
			return Manifest{}, fmt.Errorf("export workspaces: %w", err)
		}
		workspaceDoc, err := workspace.DecodeBackupDocument(workspaceRaw)
		if err != nil {
			zw.Close()
			tmp.Close()
			return Manifest{}, err
		}
		manifest.WorkspaceSessionCount = len(workspaceDoc.Sessions)
		if err := addBytes(zw, "workspace/workspaces.json", workspaceRaw, &manifest); err != nil {
			zw.Close()
			tmp.Close()
			return Manifest{}, err
		}
	}
	var bundleBuf bytes.Buffer
	if err := m.bundles.ExportBackup(ctx, &bundleBuf); err != nil {
		zw.Close()
		tmp.Close()
		return Manifest{}, fmt.Errorf("export bundles: %w", err)
	}
	if err := addBytes(zw, "bundles/bundles.tar", bundleBuf.Bytes(), &manifest); err != nil {
		zw.Close()
		tmp.Close()
		return Manifest{}, err
	}
	for _, key := range blobKeys {
		if err := ctx.Err(); err != nil {
			zw.Close()
			tmp.Close()
			return Manifest{}, err
		}
		r, err := m.blobs.Open(key)
		if err != nil {
			zw.Close()
			tmp.Close()
			return Manifest{}, fmt.Errorf("open blob %s: %w", key, err)
		}
		info, err := r.Stat()
		if err != nil {
			r.Close()
			zw.Close()
			tmp.Close()
			return Manifest{}, err
		}
		entryPath := "blobs/sha256/" + key
		h := sha256.New()
		header := &zip.FileHeader{Name: entryPath, Method: zip.Store}
		header.SetMode(0600)
		w, err := zw.CreateHeader(header)
		if err != nil {
			r.Close()
			zw.Close()
			tmp.Close()
			return Manifest{}, err
		}
		n, copyErr := io.Copy(io.MultiWriter(w, h), r)
		closeErr := r.Close()
		if copyErr != nil {
			zw.Close()
			tmp.Close()
			return Manifest{}, copyErr
		}
		if closeErr != nil {
			zw.Close()
			tmp.Close()
			return Manifest{}, closeErr
		}
		if n != info.Size() {
			zw.Close()
			tmp.Close()
			return Manifest{}, fmt.Errorf("blob %s changed during backup", key)
		}
		digest := hex.EncodeToString(h.Sum(nil))
		if digest != key {
			zw.Close()
			tmp.Close()
			return Manifest{}, fmt.Errorf("blob %s integrity mismatch", key)
		}
		manifest.Entries = append(manifest.Entries, Entry{Path: entryPath, SHA256: digest, Size: n})
	}
	sort.Slice(manifest.Entries, func(i, j int) bool { return manifest.Entries[i].Path < manifest.Entries[j].Path })
	manifestRaw, _ := json.MarshalIndent(manifest, "", "  ")
	if err := addRaw(zw, "manifest.json", manifestRaw); err != nil {
		zw.Close()
		tmp.Close()
		return Manifest{}, err
	}
	if err := zw.Close(); err != nil {
		tmp.Close()
		return Manifest{}, err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return Manifest{}, err
	}
	if err := tmp.Close(); err != nil {
		return Manifest{}, err
	}
	if err := os.Chmod(tmpName, 0600); err != nil {
		return Manifest{}, err
	}
	if err := os.Rename(tmpName, destination); err != nil {
		return Manifest{}, err
	}
	return manifest, nil
}

func addBytes(zw *zip.Writer, name string, raw []byte, m *Manifest) error {
	h := sha256.Sum256(raw)
	if err := addRaw(zw, name, raw); err != nil {
		return err
	}
	m.Entries = append(m.Entries, Entry{Path: name, SHA256: hex.EncodeToString(h[:]), Size: int64(len(raw))})
	return nil
}
func addRaw(zw *zip.Writer, name string, raw []byte) error {
	h := &zip.FileHeader{Name: name, Method: zip.Deflate}
	h.SetMode(0600)
	w, err := zw.CreateHeader(h)
	if err != nil {
		return err
	}
	_, err = w.Write(raw)
	return err
}

func Verify(ctx context.Context, path string) (Manifest, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return Manifest{}, err
	}
	defer zr.Close()
	var manifest Manifest
	files := map[string]*zip.File{}
	for _, f := range zr.File {
		if _, exists := files[f.Name]; exists {
			return Manifest{}, fmt.Errorf("duplicate backup entry %q", f.Name)
		}
		files[f.Name] = f
	}
	mf := files["manifest.json"]
	if mf == nil {
		return Manifest{}, errors.New("backup manifest missing")
	}
	raw, err := readZipFile(ctx, mf, 8*1024*1024)
	if err != nil {
		return Manifest{}, err
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return Manifest{}, err
	}
	if manifest.Format != "nelvi-backup" || manifest.Version != FormatVersion {
		return Manifest{}, fmt.Errorf("unsupported backup format %q v%d", manifest.Format, manifest.Version)
	}
	if manifest.CompatibilityBaseline != CompatibilityBaseline {
		return Manifest{}, fmt.Errorf("unsupported backup compatibility baseline %q; Nelvi 1.0 RC1 requires %q", manifest.CompatibilityBaseline, CompatibilityBaseline)
	}
	for _, entry := range manifest.Entries {
		f := files[entry.Path]
		if f == nil {
			return Manifest{}, fmt.Errorf("backup entry missing: %s", entry.Path)
		}
		if int64(f.UncompressedSize64) != entry.Size {
			return Manifest{}, fmt.Errorf("backup size mismatch: %s", entry.Path)
		}
		digest, err := hashZipFile(ctx, f)
		if err != nil {
			return Manifest{}, err
		}
		if digest != entry.SHA256 {
			return Manifest{}, fmt.Errorf("backup checksum mismatch: %s", entry.Path)
		}
	}
	if workspaceFile := files["workspace/workspaces.json"]; workspaceFile != nil {
		workspaceRaw, err := readZipFile(ctx, workspaceFile, 256*1024*1024)
		if err != nil {
			return Manifest{}, err
		}
		workspaceDoc, err := workspace.DecodeBackupDocument(workspaceRaw)
		if err != nil {
			return Manifest{}, err
		}
		if manifest.WorkspaceSessionCount != 0 && manifest.WorkspaceSessionCount != len(workspaceDoc.Sessions) {
			return Manifest{}, fmt.Errorf("workspace session count mismatch: manifest=%d actual=%d", manifest.WorkspaceSessionCount, len(workspaceDoc.Sessions))
		}
	}
	return manifest, nil
}

func (m *Manager) Restore(ctx context.Context, path string) (Manifest, error) {
	manifest, err := Verify(ctx, path)
	if err != nil {
		return Manifest{}, err
	}
	zr, err := zip.OpenReader(path)
	if err != nil {
		return Manifest{}, err
	}
	defer zr.Close()
	files := map[string]*zip.File{}
	for _, f := range zr.File {
		files[f.Name] = f
	}
	stateRaw, err := readZipFile(ctx, files["state/nelvi-state.json"], 256*1024*1024)
	if err != nil {
		return Manifest{}, err
	}
	if err := store.ValidateSnapshot(stateRaw); err != nil {
		return Manifest{}, err
	}
	// Reject an incompatible edition before changing bundle or workspace data.
	current, err := m.repo.ExportSnapshot(ctx)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return Manifest{}, fmt.Errorf("inspect restore target: %w", err)
	}
	if _, err := store.PrepareInstallationRestore(stateRaw, current, ""); err != nil {
		return Manifest{}, fmt.Errorf("restore edition: %w", err)
	}
	// Blobs are immutable and additive, so restore them first. A failed restore may
	// leave extra unreferenced blobs, which normal GC can safely remove later.
	for _, entry := range manifest.Entries {
		if !strings.HasPrefix(entry.Path, "blobs/sha256/") {
			continue
		}
		key := strings.TrimPrefix(entry.Path, "blobs/sha256/")
		f := files[entry.Path]
		rc, err := f.Open()
		if err != nil {
			return Manifest{}, err
		}
		result, putErr := m.blobs.Put(rc, entry.Size+1)
		closeErr := rc.Close()
		if putErr != nil {
			return Manifest{}, putErr
		}
		if closeErr != nil {
			return Manifest{}, closeErr
		}
		if result.BlobKey != key || result.SHA256 != key || result.Size != entry.Size {
			return Manifest{}, fmt.Errorf("restored blob mismatch: %s", key)
		}
	}
	bundleRaw, err := readZipFile(ctx, files["bundles/bundles.tar"], 512*1024*1024)
	if err != nil {
		return Manifest{}, err
	}
	if err := m.bundles.RestoreBackup(ctx, bytes.NewReader(bundleRaw)); err != nil {
		return Manifest{}, fmt.Errorf("restore bundles: %w", err)
	}
	if err := m.repo.RestoreSnapshot(ctx, stateRaw); err != nil {
		return Manifest{}, fmt.Errorf("restore persistence: %w", err)
	}
	if m.workspaces != nil {
		workspaceRaw, err := workspace.EncodeBackupDocument(workspace.EmptyBackupDocument())
		if err != nil {
			return Manifest{}, err
		}
		if f := files["workspace/workspaces.json"]; f != nil {
			workspaceRaw, err = readZipFile(ctx, f, 256*1024*1024)
			if err != nil {
				return Manifest{}, err
			}
		}
		if err := m.workspaces.RestoreWorkspaceBackup(ctx, workspaceRaw); err != nil {
			return Manifest{}, fmt.Errorf("restore workspaces: %w", err)
		}
	}
	return manifest, nil
}

func readZipFile(ctx context.Context, f *zip.File, max int64) ([]byte, error) {
	if f == nil {
		return nil, errors.New("backup entry missing")
	}
	if int64(f.UncompressedSize64) > max {
		return nil, fmt.Errorf("backup entry too large: %s", f.Name)
	}
	r, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	var b bytes.Buffer
	if _, err := io.Copy(&contextWriter{ctx: ctx, w: &b}, io.LimitReader(r, max+1)); err != nil {
		return nil, err
	}
	if int64(b.Len()) > max {
		return nil, fmt.Errorf("backup entry too large: %s", f.Name)
	}
	return b.Bytes(), nil
}
func hashZipFile(ctx context.Context, f *zip.File) (string, error) {
	r, err := f.Open()
	if err != nil {
		return "", err
	}
	defer r.Close()
	h := sha256.New()
	if _, err := io.Copy(&contextWriter{ctx: ctx, w: h}, r); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

type contextWriter struct {
	ctx context.Context
	w   io.Writer
}

func (c *contextWriter) Write(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.w.Write(p)
}

func referencedBlobKeys(stateRaw []byte, bundles bundle.Store) ([]string, error) {
	var doc struct {
		Files []struct {
			BlobKey  string `json:"blobKey"`
			Versions []struct {
				BlobKey string `json:"blobKey"`
			} `json:"versions"`
		} `json:"files"`
	}
	if err := json.Unmarshal(stateRaw, &doc); err != nil {
		return nil, err
	}
	set := map[string]bool{}
	for _, f := range doc.Files {
		if validBlobKey(f.BlobKey) {
			set[f.BlobKey] = true
		}
		for _, v := range f.Versions {
			if validBlobKey(v.BlobKey) {
				set[v.BlobKey] = true
			}
		}
	}
	installations, err := bundles.List()
	if err != nil {
		return nil, err
	}
	for _, inst := range installations {
		for _, key := range inst.PackageBlobs {
			if validBlobKey(key) {
				set[key] = true
			}
		}
	}
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys, nil
}
func validBlobKey(v string) bool {
	if len(v) != 64 {
		return false
	}
	_, err := hex.DecodeString(v)
	return err == nil
}
