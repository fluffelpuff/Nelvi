package narstore

import (
	"context"
	"errors"
	"os"

	"nelvi/internal/nar"
)

// A native install stage is a reference into the canonical content-addressed
// NAR store, not a second package store. Retain the exact signed bytes while a
// durable install intent is outstanding, even if its upload/inbox is removed.
type nativeInstallStage struct{ SHA256, Extension string }

func nativeInstallStagesMap(stages map[string]nativeInstallStage) map[string]any {
	out := make(map[string]any, len(stages))
	for key, stage := range stages {
		out[key] = map[string]any{"sha256": stage.SHA256, "extension": stage.Extension}
	}
	return out
}
func nativeInstallStagesFromMap(raw any) (map[string]nativeInstallStage, error) {
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil, errors.New("invalid native install stages")
	}
	out := make(map[string]nativeInstallStage, len(obj))
	for key, v := range obj {
		m, ok := v.(map[string]any)
		if !ok || !nativeHash(key) {
			return nil, errors.New("invalid native install stage")
		}
		if err := onlyKeys(m, "sha256", "extension"); err != nil {
			return nil, err
		}
		sha, _ := m["sha256"].(string)
		ext, _ := m["extension"].(string)
		if !nativeHash(sha) || (ext != nar.ExtensionApp && ext != nar.ExtensionBundle) {
			return nil, errors.New("invalid native install stage reference")
		}
		out[key] = nativeInstallStage{SHA256: sha, Extension: ext}
	}
	return out, nil
}

func (s *Store) StageNativeInstallArtifact(ctx context.Context, key string, raw []byte) (ArtifactPreview, error) {
	if !nativeHash(key) {
		return ArtifactPreview{}, errors.New("invalid native install stage key")
	}
	preview, err := InspectArtifact("", raw)
	if err != nil {
		return ArtifactPreview{}, err
	}
	if !preview.Signed || (!preview.NativeInstallV2 && len(preview.NativeImages) == 0) || (preview.Extension != nar.ExtensionApp && preview.Extension != nar.ExtensionBundle) {
		return ArtifactPreview{}, errors.New("signed native installation artifact required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadState()
	if err != nil {
		return ArtifactPreview{}, err
	}
	stage := nativeInstallStage{SHA256: preview.SHA256, Extension: preview.Extension}
	if old, ok := state.NativeInstallStages[key]; ok && old != stage {
		return ArtifactPreview{}, errors.New("native install stage identity conflict")
	}
	if err := s.writeArtifact(stage.SHA256, stage.Extension, raw); err != nil {
		return ArtifactPreview{}, err
	}
	if state.NativeInstallStages == nil {
		state.NativeInstallStages = map[string]nativeInstallStage{}
	}
	state.NativeInstallStages[key] = stage
	return preview, s.saveState(ctx, state)
}

func (s *Store) ReadNativeInstallArtifact(key, sha string) (string, []byte, error) {
	if !nativeHash(key) || !nativeHash(sha) {
		return "", nil, errors.New("invalid native install stage identity")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadState()
	if err != nil {
		return "", nil, err
	}
	stage, ok := state.NativeInstallStages[key]
	if !ok || stage.SHA256 != sha {
		return "", nil, errors.New("native install stage unavailable")
	}
	raw, err := os.ReadFile(s.artifactPath(stage.SHA256, stage.Extension))
	if err != nil {
		return "", nil, err
	}
	if hashHex(raw) != sha {
		return "", nil, errors.New("native install stage content changed")
	}
	preview, err := InspectArtifact("", raw)
	if err != nil {
		return "", nil, err
	}
	if preview.Extension != stage.Extension || !preview.Signed || (!preview.NativeInstallV2 && len(preview.NativeImages) == 0) {
		return "", nil, errors.New("native install stage contract changed")
	}
	return preview.ID + preview.Extension, raw, nil
}

// Release removes only this intent's reference. The normal NAR garbage
// collector still owns deletion of package artifacts and rollback protection.
func (s *Store) ReleaseNativeInstallArtifact(ctx context.Context, key string) error {
	if !nativeHash(key) {
		return errors.New("invalid native install stage identity")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadState()
	if err != nil {
		return err
	}
	if _, ok := state.NativeInstallStages[key]; !ok {
		return nil
	}
	delete(state.NativeInstallStages, key)
	return s.saveState(ctx, state)
}

// ReconcileNativeInstallStages releases only intent references absent from a
// complete durable job snapshot. The caller holds the component-store lock
// across the snapshot and this operation, including the stage/enqueue gap.
// Retained failed/cancelled jobs remain retryable until queue retention expires.
func (s *Store) ReconcileNativeInstallStages(ctx context.Context, retained map[string]bool) (int, error) {
	if retained == nil {
		return 0, errors.New("native install job reference snapshot required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadState()
	if err != nil {
		return 0, err
	}
	removed := 0
	for key := range state.NativeInstallStages {
		if !retained[key] {
			delete(state.NativeInstallStages, key)
			removed++
		}
	}
	if removed == 0 {
		return 0, nil
	}
	if err := s.saveState(ctx, state); err != nil {
		return 0, err
	}
	return removed, s.gcLocked(state)
}
