package narstore

import (
	"context"
	"errors"
	"os"
	"sort"

	"nelvi/internal/nar"
)

func validNativeAPKPublication(r nar.NativeAPKPublication) bool {
	return nar.ValidIdentifier(r.AppID) && nativeHash(r.ArtifactSHA256) && nativeHash(r.RevisionSHA256) && nativeHash(r.RootSHA256) && r.ProviderID != "" && len(r.ProviderID) <= 512
}

func validateNativeAPKPublications(preview ArtifactPreview, receipts []nar.NativeAPKPublication) error {
	if !preview.NativeInstallV2 && len(receipts) == 0 {
		return nil
	}
	bad := errors.New("native runtime v2 revision preparation unavailable or mismatched")
	if !preview.Signed || !preview.NativeInstallV2 || len(preview.NativeInstallDeclarations) == 0 || len(receipts) != len(preview.NativeInstallDeclarations) {
		return bad
	}
	expected := make(map[string]string, len(preview.NativeInstallDeclarations))
	for _, d := range preview.NativeInstallDeclarations {
		if _, exists := expected[d.AppID]; exists {
			return bad
		}
		expected[d.AppID] = d.ArtifactSHA256
	}
	provider := receipts[0].ProviderID
	for _, r := range receipts {
		if !validNativeAPKPublication(r) || r.ProviderID != provider || expected[r.AppID] != r.ArtifactSHA256 {
			return bad
		}
		delete(expected, r.AppID)
	}
	if len(expected) != 0 {
		return bad
	}
	return nil
}

func canonicalNativeAPKPublications(receipts []nar.NativeAPKPublication) []nar.NativeAPKPublication {
	out := append([]nar.NativeAPKPublication(nil), receipts...)
	sort.Slice(out, func(i, j int) bool { return out[i].AppID < out[j].AppID })
	return out
}

func nativeAPKPublicationsMap(receipts []nar.NativeAPKPublication) []any {
	out := make([]any, 0, len(receipts))
	for _, r := range canonicalNativeAPKPublications(receipts) {
		out = append(out, map[string]any{"appId": r.AppID, "artifactSha256": r.ArtifactSHA256, "revisionSha256": r.RevisionSHA256, "rootSha256": r.RootSHA256, "providerId": r.ProviderID})
	}
	return out
}

func nativeAPKPublicationsFromMap(raw any) ([]nar.NativeAPKPublication, error) {
	arr, ok := raw.([]any)
	if !ok {
		return nil, errors.New("invalid native APK publications")
	}
	seen := map[string]bool{}
	var out []nar.NativeAPKPublication
	for _, v := range arr {
		m, ok := v.(map[string]any)
		if !ok {
			return nil, errors.New("invalid native APK publication")
		}
		if err := onlyKeys(m, "appId", "artifactSha256", "revisionSha256", "rootSha256", "providerId"); err != nil {
			return nil, err
		}
		get := func(k string) string { s, _ := m[k].(string); return s }
		r := nar.NativeAPKPublication{AppID: get("appId"), ArtifactSHA256: get("artifactSha256"), RevisionSHA256: get("revisionSha256"), RootSHA256: get("rootSha256"), ProviderID: get("providerId")}
		if !validNativeAPKPublication(r) || seen[r.AppID] {
			return nil, errors.New("invalid or duplicate native APK publication")
		}
		seen[r.AppID] = true
		out = append(out, r)
	}
	return canonicalNativeAPKPublications(out), nil
}

func (i Installation) nativeAPKPublication(app, artifact string) nar.NativeAPKPublication {
	for _, r := range i.NativeAPKPublications {
		if r.AppID == app && r.ArtifactSHA256 == artifact {
			return r
		}
	}
	return nar.NativeAPKPublication{}
}

// Replace only the derived runtime revision, never the signed NAR or its metadata.
// The caller holds the component-store lock and has verified manager publication.
func (s *Store) MigrateNativeAPKPublication(ctx context.Context, id, sha string, old, updated nar.NativeAPKPublication) error {
	if !validNativeAPKPublication(old) || !validNativeAPKPublication(updated) || old.AppID != updated.AppID || old.ArtifactSHA256 != updated.ArtifactSHA256 || old.ProviderID != updated.ProviderID || (old.RevisionSHA256 == updated.RevisionSHA256 && old.RootSHA256 != updated.RootSHA256) {
		return errors.New("native APK migration identity mismatch")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadState()
	if err != nil {
		return err
	}
	for i := range state.Installations {
		inst := &state.Installations[i]
		if inst.ID != id {
			continue
		}
		if inst.SHA256 != sha || s.inspectInstallation(*inst).Status == "broken" {
			return ErrInstallationChanged
		}
		for j, r := range inst.NativeAPKPublications {
			if r == updated {
				return nil
			}
			if r != old {
				continue
			}
			inst.NativeAPKPublications[j] = updated
			return s.saveState(ctx, state)
		}
		break
	}
	return ErrInstallationChanged
}

func (s *Store) NativeAPKMigrationDeclaration(id, sha string, receipt nar.NativeAPKPublication) (nar.NativeInstallDeclaration, error) {
	var zero nar.NativeInstallDeclaration
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadState()
	if err != nil {
		return zero, err
	}
	for _, inst := range state.Installations {
		if inst.ID != id || inst.SHA256 != sha || s.inspectInstallation(inst).Status == "broken" || inst.nativeAPKPublication(receipt.AppID, receipt.ArtifactSHA256) != receipt {
			continue
		}
		raw, err := os.ReadFile(s.artifactPath(inst.SHA256, extensionForArtifactKind(inst.ArtifactKind)))
		if err != nil || hashHex(raw) != sha {
			return zero, ErrInstallationChanged
		}
		preview, err := InspectArtifact("", raw)
		if err != nil || !preview.Signed || validateNativeAPKPublications(preview, inst.NativeAPKPublications) != nil {
			return zero, ErrInstallationChanged
		}
		for _, d := range preview.NativeInstallDeclarations {
			if d.AppID == receipt.AppID && d.ArtifactSHA256 == receipt.ArtifactSHA256 {
				return d, nil
			}
		}
	}
	return zero, ErrInstallationChanged
}
