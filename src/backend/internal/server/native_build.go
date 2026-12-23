package server

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"

	"nelvi/internal/nar"
	"nelvi/internal/narstore"
	"nelvi/internal/repository"
	"nelvi/internal/runtimeprovider"
	"nelvi/internal/servicecontroller"
	"nelvi/internal/store"
)

// Derive recipes solely from the exact trusted artifact bytes (including a
// signed bundle's embedded artifacts), never from a preview or request DTO.
func (s *Server) trustedNativeBuildRecipes(preview narstore.ArtifactPreview, raw []byte, repositoryID string) (map[string]nar.NativeBuildRecipe, repository.PublisherKey, string, error) {
	recipes := map[string]nar.NativeBuildRecipe{}
	var key repository.PublisherKey
	needed := false
	for _, spec := range preview.NativeImages {
		if nar.IsNativeBuildReference(spec.Image) {
			needed = true
			break
		}
	}
	if !needed {
		return recipes, key, "", nil
	}
	if s.repositories == nil || len(raw) == 0 {
		return nil, key, "", errors.New("native build publisher trust unavailable")
	}
	key, source, err := s.repositories.NativePublisherTrust(raw, repositoryID)
	if err != nil {
		return nil, key, "", err
	}
	doc, err := nar.Decode(raw)
	if err != nil {
		return nil, key, "", err
	}
	signed := []nar.NativeAppSpec{}
	add := func(d *nar.Document) error {
		if d.App == nil || d.App.Native == nil || !nar.IsNativeBuildReference(d.App.Native.Image) {
			return nil
		}
		recipe, e := d.NativeBuildRecipe()
		if e != nil {
			return e
		}
		recipes[d.App.Native.Image] = recipe
		signed = append(signed, *d.App.Native)
		return nil
	}
	if err = add(doc); err != nil {
		return nil, key, "", err
	}
	if doc.Bundle != nil {
		for _, component := range doc.Bundle.Components {
			d, e := nar.Decode(component.Artifact)
			if e != nil {
				return nil, key, "", e
			}
			if e = add(d); e != nil {
				return nil, key, "", e
			}
		}
	}
	for _, spec := range preview.NativeImages {
		if nar.IsNativeBuildReference(spec.Image) && !slices.Contains(signed, spec) {
			return nil, key, "", errors.New("native build declaration differs from signed artifact")
		}
	}
	return recipes, key, source, nil
}

func (s *Server) prepareNativeBuild(rc *requestContext, c *servicecontroller.Client, spec nar.NativeAppSpec, recipe nar.NativeBuildRecipe, artifactSHA string, key repository.PublisherKey, source string) error {
	if rc.nativeInstall == nil {
		return errors.New("native build requires a persistent installation job")
	}
	if !s.repositories.NativePublisherKeyCurrent(source, key.Publisher, key.Fingerprint) {
		return errors.New("native build publisher trust changed")
	}
	if rc.nativeInstallProgress != nil {
		rc.nativeInstallProgress(store.JobProgress{Current: 2, Total: 3, Percent: 35, Phase: "provisioning", Message: "Building native image on the selected Docker engine"})
	}
	record, exists, err := s.narStore.NativeImageApproval(spec.Image)
	if err != nil {
		return err
	}
	// The output ID is assigned by the managed builder. Existing bindings are
	// immutable; do not silently replace an image needed for recovery/rollback.
	var replaceUnused bool
	if exists {
		spec.ImageID = record.ImageID
		if s.runtime == nil {
			return errors.New("native lifecycle unavailable")
		}
		release, e := s.runtime.LockNativeLifecycle(rc.Context)
		if e != nil {
			return e
		}
		defer release()
		_, refs, e := s.narStore.NativeImageInventory()
		if e != nil {
			return e
		}
		active := false
		for _, r := range refs {
			if !r.Pending && r.Reference == spec.Image {
				active = true
				break
			}
		}
		sessions, e := s.runtime.ListSessions(rc.Context, "", "")
		if e != nil {
			return e
		}
		for _, session := range sessions {
			if session.Native != nil && session.Native.Spec.Image == spec.Image && session.State != runtimeprovider.SessionTerminated {
				active = true
				break
			}
		}
		if !active {
			replaceUnused = true
			spec.ImageID = ""
		}
	}
	id, err := c.BuildNativeImage(rc.Context, spec, recipe)
	if err != nil {
		return err
	}
	if exists && id != record.ImageID && !replaceUnused {
		return errors.New("native build output identity changed")
	}
	if !s.repositories.NativePublisherKeyCurrent(source, key.Publisher, key.Fingerprint) {
		return errors.New("native build publisher trust changed before commit")
	}
	next := narstore.NativeImageRecord{Reference: spec.Image, ImageID: id, ArtifactSHA256: artifactSHA, Publisher: key.Publisher, KeyFingerprint: key.Fingerprint, RepositoryID: source}
	if replaceUnused && id != record.ImageID {
		return s.narStore.ReplaceUnusedNativeBuildApproval(rc.Context, record.ImageID, next)
	}
	return s.narStore.ApproveNativeImage(rc.Context, next)
}

func nativeBuildArtifactSHA(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
