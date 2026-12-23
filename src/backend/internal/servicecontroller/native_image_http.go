package servicecontroller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"nelvi/internal/nar"
)

// Private Core-to-controller operation, never exposed as a user Docker API.
func (a *httpAPI) prepareNativeImage(w http.ResponseWriter, r *http.Request) {
	if !a.authorized(w, r) {
		return
	}
	provisioner, ok := a.controller.(interface {
		PrepareNativeImage(context.Context, nar.NativeAppSpec) (string, error)
	})
	if !ok {
		writeError(w, 503, "NATIVE_IMAGE_PROVIDER_UNAVAILABLE", "native image provider unavailable")
		return
	}
	var input nativeImagePrepareInput
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, nar.MaxNativeBuildBytes+4096))
	d.DisallowUnknownFields()
	if d.Decode(&input) != nil || d.Decode(new(any)) != io.EOF || input.NativeAppSpec.Validate() != nil {
		writeError(w, 400, "INVALID_NATIVE_IMAGE", "invalid native image declaration")
		return
	}
	if input.RequireCurrentBase && (input.Recipe == nil || input.ImageID != "") {
		writeError(w, 400, "INVALID_NATIVE_IMAGE", "current base requires unbound recipe")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 14*time.Minute)
	defer cancel()
	var id string
	var err error
	if input.Recipe != nil {
		_, ref, validationErr := nar.NativeBuildResource(*input.Recipe)
		if validationErr != nil || ref != input.Image {
			writeError(w, 400, "NATIVE_RUNTIME_CONTRACT_INVALID", "invalid native runtime build contract")
			return
		}
		builder, ok := a.controller.(interface {
			BuildNativeImage(context.Context, nar.NativeAppSpec, nar.NativeBuildRecipe) (string, error)
		})
		if !ok {
			writeError(w, 503, "NATIVE_BUILD_UNAVAILABLE", "native build provider unavailable")
			return
		}
		id, err = builder.BuildNativeImage(ctx, input.NativeAppSpec, *input.Recipe)
	} else {
		id, err = provisioner.PrepareNativeImage(ctx, input.NativeAppSpec)
	}
	if err != nil {
		if errors.Is(err, errNativeRuntimeBaseUnavailable) {
			writeError(w, 503, "NATIVE_RUNTIME_BASE_UNAVAILABLE", err.Error())
			return
		}
		if errors.Is(err, errNativeRuntimeBaseIdentity) {
			writeError(w, 409, "NATIVE_RUNTIME_BASE_IDENTITY_INVALID", err.Error())
			return
		}
		writeError(w, 503, "NATIVE_IMAGE_PREPARATION_FAILED", err.Error())
		return
	}
	if input.RequireCurrentBase {
		verifier, ok := a.controller.(interface {
			VerifyNativeBuildBase(context.Context, string, string) (string, error)
		})
		if !ok {
			writeError(w, 503, "NATIVE_BUILD_UNAVAILABLE", "current base verification unavailable")
			return
		}
		base, e := verifier.VerifyNativeBuildBase(ctx, id, input.Image)
		if e != nil {
			writeError(w, 503, "NATIVE_RUNTIME_BASE_UNAVAILABLE", "current base verification failed")
			return
		}
		writeJSON(w, 200, map[string]string{"imageId": id, "baseImageId": base})
		return
	}
	writeJSON(w, 200, map[string]string{"imageId": id})
}

type nativeImagePrepareInput struct {
	nar.NativeAppSpec
	Recipe             *nar.NativeBuildRecipe `json:"recipe,omitempty"`
	RequireCurrentBase bool                   `json:"requireCurrentBase,omitempty"`
}

func (c *Client) PrepareNativeImage(ctx context.Context, spec nar.NativeAppSpec) (string, error) {
	return c.prepareNativeImageRequest(ctx, nativeImagePrepareInput{NativeAppSpec: spec})
}
func (c *Client) BuildNativeImage(ctx context.Context, spec nar.NativeAppSpec, recipe nar.NativeBuildRecipe) (string, error) {
	_, ref, err := nar.NativeBuildResource(recipe)
	if err != nil || ref != spec.Image {
		return "", errors.New("invalid native build recipe")
	}
	return c.prepareNativeImageRequest(ctx, nativeImagePrepareInput{NativeAppSpec: spec, Recipe: &recipe})
}
func (c *Client) prepareNativeImageRequest(ctx context.Context, input nativeImagePrepareInput) (string, error) {
	id, _, err := c.nativeImageRequest(ctx, input)
	return id, err
}

func (c *Client) BuildNativeImageForCurrentBase(ctx context.Context, spec nar.NativeAppSpec, recipe nar.NativeBuildRecipe) (string, string, error) {
	_, ref, err := nar.NativeBuildResource(recipe)
	if err != nil || ref != spec.Image || spec.ImageID != "" {
		return "", "", errors.New("invalid native build refresh recipe")
	}
	return c.nativeImageRequest(ctx, nativeImagePrepareInput{NativeAppSpec: spec, Recipe: &recipe, RequireCurrentBase: true})
}

func (c *Client) nativeImageRequest(ctx context.Context, input nativeImagePrepareInput) (string, string, error) {
	spec := input.NativeAppSpec
	if err := spec.Validate(); err != nil {
		return "", "", err
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return "", "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/native-images/prepare", bytes.NewReader(raw))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	var out struct {
		ImageID     string `json:"imageId"`
		BaseImageID string `json:"baseImageId"`
	}
	if err = c.do(req, &out); err != nil {
		return "", "", err
	}
	if !validNativeImageID(out.ImageID) {
		return "", "", errors.New("native image preparation returned invalid identity")
	}
	if input.RequireCurrentBase && !validNativeImageID(out.BaseImageID) {
		return "", "", errors.New("native build base identity unavailable")
	}
	return out.ImageID, out.BaseImageID, nil
}

// Only the Core can request the daemon-scoped, read-only reference counts.
func (a *httpAPI) nativeImageContainerReferences(w http.ResponseWriter, r *http.Request) {
	if !a.authorized(w, r) {
		return
	}
	observer, ok := a.controller.(interface {
		NativeImageContainerReferences(context.Context, []string) (map[string]uint64, error)
	})
	if !ok {
		writeError(w, 503, "NATIVE_IMAGE_PROVIDER_UNAVAILABLE", "native image provider unavailable")
		return
	}
	var input struct {
		ImageIDs []string `json:"imageIds"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 80<<10))
	d.DisallowUnknownFields()
	if d.Decode(&input) != nil || d.Decode(new(any)) != io.EOF || len(input.ImageIDs) > 1024 {
		writeError(w, 400, "INVALID_NATIVE_IMAGE", "invalid image identity list")
		return
	}
	for _, id := range input.ImageIDs {
		if !validNativeImageID(id) {
			writeError(w, 400, "INVALID_NATIVE_IMAGE", "invalid image identity")
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	counts, err := observer.NativeImageContainerReferences(ctx, input.ImageIDs)
	if err != nil {
		writeError(w, 503, "NATIVE_IMAGE_REFERENCES_UNAVAILABLE", "daemon image references unavailable")
		return
	}
	writeJSON(w, 200, counts)
}

func (c *Client) NativeImageContainerReferences(ctx context.Context, ids []string) (map[string]uint64, error) {
	if len(ids) > 1024 {
		return nil, errors.New("native image reference observation exceeds bound")
	}
	unique := map[string]bool{}
	for _, id := range ids {
		if !validNativeImageID(id) {
			return nil, errors.New("invalid native image identity")
		}
		unique[id] = true
	}
	raw, err := json.Marshal(struct {
		ImageIDs []string `json:"imageIds"`
	}{ids})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/native-images/container-references", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	var counts map[string]uint64
	if err := c.do(req, &counts); err != nil {
		return nil, err
	}
	if counts == nil || len(counts) != len(unique) {
		return nil, errors.New("incomplete daemon image reference observation")
	}
	for id := range unique {
		if _, ok := counts[id]; !ok {
			return nil, errors.New("incomplete daemon image reference observation")
		}
	}
	return counts, nil
}

// The authenticated Core provides its full canonical reference snapshot. It
// cannot request arbitrary image deletion or another installation's pin set.
func (a *httpAPI) reconcileNativeImageReferences(w http.ResponseWriter, r *http.Request) {
	if !a.authorized(w, r) {
		return
	}
	reconciler, ok := a.controller.(interface {
		ReconcileNativeImageReferences(context.Context, NativeImageReferenceSnapshot) (NativeImageCollection, error)
	})
	if !ok {
		writeError(w, 503, "NATIVE_IMAGE_PROVIDER_UNAVAILABLE", "native image coordination unavailable")
		return
	}
	var snapshot NativeImageReferenceSnapshot
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
	d.DisallowUnknownFields()
	if d.Decode(&snapshot) != nil || d.Decode(new(any)) != io.EOF || snapshot.Claims == nil || len(snapshot.Claims) > 1024 {
		writeError(w, 400, "INVALID_NATIVE_IMAGE", "invalid native image reference snapshot")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	result, err := reconciler.ReconcileNativeImageReferences(ctx, snapshot)
	if err != nil {
		writeError(w, 503, "NATIVE_IMAGE_COORDINATION_UNAVAILABLE", err.Error())
		return
	}
	writeJSON(w, 200, result)
}

func (c *Client) ReconcileNativeImageReferences(ctx context.Context, snapshot NativeImageReferenceSnapshot) (NativeImageCollection, error) {
	var result NativeImageCollection
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return result, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/native-images/reconcile-references", bytes.NewReader(raw))
	if err != nil {
		return result, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	err = c.do(req, &result)
	return result, err
}

func (a *httpAPI) retainNativeImageClaims(w http.ResponseWriter, r *http.Request) {
	if !a.authorized(w, r) {
		return
	}
	retainer, ok := a.controller.(interface {
		RetainNativeImageClaims(context.Context, []NativeImageClaim) error
	})
	if !ok {
		writeError(w, 503, "NATIVE_IMAGE_PROVIDER_UNAVAILABLE", "native image coordination unavailable")
		return
	}
	var claims []NativeImageClaim
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
	d.DisallowUnknownFields()
	if d.Decode(&claims) != nil || d.Decode(new(any)) != io.EOF || len(claims) == 0 || len(claims) > 1024 {
		writeError(w, 400, "INVALID_NATIVE_IMAGE", "invalid native image retention claims")
		return
	}
	for _, claim := range claims {
		if !validNativeClaim(claim) {
			writeError(w, 400, "INVALID_NATIVE_IMAGE", "invalid native image retention claim")
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := retainer.RetainNativeImageClaims(ctx, claims); err != nil {
		writeError(w, 503, "NATIVE_IMAGE_COORDINATION_UNAVAILABLE", err.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"retained": true})
}

func (c *Client) RetainNativeImageClaims(ctx context.Context, claims []NativeImageClaim) error {
	raw, err := json.Marshal(claims)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/native-images/retain", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	var out struct {
		Retained bool `json:"retained"`
	}
	if err = c.do(req, &out); err != nil {
		return err
	}
	if !out.Retained {
		return errors.New("native image retention not confirmed")
	}
	return nil
}
