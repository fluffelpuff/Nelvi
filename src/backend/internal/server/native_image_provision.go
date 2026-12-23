package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"nelvi/internal/authz"
	"net/http"
	"slices"
	"time"

	"nelvi/internal/nar"
	"nelvi/internal/narstore"
	"nelvi/internal/protocol"
	"nelvi/internal/repository"
	"nelvi/internal/runtimeprovider"
	"nelvi/internal/servicecontroller"
	"nelvi/internal/store"
)

// All administrator-driven package installation paths delegate to the same
// selected controller. No package is committed if image provisioning fails.
func (s *Server) prepareNativeArtifactImages(rc *requestContext, user store.PublicUser, preview narstore.ArtifactPreview, raw []byte, repositoryID string) error {
	if preview.NativeInstallV2 {
		return s.prepareNativeAPKArtifact(rc, user, preview, raw, repositoryID)
	}
	if len(preview.NativeImages) == 0 {
		return nil
	}
	ctx := rc.Context
	if ctx == nil {
		return errors.New("native image preparation requires request context")
	}
	timeout := 2 * time.Minute
	if rc.nativeInstall != nil {
		timeout = 14 * time.Minute
	}
	c, err := servicecontroller.NewClient(s.cfg.ServiceControllerURL, s.cfg.ServiceControllerToken, &http.Client{Timeout: timeout})
	if err != nil {
		return errors.New("native image provider unavailable")
	}
	if err := validateNativeImageDeclarations(preview.NativeImages); err != nil {
		return err
	}
	builds, buildKey, buildSource, err := s.trustedNativeBuildRecipes(preview, raw, repositoryID)
	if err != nil {
		return err
	}
	approved, err := s.approveNativeArtifactImages(ctx, preview, raw, repositoryID)
	if err != nil {
		return err
	}
	seen := map[string]string{}
	for _, spec := range preview.NativeImages {
		if err := spec.Validate(); err != nil {
			return err
		}
		if previous, exists := seen[spec.Image]; exists {
			if previous != spec.ImageID {
				return errors.New("conflicting native image declarations")
			}
			continue
		}
		if recipe, ok := builds[spec.Image]; ok {
			if err := s.prepareNativeBuild(rc, c, spec, recipe, nativeBuildArtifactSHA(raw), buildKey, buildSource); err != nil {
				return err
			}
			seen[spec.Image] = spec.ImageID
			continue
		}
		if rc.nativeInstall != nil {
			if approved[spec.Image] == "" {
				return errors.New("native image publisher trust changed")
			}
			if rc.nativeInstallProgress != nil {
				rc.nativeInstallProgress(store.JobProgress{Current: 2, Total: 3, Percent: 35, Phase: "provisioning", Message: "Preparing OCI image on the selected Docker engine"})
			}
		} else if pin, ok := approved[spec.Image]; ok {
			if err := s.awaitNativeImageJob(rc, user, spec, pin); err != nil {
				return err
			}
		}
		id, err := c.PrepareNativeImage(ctx, spec)
		if err == nil && spec.ImageID != "" && id != spec.ImageID {
			err = errors.New("native image preparation returned mismatching signed identity")
		}
		if pin, ok := approved[spec.Image]; ok {
			status := "ready"
			if err != nil {
				status = "failed"
			}
			if persistErr := s.narStore.SetNativeImageStatus(ctx, spec.Image, pin, status); persistErr != nil {
				return persistErr
			}
		}
		if err != nil {
			return err
		}
		seen[spec.Image] = spec.ImageID
	}
	if rc.nativeInstall != nil {
		authority, readErr := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		owner, ok := authority.User, authority.Found
		if readErr != nil {
			return readErr
		}
		if !ok || !technicalAdmin(owner) || (rc.request.Method == "repositories.install" && !authz.DecideSnapshot(authority, "nelvi.repositories.manage").Allowed) || (rc.request.Method != "repositories.install" && !authz.DecideSnapshot(authority, "nelvi.bundles.manage").Allowed) {
			return errors.New("native install owner no longer authorized")
		}
		current, err := s.approveNativeArtifactImages(ctx, preview, raw, repositoryID)
		if err != nil {
			return err
		}
		for _, spec := range preview.NativeImages {
			if nar.IsNativeBuildReference(spec.Image) {
				if !s.repositories.NativePublisherKeyCurrent(buildSource, buildKey.Publisher, buildKey.Fingerprint) {
					return errors.New("native build publisher trust changed before commit")
				}
				record, ok, e := s.narStore.NativeImageApproval(spec.Image)
				if e != nil || !ok || record.Status != "ready" {
					return errors.New("native build image not prepared")
				}
				continue
			}
			if current[spec.Image] == "" {
				return errors.New("native image publisher trust changed before commit")
			}
			if err := s.narStore.SetNativeImageStatus(ctx, spec.Image, spec.ImageID, "ready"); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}

func nativeImagePreparationFailed(id string, err error) protocol.Response {
	var complete nativeInstallCompleted
	if errors.As(err, &complete) {
		return protocol.OK(id, complete.Result)
	}
	var pending nativeImagePendingError
	if errors.As(err, &pending) {
		if pending.Install {
			return failureResponse(id, protocol.Error{Code: "NATIVE_INSTALL_PENDING", Message: err.Error(), Category: "application", Retryable: false, Details: map[string]string{"jobId": pending.ID}}, err)
		}
		return failureResponse(id, protocol.Error{Code: "NATIVE_IMAGE_PREPARATION_PENDING", Message: err.Error(), Category: "application", Retryable: true, Details: map[string]string{"jobId": pending.ID}}, err)
	}
	var api *servicecontroller.APIError
	if errors.As(err, &api) {
		if api.Status == 503 {
			if failure, ok := runtimeprovider.ParseNativeAPKFailure(api.Code, api.Message); ok {
				return failureResponse(id, protocol.Error{Code: failure.Code(), Message: failure.Error(), Category: "application", Retryable: true}, failure)
			}
		}
		if api.Status == 503 && api.Code == "NATIVE_RUNTIME_BASE_UNAVAILABLE" {
			return protocol.FailWith(id, protocol.Error{Code: api.Code, Message: api.Message, Category: "application", Retryable: true})
		}
		if (api.Status == 409 && api.Code == "NATIVE_RUNTIME_BASE_IDENTITY_INVALID") || (api.Status == 400 && api.Code == "NATIVE_RUNTIME_CONTRACT_INVALID") {
			return protocol.FailWith(id, protocol.Error{Code: api.Code, Message: api.Message, Category: "application", Retryable: false})
		}
	}
	return failureResponse(id, protocol.Error{Code: "NATIVE_IMAGE_PREPARATION_FAILED", Message: err.Error(), Category: "application", Retryable: true}, err)
}

// A publisher approval is established from the original signed bytes, not
// from a resolved/rewritten package, caller-supplied preview, or self-signature.
func (s *Server) approveNativeArtifactImages(ctx context.Context, preview narstore.ArtifactPreview, raw []byte, repositoryID string) (map[string]string, error) {
	approved := map[string]string{}
	if s.repositories == nil || len(raw) == 0 {
		return approved, nil
	}
	key, source, err := s.repositories.NativePublisherTrust(raw, repositoryID)
	if err != nil {
		// A revoked or colliding local signing key is not an implicit fallback
		// to an older image approval, including on inbox/rollback paths.
		if repositoryID == "" && preview.Signed && errors.Is(err, repository.ErrLocalPublisherRejected) {
			return nil, err
		}
		return approved, nil
	} // explicit existing operator approvals remain available
	signed, err := narstore.InspectArtifact("", raw)
	if err != nil {
		return nil, err
	}
	for _, spec := range preview.NativeImages {
		if spec.ImageID == "" {
			continue
		}
		if !slices.Contains(signed.NativeImages, spec) {
			return nil, errors.New("native image declaration differs from signed artifact")
		}
		if err := s.narStore.ApproveNativeImage(ctx, narstore.NativeImageRecord{Reference: spec.Image, ImageID: spec.ImageID, ArtifactSHA256: signed.SHA256, Publisher: key.Publisher, KeyFingerprint: key.Fingerprint, RepositoryID: source}); err != nil {
			return nil, err
		}
		approved[spec.Image] = spec.ImageID
	}
	return approved, nil
}

func (s *Server) handleNativeImageApproval(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", 405)
		return
	}
	if !s.requireServiceAuth(w, r) {
		return
	}
	var input struct {
		Reference string `json:"reference"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	d.DisallowUnknownFields()
	if d.Decode(&input) != nil || d.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid native image approval request", 400)
		return
	}
	if s.narStore == nil {
		http.Error(w, "native image store unavailable", 503)
		return
	}
	record, ok, err := s.narStore.NativeImageApproval(input.Reference)
	if err != nil {
		http.Error(w, "native image store unavailable", 503)
		return
	}
	if !ok || (nar.IsNativeBuildReference(input.Reference) && record.Status != "ready") {
		http.Error(w, "native image not approved", 403)
		return
	}
	writeRuntimeJSON(w, 200, map[string]string{"imageId": record.ImageID})
}

func validateNativeImageDeclarations(specs []nar.NativeAppSpec) error {
	pins := map[string]string{}
	for _, spec := range specs {
		if err := spec.Validate(); err != nil {
			return err
		}
		if old, ok := pins[spec.Image]; ok && old != spec.ImageID {
			return errors.New("conflicting native image declarations")
		}
		pins[spec.Image] = spec.ImageID
	}
	return nil
}

// A daemon observation adds container evidence from all workloads, including
// unrelated controllers. It does not cover inactive package references in
// other installations and therefore must never enable deletion by itself.
func (s *Server) observeNativeImageContainerReferences(rc *requestContext, groups []narstore.NativeImageGroup) (map[string]uint64, bool) {
	ids := make([]string, 0, len(groups))
	for _, group := range groups {
		ids = append(ids, group.ImageID)
	}
	if len(ids) == 0 {
		return nil, false
	}
	client, err := servicecontroller.NewClient(s.cfg.ServiceControllerURL, s.cfg.ServiceControllerToken, &http.Client{Timeout: 16 * time.Second})
	if err != nil {
		return nil, false
	}
	counts, err := client.NativeImageContainerReferences(rc.Context, ids)
	return counts, err == nil
}
