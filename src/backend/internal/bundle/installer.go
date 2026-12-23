package bundle

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"nelvi/internal/coremodel"
	"nelvi/internal/lockservice"
	"nelvi/internal/registry"
	"nelvi/internal/statebackend"
)

const (
	bundleStateVersion    = 1
	maxArchiveBytes       = int64(128 * 1024 * 1024)
	maxExpandedBytes      = int64(256 * 1024 * 1024)
	maxArchiveFiles       = 4096
	uploadChunkSize       = 192 * 1024
	installationStateFile = "bundle-installations.json"
)

var installationPattern = regexp.MustCompile(`^[a-z][a-z0-9]*(?:[._-][a-z0-9]+)*$`)

type Installation struct {
	ID              string            `json:"id"`
	BundleID        string            `json:"bundleId"`
	Name            string            `json:"name"`
	CurrentVersion  string            `json:"currentVersion"`
	PreviousVersion string            `json:"previousVersion,omitempty"`
	Enabled         bool              `json:"enabled"`
	Signed          bool              `json:"signed"`
	Publisher       string            `json:"publisher,omitempty"`
	InstalledAt     time.Time         `json:"installedAt"`
	UpdatedAt       time.Time         `json:"updatedAt"`
	Versions        []string          `json:"versions"`
	PackageBlobs    map[string]string `json:"packageBlobs,omitempty"`
}

type State struct {
	Version       int            `json:"version"`
	Installations []Installation `json:"installations"`
}

type Upload struct {
	ID       string
	Filename string
	Path     string
	Size     int64
	SHA256   string
	Offset   int64
	Created  time.Time
}

type StageMetadata struct {
	ID          string                   `json:"id"`
	Filename    string                   `json:"filename"`
	ArchiveHash string                   `json:"archiveSha256"`
	Signed      bool                     `json:"signed"`
	Signature   *SignatureStatus         `json:"signature,omitempty"`
	Manifest    coremodel.BundleManifest `json:"manifest"`
	CreatedAt   time.Time                `json:"createdAt"`
}

type SignatureStatus struct {
	Algorithm string `json:"algorithm"`
	PublicKey string `json:"publicKey"`
	Verified  bool   `json:"verified"`
}

type Review struct {
	StageID            string                           `json:"stageId"`
	Filename           string                           `json:"filename"`
	ArchiveHash        string                           `json:"archiveSha256"`
	Signed             bool                             `json:"signed"`
	Signature          *SignatureStatus                 `json:"signature,omitempty"`
	Manifest           coremodel.BundleManifest         `json:"manifest"`
	Existing           *Installation                    `json:"existing,omitempty"`
	NewPermissions     []string                         `json:"newPermissions,omitempty"`
	RemovedPermissions []string                         `json:"removedPermissions,omitempty"`
	SchemaTransition   *registry.SchemaTransitionReport `json:"schemaTransition,omitempty"`
	CreatedAt          time.Time                        `json:"createdAt"`
}

type checksumDocument struct {
	Algorithm string            `json:"algorithm"`
	Files     map[string]string `json:"files"`
}

type signatureDocument struct {
	Algorithm string `json:"algorithm"`
	PublicKey string `json:"publicKey"`
	Signature string `json:"signature"`
}

type Manager struct {
	mu        sync.Mutex
	root      string
	dataDir   string
	statePath string
	uploads   map[string]*Upload
}

func NewManager(root, dataDir string) (*Manager, error) {
	return newManager(root, dataDir, true)
}

// NewRecoveryManager opens the bundle filesystem without requiring the current
// installation metadata to be readable. It is only intended for offline
// backup restore/recovery.
func NewRecoveryManager(root, dataDir string) (*Manager, error) {
	return newManager(root, dataDir, false)
}

func newManager(root, dataDir string, validate bool) (*Manager, error) {
	if strings.TrimSpace(root) == "" {
		root = "./bundles"
	}
	if strings.TrimSpace(dataDir) == "" {
		dataDir = "./data"
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	dataAbs, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, err
	}
	for _, dir := range []string{rootAbs, filepath.Join(rootAbs, ".staging"), filepath.Join(rootAbs, ".uploads"), dataAbs} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	}
	m := &Manager{root: rootAbs, dataDir: dataAbs, statePath: filepath.Join(dataAbs, installationStateFile), uploads: map[string]*Upload{}}
	if validate {
		if _, err := m.loadState(); err != nil {
			return nil, err
		}
	}
	return m, nil
}

func (m *Manager) Root() string   { return m.root }
func (m *Manager) ChunkSize() int { return uploadChunkSize }

func (m *Manager) loadState() (State, error) {
	raw, err := os.ReadFile(m.statePath)
	if errors.Is(err, os.ErrNotExist) {
		return State{Version: bundleStateVersion, Installations: []Installation{}}, nil
	}
	if err != nil {
		return State{}, err
	}
	var state State
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&state); err != nil {
		return State{}, fmt.Errorf("decode bundle installation state: %w", err)
	}
	if state.Version != bundleStateVersion {
		return State{}, fmt.Errorf("unsupported bundle installation state version %d; Nelvi 1.0 RC1 requires baseline v%d", state.Version, bundleStateVersion)
	}
	for i := range state.Installations {
		if state.Installations[i].PackageBlobs == nil {
			state.Installations[i].PackageBlobs = map[string]string{}
		}
	}
	if state.Installations == nil {
		state.Installations = []Installation{}
	}
	return state, nil
}

// validateMutation checks the existing coordination authority without reacquiring it.
func validateMutation(ctx context.Context) error {
	if err := lockservice.Validate(ctx); err != nil {
		return fmt.Errorf("%w: bundle guard: %w", statebackend.ErrUnavailable, err)
	}
	return nil
}

func (m *Manager) saveState(ctx context.Context, state State) error {
	state.Version = bundleStateVersion
	sort.Slice(state.Installations, func(i, j int) bool { return state.Installations[i].ID < state.Installations[j].ID })
	raw, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(m.statePath), ".bundle-state-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := validateMutation(ctx); err != nil {
		return err
	}
	if err := os.Rename(tmp, m.statePath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if dir, err := os.Open(filepath.Dir(m.statePath)); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}

func (m *Manager) Cleanup(uploadMaxAge, stageMaxAge time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	for id, upload := range m.uploads {
		if now.Sub(upload.Created) > uploadMaxAge {
			_ = os.Remove(upload.Path)
			delete(m.uploads, id)
		}
	}
	cleanupDir := func(root string, maxAge time.Duration) {
		entries, err := os.ReadDir(root)
		if err != nil {
			return
		}
		for _, entry := range entries {
			path := filepath.Join(root, entry.Name())
			info, err := entry.Info()
			if err != nil {
				continue
			}
			if now.Sub(info.ModTime()) > maxAge {
				_ = os.RemoveAll(path)
			}
		}
	}
	cleanupDir(filepath.Join(m.root, ".uploads"), uploadMaxAge)
	cleanupDir(filepath.Join(m.root, ".staging"), stageMaxAge)
}

func (m *Manager) List() ([]Installation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state, err := m.loadState()
	if err != nil {
		return nil, err
	}
	out := append([]Installation(nil), state.Installations...)
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (m *Manager) ActiveManifests() (LoadResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.activeManifestsLocked(nil)
}

func (m *Manager) activeManifestsLocked(replacement *StageActivation) (LoadResult, error) {
	state, err := m.loadState()
	if err != nil {
		return LoadResult{}, err
	}
	return m.manifestsForStateLocked(state, replacement)
}

func (m *Manager) manifestsForStateLocked(state State, replacement *StageActivation) (LoadResult, error) {
	result := LoadResult{}
	ids := map[string]string{}
	replaced := false
	for _, inst := range state.Installations {
		if !inst.Enabled {
			continue
		}
		if replacement != nil && replacement.InstallationID == inst.ID {
			loaded, err := m.loadStageManifestLocked(replacement.StageID)
			if err != nil {
				return LoadResult{}, err
			}
			if existing, ok := ids[loaded.Manifest.ID]; ok {
				return LoadResult{}, fmt.Errorf("bundle ID %s duplicated by %s and staged %s", loaded.Manifest.ID, existing, replacement.InstallationID)
			}
			ids[loaded.Manifest.ID] = replacement.InstallationID
			result.Manifests = append(result.Manifests, loaded)
			result.Scanned++
			replaced = true
			continue
		}
		path := filepath.Join(m.root, inst.ID, "versions", inst.CurrentVersion)
		manifestPath := filepath.Join(path, manifestName)
		manifest, err := LoadManifest(manifestPath)
		if err != nil {
			return LoadResult{}, fmt.Errorf("installation %s: %w", inst.ID, err)
		}
		if err := ValidateAddonAssets(path, manifest); err != nil {
			return LoadResult{}, err
		}
		documents, err := LoadSchemaDocuments(path, manifest)
		if err != nil {
			return LoadResult{}, err
		}
		if manifest.ID != inst.BundleID {
			return LoadResult{}, fmt.Errorf("installation %s expects bundle %s but contains %s", inst.ID, inst.BundleID, manifest.ID)
		}
		if existing, ok := ids[manifest.ID]; ok {
			return LoadResult{}, fmt.Errorf("bundle ID %s duplicated by installations %s and %s", manifest.ID, existing, inst.ID)
		}
		ids[manifest.ID] = inst.ID
		result.Manifests = append(result.Manifests, registry.LoadedManifest{Manifest: manifest, Path: path, SchemaDocuments: documents})
		result.Scanned++
	}
	if replacement != nil && !replaced {
		loaded, err := m.loadStageManifestLocked(replacement.StageID)
		if err != nil {
			return LoadResult{}, err
		}
		if existing, ok := ids[loaded.Manifest.ID]; ok {
			return LoadResult{}, fmt.Errorf("bundle %s is already active via installation %s", loaded.Manifest.ID, existing)
		}
		result.Manifests = append(result.Manifests, loaded)
		result.Scanned++
	}
	sort.Slice(result.Manifests, func(i, j int) bool { return result.Manifests[i].Manifest.ID < result.Manifests[j].Manifest.ID })
	return result, nil
}

type StageActivation struct{ InstallationID, StageID string }

func (m *Manager) CandidateManifests(installationID, stageID string) (LoadResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.activeManifestsLocked(&StageActivation{InstallationID: installationID, StageID: stageID})
}

func (m *Manager) CandidateSetEnabled(id string, enabled bool) (LoadResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state, err := m.loadState()
	if err != nil {
		return LoadResult{}, err
	}
	found := false
	for i := range state.Installations {
		if state.Installations[i].ID == id {
			state.Installations[i].Enabled = enabled
			found = true
			break
		}
	}
	if !found {
		return LoadResult{}, fmt.Errorf("Installation nicht gefunden")
	}
	return m.manifestsForStateLocked(state, nil)
}

func (m *Manager) CandidateRollback(id string) (LoadResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state, err := m.loadState()
	if err != nil {
		return LoadResult{}, err
	}
	found := false
	for i := range state.Installations {
		inst := &state.Installations[i]
		if inst.ID != id {
			continue
		}
		found = true
		if inst.PreviousVersion == "" {
			return LoadResult{}, fmt.Errorf("kein Rollback verfügbar")
		}
		if _, err := os.Stat(filepath.Join(m.root, id, "versions", inst.PreviousVersion, manifestName)); err != nil {
			return LoadResult{}, fmt.Errorf("Rollback-Version fehlt")
		}
		inst.CurrentVersion, inst.PreviousVersion = inst.PreviousVersion, inst.CurrentVersion
	}
	if !found {
		return LoadResult{}, fmt.Errorf("Installation nicht gefunden")
	}
	return m.manifestsForStateLocked(state, nil)
}

func (m *Manager) CandidateUninstall(id string) (LoadResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state, err := m.loadState()
	if err != nil {
		return LoadResult{}, err
	}
	found := false
	next := make([]Installation, 0, len(state.Installations))
	for _, inst := range state.Installations {
		if inst.ID == id {
			found = true
			continue
		}
		next = append(next, inst)
	}
	if !found {
		return LoadResult{}, fmt.Errorf("Installation nicht gefunden")
	}
	state.Installations = next
	return m.manifestsForStateLocked(state, nil)
}

func randomToken(prefix string) string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return prefix + "_" + hex.EncodeToString(b[:])
}

func (m *Manager) StartUpload(filename string, size int64, expectedSHA string) (*Upload, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	filename = filepath.Base(strings.TrimSpace(filename))
	if filename == "." || filename == "" || !strings.HasSuffix(strings.ToLower(filename), ".nelvi") {
		return nil, fmt.Errorf("Dateiname muss auf .nelvi enden")
	}
	if size <= 0 || size > maxArchiveBytes {
		return nil, fmt.Errorf("Bundle-Größe muss zwischen 1 und %d Bytes liegen", maxArchiveBytes)
	}
	expectedSHA = strings.ToLower(strings.TrimSpace(expectedSHA))
	if expectedSHA != "" {
		if len(expectedSHA) != 64 {
			return nil, fmt.Errorf("sha256 muss 64 Hex-Zeichen haben")
		}
		if _, err := hex.DecodeString(expectedSHA); err != nil {
			return nil, fmt.Errorf("ungültiger sha256")
		}
	}
	id := randomToken("upload")
	path := filepath.Join(m.root, ".uploads", id+".part")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	_ = f.Close()
	u := &Upload{ID: id, Filename: filename, Path: path, Size: size, SHA256: expectedSHA, Created: time.Now().UTC()}
	m.uploads[id] = u
	copy := *u
	return &copy, nil
}

func (m *Manager) WriteChunk(id string, offset int64, encoded string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.uploads[id]
	if !ok {
		return 0, fmt.Errorf("Upload nicht gefunden")
	}
	if offset != u.Offset {
		return u.Offset, fmt.Errorf("unerwarteter Offset: erwartet %d", u.Offset)
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return u.Offset, fmt.Errorf("ungültiger Base64-Chunk")
	}
	if len(data) == 0 || len(data) > uploadChunkSize {
		return u.Offset, fmt.Errorf("Chunk muss 1..%d Bytes enthalten", uploadChunkSize)
	}
	if u.Offset+int64(len(data)) > u.Size {
		return u.Offset, fmt.Errorf("Chunk überschreitet deklarierte Upload-Größe")
	}
	f, err := os.OpenFile(u.Path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return u.Offset, err
	}
	n, writeErr := f.Write(data)
	syncErr := f.Sync()
	closeErr := f.Close()
	if writeErr != nil {
		return u.Offset, writeErr
	}
	if syncErr != nil {
		return u.Offset, syncErr
	}
	if closeErr != nil {
		return u.Offset, closeErr
	}
	if n != len(data) {
		return u.Offset, io.ErrShortWrite
	}
	u.Offset += int64(n)
	return u.Offset, nil
}

func (m *Manager) FinishUpload(id string) (Review, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.uploads[id]
	if !ok {
		return Review{}, fmt.Errorf("Upload nicht gefunden")
	}
	defer delete(m.uploads, id)
	if u.Offset != u.Size {
		return Review{}, fmt.Errorf("Upload unvollständig: %d/%d Bytes", u.Offset, u.Size)
	}
	raw, err := os.ReadFile(u.Path)
	if err != nil {
		return Review{}, err
	}
	defer os.Remove(u.Path)
	return m.stageArchiveLocked(u.Filename, raw, u.SHA256)
}

// PrepareFile stages and validates a package that already entered Nelvi through
// the File Service. It intentionally reuses the exact same archive validation,
// signature verification, manifest checks and review generation as the legacy
// chunk assembler instead of introducing a second installer path.
func (m *Manager) PrepareFile(filename string, r io.Reader, declaredSize int64, expectedSHA string) (Review, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	filename = filepath.Base(strings.TrimSpace(filename))
	if filename == "." || filename == "" || !strings.HasSuffix(strings.ToLower(filename), ".nelvi") {
		return Review{}, fmt.Errorf("Dateiname muss auf .nelvi enden")
	}
	if declaredSize <= 0 || declaredSize > maxArchiveBytes {
		return Review{}, fmt.Errorf("Bundle-Größe muss zwischen 1 und %d Bytes liegen", maxArchiveBytes)
	}
	expectedSHA = strings.ToLower(strings.TrimSpace(expectedSHA))
	if expectedSHA != "" {
		if len(expectedSHA) != 64 {
			return Review{}, fmt.Errorf("sha256 muss 64 Hex-Zeichen haben")
		}
		if _, err := hex.DecodeString(expectedSHA); err != nil {
			return Review{}, fmt.Errorf("ungültiger sha256")
		}
	}
	raw, err := io.ReadAll(io.LimitReader(r, maxArchiveBytes+1))
	if err != nil {
		return Review{}, err
	}
	if int64(len(raw)) > maxArchiveBytes {
		return Review{}, fmt.Errorf("Bundle überschreitet %d Bytes", maxArchiveBytes)
	}
	if int64(len(raw)) != declaredSize {
		return Review{}, fmt.Errorf("Bundle-Größe stimmt nicht mit File-Metadaten überein")
	}
	return m.stageArchiveLocked(filename, raw, expectedSHA)
}

func (m *Manager) stageArchiveLocked(filename string, raw []byte, expectedSHA string) (Review, error) {
	sum := sha256.Sum256(raw)
	archiveHash := hex.EncodeToString(sum[:])
	if expectedSHA != "" && expectedSHA != archiveHash {
		return Review{}, fmt.Errorf("SHA-256 stimmt nicht überein")
	}
	stageID := randomToken("stage")
	stageRoot := filepath.Join(m.root, ".staging", stageID)
	if err := os.Mkdir(stageRoot, 0o700); err != nil {
		return Review{}, err
	}
	signed, sig, err := extractAndVerify(raw, stageRoot)
	if err != nil {
		_ = os.RemoveAll(stageRoot)
		return Review{}, err
	}
	manifest, err := LoadManifest(filepath.Join(stageRoot, manifestName))
	if err != nil {
		_ = os.RemoveAll(stageRoot)
		return Review{}, err
	}
	if len(manifest.Apps) > 0 {
		_ = os.RemoveAll(stageRoot)
		return Review{}, errors.New("Bundles enthalten keine Apps mehr; Apps als Nexa-Paket (.napp) installieren")
	}
	if err := ValidateAddonAssets(stageRoot, manifest); err != nil {
		_ = os.RemoveAll(stageRoot)
		return Review{}, err
	}
	if _, err := LoadSchemaDocuments(stageRoot, manifest); err != nil {
		_ = os.RemoveAll(stageRoot)
		return Review{}, err
	}
	meta := StageMetadata{ID: stageID, Filename: filename, ArchiveHash: archiveHash, Signed: signed, Signature: sig, Manifest: manifest, CreatedAt: time.Now().UTC()}
	if err := writeJSONAtomic(filepath.Join(stageRoot, ".stage.json"), meta); err != nil {
		_ = os.RemoveAll(stageRoot)
		return Review{}, err
	}
	state, _ := m.loadState()
	var existing *Installation
	for i := range state.Installations {
		if state.Installations[i].BundleID == manifest.ID {
			v := state.Installations[i]
			existing = &v
			break
		}
	}
	review := Review{StageID: stageID, Filename: filename, ArchiveHash: archiveHash, Signed: signed, Signature: sig, Manifest: manifest, Existing: existing, CreatedAt: meta.CreatedAt}
	if existing != nil {
		oldPath := filepath.Join(m.root, existing.ID, "versions", existing.CurrentVersion, manifestName)
		if old, err := LoadManifest(oldPath); err == nil {
			oldP := map[string]bool{}
			for _, p := range old.Permissions {
				oldP[p.ID] = true
			}
			newP := map[string]bool{}
			for _, p := range manifest.Permissions {
				newP[p.ID] = true
			}
			for p := range newP {
				if !oldP[p] {
					review.NewPermissions = append(review.NewPermissions, p)
				}
			}
			for p := range oldP {
				if !newP[p] {
					review.RemovedPermissions = append(review.RemovedPermissions, p)
				}
			}
			sort.Strings(review.NewPermissions)
			sort.Strings(review.RemovedPermissions)
		}
	}
	return review, nil
}

func (m *Manager) loadStageManifestLocked(stageID string) (registry.LoadedManifest, error) {
	if !strings.HasPrefix(stageID, "stage_") {
		return registry.LoadedManifest{}, fmt.Errorf("ungültige Stage-ID")
	}
	root := filepath.Join(m.root, ".staging", stageID)
	metaPath := filepath.Join(root, ".stage.json")
	raw, err := os.ReadFile(metaPath)
	if err != nil {
		return registry.LoadedManifest{}, fmt.Errorf("Stage nicht gefunden: %w", err)
	}
	var meta StageMetadata
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&meta); err != nil {
		return registry.LoadedManifest{}, err
	}
	manifest, err := LoadManifest(filepath.Join(root, manifestName))
	if err != nil {
		return registry.LoadedManifest{}, err
	}
	if manifest.ID != meta.Manifest.ID || manifest.Version != meta.Manifest.Version {
		return registry.LoadedManifest{}, fmt.Errorf("Stage-Metadaten stimmen nicht mehr mit Manifest überein")
	}
	if err := ValidateAddonAssets(root, manifest); err != nil {
		return registry.LoadedManifest{}, err
	}
	documents, err := LoadSchemaDocuments(root, manifest)
	if err != nil {
		return registry.LoadedManifest{}, err
	}
	return registry.LoadedManifest{Manifest: manifest, Path: root, SchemaDocuments: documents}, nil
}

func (m *Manager) Install(ctx context.Context, stageID, installationID string) (Installation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := validateMutation(ctx); err != nil {
		return Installation{}, err
	}
	if !installationPattern.MatchString(installationID) || strings.HasPrefix(installationID, "nelvi.") {
		return Installation{}, fmt.Errorf("ungültige Installation-ID")
	}
	loaded, err := m.loadStageManifestLocked(stageID)
	if err != nil {
		return Installation{}, err
	}
	manifest := loaded.Manifest
	state, err := m.loadState()
	if err != nil {
		return Installation{}, err
	}
	idx := -1
	for i := range state.Installations {
		if state.Installations[i].ID == installationID {
			idx = i
		}
		if state.Installations[i].BundleID == manifest.ID && state.Installations[i].ID != installationID {
			return Installation{}, fmt.Errorf("Bundle %s ist bereits als %s installiert", manifest.ID, state.Installations[i].ID)
		}
	}
	dest := filepath.Join(m.root, installationID, "versions", manifest.Version)
	if _, err := os.Stat(dest); err == nil {
		return Installation{}, fmt.Errorf("Version %s ist bereits installiert", manifest.Version)
	}
	if err := validateMutation(ctx); err != nil {
		return Installation{}, err
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return Installation{}, err
	}
	stageRoot := filepath.Join(m.root, ".staging", stageID)
	metaRaw, err := os.ReadFile(filepath.Join(stageRoot, ".stage.json"))
	if err != nil {
		return Installation{}, err
	}
	var stageMeta StageMetadata
	if err := json.Unmarshal(metaRaw, &stageMeta); err != nil {
		return Installation{}, err
	}
	if !validArchiveHash(stageMeta.ArchiveHash) {
		return Installation{}, fmt.Errorf("Stage enthält ungültigen Archiv-Hash")
	}
	stageIdentity, err := os.Stat(stageRoot)
	if err != nil {
		return Installation{}, err
	}
	if err := validateMutation(ctx); err != nil {
		return Installation{}, err
	}
	if err := os.Rename(stageRoot, dest); err != nil {
		return Installation{}, err
	}
	now := time.Now().UTC()
	inst := Installation{ID: installationID, BundleID: manifest.ID, Name: manifest.Name, CurrentVersion: manifest.Version, Enabled: true, Publisher: manifest.Publisher, InstalledAt: now, UpdatedAt: now, Versions: []string{manifest.Version}, PackageBlobs: map[string]string{manifest.Version: stageMeta.ArchiveHash}}
	// Signature info is retained in optional marker generated by extractor.
	if _, err := os.Stat(filepath.Join(dest, "nelvi-signature.json")); err == nil {
		inst.Signed = true
	}
	if idx >= 0 {
		old := state.Installations[idx]
		inst.InstalledAt = old.InstalledAt
		inst.PreviousVersion = old.CurrentVersion
		inst.Versions = appendUnique(old.Versions, manifest.Version)
		for version, blob := range old.PackageBlobs {
			if version != "" && blob != "" {
				inst.PackageBlobs[version] = blob
			}
		}
		inst.PackageBlobs[manifest.Version] = stageMeta.ArchiveHash
		state.Installations[idx] = inst
	} else {
		state.Installations = append(state.Installations, inst)
	}
	if err := m.saveState(ctx, state); err != nil {
		// No state rename occurred: restore the original review for retry.
		if restoreErr := m.restoreUncommittedStage(dest, stageRoot, stageIdentity, installationID, manifest.Version); restoreErr != nil {
			return Installation{}, errors.Join(err, fmt.Errorf("restore bundle stage: %w", restoreErr))
		}
		return Installation{}, err
	}
	if err := validateMutation(ctx); err != nil {
		return inst, err
	}
	_ = os.Remove(filepath.Join(dest, ".stage.json"))
	return inst, nil
}

// restoreUncommittedStage compensates only the stage moved by this call.
// It does not roll back an installation published by another operation.
func (m *Manager) restoreUncommittedStage(dest, stageRoot string, identity os.FileInfo, installationID, version string) error {
	current, err := m.loadState()
	if err != nil {
		return err
	}
	for _, inst := range current.Installations {
		if inst.ID == installationID {
			for _, installed := range inst.Versions {
				if installed == version {
					return fmt.Errorf("version is now referenced; preserve installed files")
				}
			}
			if inst.CurrentVersion == version || inst.PreviousVersion == version {
				return fmt.Errorf("version is now referenced; preserve installed files")
			}
		}
	}
	actual, err := os.Stat(dest)
	if err != nil {
		return err
	}
	if !os.SameFile(identity, actual) {
		return fmt.Errorf("stage identity changed; preserve installed files")
	}
	if _, err := os.Lstat(stageRoot); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return err
		}
		return fmt.Errorf("stage path already exists; preserve both paths")
	}
	return os.Rename(dest, stageRoot)
}

func (m *Manager) SetEnabled(ctx context.Context, id string, enabled bool) (Installation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := validateMutation(ctx); err != nil {
		return Installation{}, err
	}
	state, err := m.loadState()
	if err != nil {
		return Installation{}, err
	}
	for i := range state.Installations {
		if state.Installations[i].ID == id {
			state.Installations[i].Enabled = enabled
			state.Installations[i].UpdatedAt = time.Now().UTC()
			if err := m.saveState(ctx, state); err != nil {
				return Installation{}, err
			}
			return state.Installations[i], nil
		}
	}
	return Installation{}, fmt.Errorf("Installation nicht gefunden")
}
func (m *Manager) Rollback(ctx context.Context, id string) (Installation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := validateMutation(ctx); err != nil {
		return Installation{}, err
	}
	state, err := m.loadState()
	if err != nil {
		return Installation{}, err
	}
	for i := range state.Installations {
		inst := &state.Installations[i]
		if inst.ID != id {
			continue
		}
		if inst.PreviousVersion == "" {
			return Installation{}, fmt.Errorf("kein Rollback verfügbar")
		}
		if _, err := os.Stat(filepath.Join(m.root, id, "versions", inst.PreviousVersion, manifestName)); err != nil {
			return Installation{}, fmt.Errorf("Rollback-Version fehlt")
		}
		inst.CurrentVersion, inst.PreviousVersion = inst.PreviousVersion, inst.CurrentVersion
		inst.UpdatedAt = time.Now().UTC()
		if err := m.saveState(ctx, state); err != nil {
			return Installation{}, err
		}
		return *inst, nil
	}
	return Installation{}, fmt.Errorf("Installation nicht gefunden")
}
func (m *Manager) Uninstall(ctx context.Context, id string, deleteData bool) (Installation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := validateMutation(ctx); err != nil {
		return Installation{}, err
	}
	state, err := m.loadState()
	if err != nil {
		return Installation{}, err
	}
	for i, inst := range state.Installations {
		if inst.ID != id {
			continue
		}
		state.Installations = append(state.Installations[:i], state.Installations[i+1:]...)
		if err := m.saveState(ctx, state); err != nil {
			return Installation{}, err
		}
		if deleteData {
			if err := validateMutation(ctx); err != nil {
				return inst, err
			}
			if err := m.removeInstallationFiles(ctx, id); err != nil {
				return inst, err
			}
		}
		return inst, nil
	}
	return Installation{}, fmt.Errorf("Installation nicht gefunden")
}

// removeInstallationFiles detaches the old installation before recursive deletion.
// A subsequent install with the same ID cannot be touched by this cleanup.
// The existing upload scratch-directory cleanup also removes interrupted detaches.
func (m *Manager) removeInstallationFiles(ctx context.Context, id string) error {
	if !installationPattern.MatchString(id) || strings.HasPrefix(id, "nelvi.") {
		return fmt.Errorf("invalid installation ID")
	}
	if err := validateMutation(ctx); err != nil {
		return err
	}
	scratch, err := os.MkdirTemp(filepath.Join(m.root, ".uploads"), ".removed-")
	if err != nil {
		return err
	}
	// Never recursively remove a live installation path. Only our private scratch
	// directory is eligible for cleanup, including on an unsuccessful rename.
	if err := validateMutation(ctx); err != nil {
		_ = os.Remove(scratch)
		return err
	}
	if err := os.Rename(filepath.Join(m.root, id), filepath.Join(scratch, "bundle")); err != nil && !errors.Is(err, os.ErrNotExist) {
		_ = os.Remove(scratch)
		return err
	}
	return os.RemoveAll(scratch)
}

func (m *Manager) BlobReferenced(key string) bool {
	if !validArchiveHash(key) {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	state, err := m.loadState()
	if err != nil {
		return true // GC fails closed when installation state cannot be read.
	}
	for _, inst := range state.Installations {
		for _, blob := range inst.PackageBlobs {
			if blob == key {
				return true
			}
		}
	}
	// Prepared installations also retain the archive until stage cleanup or
	// installation. A partial/unreadable stage cannot authorize deletion.
	stages, err := os.ReadDir(filepath.Join(m.root, ".staging"))
	if err != nil {
		return true
	}
	for _, stage := range stages {
		if !stage.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(m.root, ".staging", stage.Name(), ".stage.json"))
		if err != nil {
			return true
		}
		var meta StageMetadata
		if json.Unmarshal(raw, &meta) != nil || !validArchiveHash(meta.ArchiveHash) {
			return true
		}
		if meta.ArchiveHash == key {
			return true
		}
	}
	return false
}

func validArchiveHash(value string) bool {
	if len(value) != 64 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func appendUnique(in []string, v string) []string {
	for _, x := range in {
		if x == v {
			return in
		}
	}
	out := append(append([]string{}, in...), v)
	sort.Strings(out)
	return out
}

func extractAndVerify(raw []byte, dest string) (bool, *SignatureStatus, error) {
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return false, nil, fmt.Errorf(".nelvi ist kein gültiges ZIP-Archiv: %w", err)
	}
	if len(zr.File) == 0 || len(zr.File) > maxArchiveFiles {
		return false, nil, fmt.Errorf("Bundle enthält ungültige Anzahl Dateien")
	}
	var total int64
	seen := map[string]bool{}
	for _, f := range zr.File {
		name := filepath.ToSlash(f.Name)
		clean := filepath.ToSlash(filepath.Clean(name))
		if name == "" || name != clean || strings.HasPrefix(clean, "/") || clean == ".." || strings.HasPrefix(clean, "../") || strings.Contains(clean, "\\") {
			return false, nil, fmt.Errorf("unsicherer Archivpfad %q", name)
		}
		if seen[clean] {
			return false, nil, fmt.Errorf("doppelter Archivpfad %q", clean)
		}
		seen[clean] = true
		if f.Mode()&os.ModeSymlink != 0 {
			return false, nil, fmt.Errorf("Symlinks sind in .nelvi Bundles nicht erlaubt")
		}
		if f.FileInfo().IsDir() {
			continue
		}
		total += int64(f.UncompressedSize64)
		if total > maxExpandedBytes {
			return false, nil, fmt.Errorf("entpacktes Bundle überschreitet %d Bytes", maxExpandedBytes)
		}
		target := filepath.Join(dest, filepath.FromSlash(clean))
		if !strings.HasPrefix(target, dest+string(filepath.Separator)) {
			return false, nil, fmt.Errorf("Archivpfad verlässt Staging")
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return false, nil, err
		}
		rc, err := f.Open()
		if err != nil {
			return false, nil, err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			_ = rc.Close()
			return false, nil, err
		}
		_, copyErr := io.Copy(out, io.LimitReader(rc, maxExpandedBytes+1))
		syncErr := out.Sync()
		closeErr := out.Close()
		_ = rc.Close()
		if copyErr != nil {
			return false, nil, copyErr
		}
		if syncErr != nil {
			return false, nil, syncErr
		}
		if closeErr != nil {
			return false, nil, closeErr
		}
	}
	if !seen[manifestName] {
		return false, nil, fmt.Errorf("%s fehlt", manifestName)
	}
	checksumsPath := filepath.Join(dest, "nelvi-checksums.json")
	if _, err := os.Stat(checksumsPath); err == nil {
		if err := verifyChecksums(dest); err != nil {
			return false, nil, err
		}
	}
	sigPath := filepath.Join(dest, "nelvi-signature.json")
	if _, err := os.Stat(sigPath); errors.Is(err, os.ErrNotExist) {
		return false, nil, nil
	} else if err != nil {
		return false, nil, err
	}
	status, err := verifySignature(dest)
	if err != nil {
		return true, nil, err
	}
	return true, status, nil
}

func verifyChecksums(root string) error {
	raw, err := os.ReadFile(filepath.Join(root, "nelvi-checksums.json"))
	if err != nil {
		return err
	}
	var doc checksumDocument
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return fmt.Errorf("ungültige nelvi-checksums.json: %w", err)
	}
	if doc.Algorithm != "sha256" {
		return fmt.Errorf("nur sha256 Checksums werden unterstützt")
	}
	covered := map[string]bool{}
	for name, want := range doc.Files {
		clean := filepath.ToSlash(filepath.Clean(name))
		if clean != name || strings.HasPrefix(clean, "../") || clean == "nelvi-checksums.json" || clean == "nelvi-signature.json" {
			return fmt.Errorf("ungültiger Checksum-Pfad %q", name)
		}
		path := filepath.Join(root, filepath.FromSlash(clean))
		info, err := os.Lstat(path)
		if err != nil {
			return fmt.Errorf("Checksum-Datei %s fehlt", name)
		}
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("Checksum-Datei %s ist nicht regulär", name)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		if !strings.EqualFold(want, hex.EncodeToString(sum[:])) {
			return fmt.Errorf("Checksum für %s stimmt nicht", name)
		}
		covered[clean] = true
	}
	err = filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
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
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fmt.Errorf("Bundle enthält nicht-reguläre Datei")
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == "nelvi-checksums.json" || rel == "nelvi-signature.json" || rel == ".stage.json" {
			return nil
		}
		if !covered[rel] {
			return fmt.Errorf("Datei %s fehlt in nelvi-checksums.json", rel)
		}
		return nil
	})
	return err
}

func verifySignature(root string) (*SignatureStatus, error) {
	sigRaw, err := os.ReadFile(filepath.Join(root, "nelvi-signature.json"))
	if err != nil {
		return nil, err
	}
	checkRaw, err := os.ReadFile(filepath.Join(root, "nelvi-checksums.json"))
	if err != nil {
		return nil, fmt.Errorf("signiertes Bundle benötigt nelvi-checksums.json")
	}
	var doc signatureDocument
	dec := json.NewDecoder(bytes.NewReader(sigRaw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("ungültige nelvi-signature.json: %w", err)
	}
	if doc.Algorithm != "ed25519" {
		return nil, fmt.Errorf("nur ed25519 Signaturen werden unterstützt")
	}
	pub, err := base64.StdEncoding.DecodeString(doc.PublicKey)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("ungültiger Ed25519 Public Key")
	}
	sig, err := base64.StdEncoding.DecodeString(doc.Signature)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return nil, fmt.Errorf("ungültige Ed25519 Signatur")
	}
	if !ed25519.Verify(ed25519.PublicKey(pub), checkRaw, sig) {
		return nil, fmt.Errorf("Bundle-Signatur ist ungültig")
	}
	return &SignatureStatus{Algorithm: "ed25519", PublicKey: doc.PublicKey, Verified: true}, nil
}
func writeJSONAtomic(path string, value any) error {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Health verifies that the current bundle backend can read its root and state.
func (m *Manager) Health(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	info, err := os.Stat(m.root)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("bundle root is not a directory")
	}
	_, err = m.loadState()
	return err
}
