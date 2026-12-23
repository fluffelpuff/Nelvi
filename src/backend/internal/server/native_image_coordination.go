package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"time"

	"nelvi/internal/nar"
	"nelvi/internal/runtimeprovider"
	"nelvi/internal/servicecontroller"
	"nelvi/internal/store"
)

// Pin the durable intent before staging/enqueueing any signed package. The
// component lock prevents the periodic snapshot from releasing it before
// the corresponding canonical job/stage becomes visible.
func (s *Server) retainNativeImageIntents(ctx context.Context, specs []nar.NativeAppSpec) error {
	claims := make([]servicecontroller.NativeImageClaim, 0, len(specs))
	for _, spec := range specs {
		if nar.IsNativeBuildReference(spec.Image) {
			record, ok, err := s.narStore.NativeImageApproval(spec.Image)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			spec.ImageID = record.ImageID
		}
		claims = append(claims, servicecontroller.NativeImageClaim{Reference: spec.Image, ImageID: spec.ImageID})
	}
	if len(claims) == 0 {
		return nil
	}
	client, err := servicecontroller.NewClient(s.cfg.ServiceControllerURL, s.cfg.ServiceControllerToken, &http.Client{Timeout: 32 * time.Second})
	if err != nil {
		return err
	}
	return client.RetainNativeImageClaims(ctx, claims)
}

// Keep package references (including disabled, staged and rollback packages),
// all non-terminated sessions and retained preparation jobs. A failed read is
// never an empty inventory. The caller owns both existing lifecycle locks.
func (s *Server) nativeImageReferenceSnapshot(ctx context.Context) (servicecontroller.NativeImageReferenceSnapshot, error) {
	snapshot := servicecontroller.NativeImageReferenceSnapshot{CoreStartedAt: s.startedAt, Claims: []servicecontroller.NativeImageClaim{}}
	if s.narStore == nil || s.runtime == nil || s.store == nil {
		return snapshot, errors.New("native image reference authority unavailable")
	}
	records, refs, err := s.narStore.NativeImageInventory()
	if err != nil {
		return snapshot, err
	}
	claims := map[servicecontroller.NativeImageClaim]bool{}
	add := func(ref, id string) { claims[servicecontroller.NativeImageClaim{Reference: ref, ImageID: id}] = true }
	byRef := map[string]string{}
	for _, record := range records {
		byRef[record.Reference] = record.ImageID
	}
	for _, ref := range refs {
		if nar.IsNativeBuildReference(ref.Reference) {
			if id := byRef[ref.Reference]; id != "" {
				ref.ImageID = id
			} else if ref.Pending {
				continue
			} else {
				return snapshot, errors.New("installed native build image binding missing")
			}
		}
		add(ref.Reference, ref.ImageID)
	}
	sessions, err := s.runtime.ListSessions(ctx, "", "")
	if err != nil {
		return snapshot, err
	}
	for _, session := range sessions {
		if session.Native != nil && session.State != runtimeprovider.SessionTerminated {
			if session.Native.RevisionSHA256 != "" {
				if _, err := runtimeprovider.NormalizeSession(session); err != nil {
					return snapshot, err
				}
				continue
			}
			ref, id := session.Native.Spec.Image, session.Native.Spec.ImageID
			if nar.IsNativeBuildReference(ref) {
				if id == "" || id != byRef[ref] {
					return snapshot, errors.New("native session build image binding missing")
				}
			}
			add(ref, id)
		}
	}
	jobs, err := s.store.WorkerJobsSnapshot(ctx)
	if err != nil {
		return snapshot, err
	}
	for _, job := range jobs {
		if job.Type != nativeImageJobType || job.State == store.JobSuccess {
			continue
		}
		var p nativeImageJobPayload
		if json.Unmarshal(job.Payload, &p) != nil || p.Spec.Validate() != nil {
			return snapshot, errors.New("invalid retained native image job")
		}
		add(p.Spec.Image, p.Spec.ImageID)
	}
	for claim := range claims {
		snapshot.Claims = append(snapshot.Claims, claim)
	}
	sort.Slice(snapshot.Claims, func(i, j int) bool {
		a, b := snapshot.Claims[i], snapshot.Claims[j]
		if a.Reference == b.Reference {
			return a.ImageID < b.ImageID
		}
		return a.Reference < b.Reference
	})
	return snapshot, nil
}

// Reuse the existing Core cleanup cadence and locks. No separate scheduler or
// database. Unavailable/maintenance providers defer collection, not app use.
func (s *Server) reconcileNativeImageReferences() {
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	if s.cfg.SafeMode || s.cfg.RecoveryMode || s.runtime == nil || s.locks == nil {
		return
	}
	providers, err := s.runtime.ListProviders(ctx, time.Time{})
	if err != nil {
		return
	}
	managed := false
	for _, p := range providers {
		if p.Metadata["managedNative"] == true && s.installedProviderEnabled(p) && p.State == runtimeprovider.ProviderOnline {
			managed = true
			break
		}
	}
	if !managed {
		return
	}
	guard, lockErr := s.locks.Acquire(ctx, "nar.component-store")
	if lockErr != nil {
		s.observeDependency("locks", lockErr)
		return
	}
	ctx = guard.Context()
	unlock := guard.Release
	defer unlock()
	release, err := s.runtime.LockNativeLifecycle(ctx)
	if err != nil {
		return
	}
	defer release()
	if ctx.Err() != nil {
		return
	}
	snapshot, err := s.nativeImageReferenceSnapshot(ctx)
	if err != nil {
		return
	}
	client, err := servicecontroller.NewClient(s.cfg.ServiceControllerURL, s.cfg.ServiceControllerToken, &http.Client{Timeout: 32 * time.Second})
	if err != nil {
		return
	}
	result, err := client.ReconcileNativeImageReferences(ctx, snapshot)
	if s.logger != nil {
		if err != nil {
			s.logger.Warn("native.images.collection_deferred", map[string]any{"error": err.Error()})
		} else if result.Removed > 0 {
			s.logger.Info("native.images.collected", map[string]any{"count": result.Removed})
		}
	}
}
