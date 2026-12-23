package narstore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"nelvi/internal/nar"
)

// NativeImageRecord records an immutable publisher-approved identity and the
// last preparation result in the canonical NAR store. It is not a second job
// scheduler. Approval is retained for existing sessions/rollback until a
// daemon-wide reference/deletion contract is available.
type NativeImageRecord struct {
	Reference      string `json:"reference"`
	ImageID        string `json:"imageId"`
	BaseImageID    string `json:"baseImageId,omitempty"`
	ArtifactSHA256 string `json:"artifactSha256"`
	Publisher      string `json:"publisher"`
	KeyFingerprint string `json:"keyFingerprint"`
	RepositoryID   string `json:"repositoryId"`
	Status         string `json:"status"`
	UpdatedAt      string `json:"updatedAt"`
}

func (r NativeImageRecord) validate() error {
	if r.BaseImageID != "" && (!nar.IsNativeBuildReference(r.Reference) || !strings.HasPrefix(r.BaseImageID, "sha256:") || !nativeHash(strings.TrimPrefix(r.BaseImageID, "sha256:"))) {
		return errors.New("invalid native build base identity")
	}
	spec := nar.NativeAppSpec{Image: r.Reference, ImageID: r.ImageID, CPUMilli: 1, MemoryMiB: 1, PIDs: 1, Network: "none", Persistence: "none"}
	if spec.Validate() != nil || r.ImageID == "" || !nativeHash(r.ArtifactSHA256) || !nativeHash(r.KeyFingerprint) || r.Publisher == "" || r.RepositoryID == "" {
		return errors.New("invalid native image approval record")
	}
	if r.Status != "preparing" && r.Status != "ready" && r.Status != "failed" {
		return errors.New("invalid native image preparation status")
	}
	if _, err := time.Parse(time.RFC3339Nano, r.UpdatedAt); err != nil {
		return errors.New("invalid native image preparation timestamp")
	}
	return nil
}
func nativeHash(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}
func nativeImagesMap(records map[string]NativeImageRecord) map[string]any {
	out := make(map[string]any, len(records))
	for ref, r := range records {
		out[ref] = map[string]any{"imageId": r.ImageID, "baseImageId": r.BaseImageID, "artifactSha256": r.ArtifactSHA256, "publisher": r.Publisher, "keyFingerprint": r.KeyFingerprint, "repositoryId": r.RepositoryID, "status": r.Status, "updatedAt": r.UpdatedAt}
	}
	return out
}
func nativeImagesFromMap(raw any) (map[string]NativeImageRecord, error) {
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, errors.New("invalid native image records")
	}
	out := make(map[string]NativeImageRecord, len(m))
	for ref, v := range m {
		obj, ok := v.(map[string]any)
		if !ok {
			return nil, errors.New("invalid native image record")
		}
		if err := onlyKeys(obj, "imageId", "baseImageId", "artifactSha256", "publisher", "keyFingerprint", "repositoryId", "status", "updatedAt"); err != nil {
			return nil, err
		}
		get := func(key string) string { s, _ := obj[key].(string); return s }
		r := NativeImageRecord{Reference: ref, ImageID: get("imageId"), BaseImageID: get("baseImageId"), ArtifactSHA256: get("artifactSha256"), Publisher: get("publisher"), KeyFingerprint: get("keyFingerprint"), RepositoryID: get("repositoryId"), Status: get("status"), UpdatedAt: get("updatedAt")}
		if err := r.validate(); err != nil {
			return nil, err
		}
		out[ref] = r
	}
	return out, nil
}

// ApproveNativeImage is called only after Core verifies the signed NAR against
// a configured publisher key. A conflicting identity is never replaced.
func (s *Store) ApproveNativeImage(ctx context.Context, r NativeImageRecord) error {
	r.Status = "preparing"
	if nar.IsNativeBuildReference(r.Reference) {
		// Build output approval is created only after controller verification.
		r.Status = "ready"
	}
	r.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err := r.validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadState()
	if err != nil {
		return err
	}
	if state.NativeImages == nil {
		state.NativeImages = map[string]NativeImageRecord{}
	}
	if old, ok := state.NativeImages[r.Reference]; ok && old.ImageID != r.ImageID {
		return errors.New("native image approval identity conflict")
	}
	if old, ok := state.NativeImages[r.Reference]; ok && old.ImageID == r.ImageID && r.BaseImageID == "" {
		r.BaseImageID = old.BaseImageID
	}
	state.NativeImages[r.Reference] = r
	return s.saveState(ctx, state)
}
func (s *Store) SetNativeImageStatus(ctx context.Context, ref, id, status string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadState()
	if err != nil {
		return err
	}
	r, ok := state.NativeImages[ref]
	if !ok || r.ImageID != id {
		return errors.New("native image approval not found")
	}
	r.Status = status
	r.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err := r.validate(); err != nil {
		return err
	}
	state.NativeImages[ref] = r
	return s.saveState(ctx, state)
}
func (s *Store) NativeImageApproval(ref string) (NativeImageRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadState()
	if err != nil {
		return NativeImageRecord{}, false, err
	}
	r, ok := state.NativeImages[ref]
	return r, ok, nil
}

type NativeImageReference struct {
	ImageID        string `json:"imageId,omitempty"`
	Reference      string `json:"reference"`
	InstallationID string `json:"installationId"`
	ArtifactSHA256 string `json:"artifactSha256"`
	Rollback       bool   `json:"rollback"`
	Pending        bool   `json:"pending,omitempty"`
	Enabled        bool   `json:"enabled"`
}

// NativeImageInventory enumerates current, disabled and rollback packages.
// A corrupt/missing artifact is an error, never a zero-reference result.
func (s *Store) NativeImageInventory() ([]NativeImageRecord, []NativeImageReference, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadState()
	if err != nil {
		return nil, nil, err
	}
	return s.nativeImageInventoryLocked(state)
}

func (s *Store) nativeImageInventoryLocked(state storeState) ([]NativeImageRecord, []NativeImageReference, error) {
	records := make([]NativeImageRecord, 0, len(state.NativeImages))
	for _, r := range state.NativeImages {
		records = append(records, r)
	}
	sort.Slice(records, func(i, j int) bool { return records[i].Reference < records[j].Reference })
	refs := []NativeImageReference{}
	for group, insts := range [][]Installation{state.Installations, state.Rollbacks} {
		for _, inst := range insts {
			for _, c := range inst.Components {
				if c.Kind != "app" {
					continue
				}
				raw, e := os.ReadFile(s.artifactPath(c.SHA256, nar.ExtensionApp))
				if e != nil || hashHex(raw) != c.SHA256 {
					return nil, nil, fmt.Errorf("native image reference: invalid component %s", c.ID)
				}
				d, e := nar.Decode(raw)
				if e != nil {
					continue // intact, but in a dropped format: it cannot run
				}
				if d.App != nil && d.App.Native != nil && d.App.NativeInstall == nil {
					refs = append(refs, NativeImageReference{Reference: d.App.Native.Image, ImageID: d.App.Native.ImageID, InstallationID: inst.ID, ArtifactSHA256: c.SHA256, Rollback: group == 1, Enabled: inst.Enabled})
				}
			}
		}
	}
	for _, stage := range state.NativeInstallStages {
		raw, e := os.ReadFile(s.artifactPath(stage.SHA256, stage.Extension))
		if e != nil || hashHex(raw) != stage.SHA256 {
			return nil, nil, errors.New("native image reference: invalid staged artifact")
		}
		preview, e := InspectArtifact("", raw)
		if e != nil {
			return nil, nil, e
		}
		for _, spec := range preview.NativeImages {
			refs = append(refs, NativeImageReference{Reference: spec.Image, ImageID: spec.ImageID, InstallationID: preview.ID, ArtifactSHA256: stage.SHA256, Pending: true})
		}
	}
	return records, refs, nil
}

// NativeImageGroup groups exact configuration identities even when several
// immutable registry names resolve to the same image. It is local package
// evidence, not proof of daemon-wide ownership or deletion eligibility.
type NativeImageGroup struct {
	ImageID           string   `json:"imageId"`
	References        []string `json:"references"`
	PackageReferences int      `json:"packageReferences"`
	PendingReferences int      `json:"pendingReferences"`
	SessionReferences uint64   `json:"sessionReferences"`
}

func GroupNativeImageReferences(records []NativeImageRecord, refs []NativeImageReference, sessions map[string]uint64) ([]NativeImageGroup, []string, error) {
	byRef := map[string]string{}
	groups := map[string]*NativeImageGroup{}
	unknown := map[string]bool{}
	bind := func(ref, id string) error {
		if id == "" {
			return nil
		}
		if existing := byRef[ref]; existing != "" && existing != id {
			return errors.New("conflicting native image inventory identity")
		}
		byRef[ref] = id
		if groups[id] == nil {
			groups[id] = &NativeImageGroup{ImageID: id, References: []string{}}
		}
		return nil
	}
	for _, r := range records {
		if err := bind(r.Reference, r.ImageID); err != nil {
			return nil, nil, err
		}
	}
	for _, r := range refs {
		if err := bind(r.Reference, r.ImageID); err != nil {
			return nil, nil, err
		}
	}
	for ref, id := range byRef {
		groups[id].References = append(groups[id].References, ref)
	}
	for _, r := range refs {
		if id := byRef[r.Reference]; id != "" {
			if r.Pending {
				groups[id].PendingReferences++
			} else {
				groups[id].PackageReferences++
			}
		} else {
			unknown[r.Reference] = true
		}
	}
	for ref, n := range sessions {
		if id := byRef[ref]; id != "" {
			groups[id].SessionReferences += n
		} else {
			unknown[ref] = true
		}
	}
	result := make([]NativeImageGroup, 0, len(groups))
	for _, g := range groups {
		sort.Strings(g.References)
		result = append(result, *g)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ImageID < result[j].ImageID })
	unresolved := make([]string, 0, len(unknown))
	for ref := range unknown {
		unresolved = append(unresolved, ref)
	}
	sort.Strings(unresolved)
	return result, unresolved, nil
}

// A recipe can produce a new configuration ID after garbage collection.
// This replacement is permitted only for an unreferenced old binding. The
// Core also holds the shared native lifecycle lock and verifies no live session
// refers to it. Pending stages still carry the exact same signed recipe.
func (s *Store) ReplaceUnusedNativeBuildApproval(ctx context.Context, oldID string, r NativeImageRecord) error {
	if !nar.IsNativeBuildReference(r.Reference) || oldID == "" {
		return errors.New("invalid native build replacement")
	}
	r.Status = "ready"
	r.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err := r.validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadState()
	if err != nil {
		return err
	}
	old, ok := state.NativeImages[r.Reference]
	if !ok || old.ImageID != oldID {
		return errors.New("native build approval changed")
	}
	_, refs, err := s.nativeImageInventoryLocked(state)
	if err != nil {
		return err
	}
	for _, ref := range refs {
		if !ref.Pending && ref.Reference == r.Reference {
			return errors.New("native build image still referenced by an installed or rollback package")
		}
	}
	if old, ok := state.NativeImages[r.Reference]; ok && old.ImageID == r.ImageID && r.BaseImageID == "" {
		r.BaseImageID = old.BaseImageID
	}
	state.NativeImages[r.Reference] = r
	return s.saveState(ctx, state)
}

// The manual/managed NAR store must not commit an unprepared build package
// even if a caller bypasses the normal install RPC. The regular Registry image
// contract remains unchanged.
func requirePreparedNativeBuilds(state storeState, preview ArtifactPreview, publications ...nar.NativeAPKPublication) error {
	if err := validateNativeAPKPublications(preview, publications); err != nil {
		return err
	}
	for _, spec := range preview.NativeImages {
		if !nar.IsNativeBuildReference(spec.Image) {
			continue
		}
		r, ok := state.NativeImages[spec.Image]
		if !preview.Signed || !ok || r.Status != "ready" || r.ArtifactSHA256 != preview.SHA256 {
			return errors.New("signed native build package has no verified prepared image")
		}
	}
	return nil
}

// NativeBuildRefreshArtifact returns the original installed signed artifact
// (including its enclosing bundle, if any). A matching recipe alone is not
// permission to replace a publisher approval. A different retained revision
// or pending install for this recipe must settle before refresh.
func (s *Store) NativeBuildRefreshArtifact(record NativeImageRecord) (ArtifactPreview, []byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadState()
	if err != nil {
		return ArtifactPreview{}, nil, err
	}
	return s.nativeBuildRefreshArtifactLocked(state, record)
}
func (s *Store) nativeBuildRefreshArtifactLocked(state storeState, record NativeImageRecord) (ArtifactPreview, []byte, error) {
	old, ok := state.NativeImages[record.Reference]
	if !ok || old != record || old.Status != "ready" || !nar.IsNativeBuildReference(old.Reference) {
		return ArtifactPreview{}, nil, errors.New("native build approval changed")
	}
	_, refs, err := s.nativeImageInventoryLocked(state)
	if err != nil {
		return ArtifactPreview{}, nil, err
	}
	var installed *Installation
	for _, ref := range refs {
		if ref.Reference != record.Reference {
			continue
		}
		if ref.Pending && ref.ArtifactSHA256 == record.ArtifactSHA256 {
			continue
		}
		if ref.Pending || ref.Rollback {
			return ArtifactPreview{}, nil, errors.New("native build has retained installation or rollback references")
		}
		for i := range state.Installations {
			inst := &state.Installations[i]
			if inst.ID == ref.InstallationID {
				if inst.SHA256 != record.ArtifactSHA256 || !inst.Signed {
					return ArtifactPreview{}, nil, errors.New("native build signed revision changed")
				}
				installed = inst
			}
		}
	}
	if installed == nil {
		return ArtifactPreview{}, nil, errors.New("native build installation unavailable")
	}
	raw, err := os.ReadFile(s.artifactPath(installed.SHA256, extensionForArtifactKind(installed.ArtifactKind)))
	if err != nil || hashHex(raw) != record.ArtifactSHA256 {
		return ArtifactPreview{}, nil, errors.New("native build artifact identity mismatch")
	}
	p, err := InspectArtifact("", raw)
	if err != nil || !p.Signed {
		return ArtifactPreview{}, nil, errors.New("native build artifact not verified")
	}
	return p, raw, nil
}

// Compare-and-swap only the derived output, never the signed recipe or its
// trust anchor. Caller holds the canonical component and native lifecycle locks
// and has verified absence of logical and physical sessions of the old image.
func (s *Store) RefreshNativeBuildApproval(ctx context.Context, old NativeImageRecord, id, baseID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadState()
	if err != nil {
		return err
	}
	if _, _, err = s.nativeBuildRefreshArtifactLocked(state, old); err != nil {
		return err
	}
	next := old
	next.ImageID = id
	next.BaseImageID = baseID
	next.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if baseID == "" {
		return errors.New("native build base missing")
	}
	if err = next.validate(); err != nil {
		return err
	}
	state.NativeImages[old.Reference] = next
	return s.saveState(ctx, state)
}
