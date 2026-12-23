package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"nelvi/internal/authz"
	"strings"
	"time"

	"nelvi/internal/nar"
	"nelvi/internal/narstore"
	"nelvi/internal/protocol"
	"nelvi/internal/store"
	"nelvi/internal/worker"
)

const nativeInstallJobType = "native-image-install"

// A durable intent references the exact signed bytes staged in the canonical
// NAR store and the pinned current package identity. The worker queue does
// not carry large package bytes. Replay uses the existing install handlers.
type nativeInstallIntent struct {
	NativeAPK            bool            `json:"nativeAPK,omitempty"`
	ProviderID           string          `json:"providerId,omitempty"`
	RepositoryID         string          `json:"repositoryId,omitempty"`
	PublisherScope       string          `json:"publisherScope,omitempty"`
	PublisherFingerprint string          `json:"publisherFingerprint,omitempty"`
	StageKey             string          `json:"stageKey"`
	Method               string          `json:"method"`
	Params               json.RawMessage `json:"params"`
	InstallationID       string          `json:"installationId"`
	ArtifactSHA256       string          `json:"artifactSha256"`
	ResolvedSHA256       string          `json:"resolvedSha256"`
	CurrentSHA256        string          `json:"currentSha256"`
}

// Caller holds the canonical component lock. Returning a pending error releases
// it before a worker can enter the same canonical install handler.
func (s *Server) queueNativeInstall(rc *requestContext, user store.PublicUser, preview, resolved narstore.ArtifactPreview, raw []byte, repositoryID, currentSHA string) error {
	v2 := resolved.NativeInstallV2 || preview.NativeInstallV2
	var providerID, publisherScope, publisherFingerprint string
	if v2 {
		_, key, scope, err := s.trustedNativeAPKDeclarations(resolved, raw, repositoryID)
		if err != nil {
			return err
		}
		publisherScope, publisherFingerprint = scope, key.Fingerprint
		// Rollback must revalidate the exact historical revision; a new snapshot
		// must not masquerade as rollback. Mixed image/APK artifacts and interactive
		// OAuth are not admitted by this DEV v2 job path.
		if rc.request.Method == "nar.installations.rollback" || len(resolved.NativeImages) != 0 {
			return errors.New("native APK mixed contract or rollback preparation unavailable")
		}
		p, err := s.nativeAPKProvider(rc.Context)
		if err != nil {
			return err
		}
		providerID = p.ID
	}
	if rc.nativeInstall != nil {
		p := rc.nativeInstall
		if p.InstallationID != resolved.ID || p.ArtifactSHA256 != preview.SHA256 || p.ResolvedSHA256 != resolved.SHA256 || p.CurrentSHA256 != currentSHA || p.NativeAPK != v2 || (v2 && (p.ProviderID != providerID || p.RepositoryID != repositoryID || p.PublisherScope != publisherScope || p.PublisherFingerprint != publisherFingerprint)) {
			return errors.New("native installation source or current revision changed")
		}
		return nil
	}
	if len(resolved.NativeImages) == 0 && !v2 {
		return nil
	}
	// Packages with interactive OAuth callbacks stay on their original path.
	for _, c := range resolved.Components {
		if len(c.OAuthIntegrations) > 0 {
			if v2 {
				return errors.New("interactive OAuth installation requires its existing approval path")
			}
			return nil
		}
	}
	builds, _, _, err := s.trustedNativeBuildRecipes(resolved, raw, repositoryID)
	if err != nil {
		return err
	}
	approved, err := s.approveNativeArtifactImages(rc.Context, resolved, raw, repositoryID)
	if err != nil {
		return err
	}
	for _, spec := range resolved.NativeImages {
		if nar.IsNativeBuildReference(spec.Image) {
			if _, ok := builds[spec.Image]; !ok {
				return errors.New("native build recipe unavailable")
			}
			continue
		}
		if approved[spec.Image] == "" {
			if len(builds) > 0 {
				return errors.New("native build bundle requires all image publishers to be approved")
			}
			return nil
		}
	}
	if s.jobs == nil || s.workers == nil {
		return errors.New("native install worker unavailable")
	}
	var params map[string]json.RawMessage
	if json.Unmarshal(rc.request.Params, &params) != nil || params == nil {
		return errors.New("invalid native installation intent")
	}
	var expected string
	if v := params["expectedSha256"]; len(v) > 0 && (json.Unmarshal(v, &expected) != nil || (expected != "" && !strings.EqualFold(expected, preview.SHA256))) {
		return errors.New("native installation artifact changed")
	}
	if v := params["expectedCurrentSha256"]; len(v) > 0 && string(v) != "null" && (json.Unmarshal(v, &expected) != nil || !strings.EqualFold(expected, currentSHA)) {
		return narstore.ErrInstallationChanged
	}
	params["expectedSha256"], _ = json.Marshal(preview.SHA256)
	params["expectedCurrentSha256"], _ = json.Marshal(currentSHA)
	pinned, err := json.Marshal(params)
	if err != nil {
		return err
	}
	intent := nativeInstallIntent{NativeAPK: v2, ProviderID: providerID, Method: rc.request.Method, Params: pinned, InstallationID: resolved.ID, ArtifactSHA256: preview.SHA256, ResolvedSHA256: resolved.SHA256, CurrentSHA256: currentSHA}
	if v2 {
		intent.RepositoryID = repositoryID
		intent.PublisherScope = publisherScope
		intent.PublisherFingerprint = publisherFingerprint
	}
	encoded, err := json.Marshal(intent)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(encoded)
	key := hex.EncodeToString(digest[:])
	stageDigest := sha256.Sum256([]byte(user.ID + "\x00" + user.OrganizationID + "\x00" + key))
	intent.StageKey = hex.EncodeToString(stageDigest[:])
	if err := s.retainNativeImageIntents(rc.Context, resolved.NativeImages); err != nil {
		return err
	}
	if _, err := s.narStore.StageNativeInstallArtifact(rc.Context, intent.StageKey, raw); err != nil {
		return err
	}
	job, replay, err := s.jobs.Enqueue(rc.Context, store.EnqueueJobInput{OrganizationID: user.OrganizationID, Type: nativeInstallJobType, OwnerID: user.ID, OwnerUsername: user.Username, CommandID: "native.image.install", Payload: intent, MaxAttempts: 3, RetryStrategy: "fixed", TimeoutMs: int((30 * time.Minute).Milliseconds()), RequestID: rc.request.ID, TraceID: rc.traceID}, store.MutationMeta{OrganizationID: user.OrganizationID, Scope: user.ID + ":" + user.OrganizationID, Key: "native-install:" + key, Operation: "native.image.install", Fingerprint: key, IdempotencyTTL: time.Hour})
	if err != nil {
		return err
	}
	if replay {
		current, ok, readErr := s.jobs.Get(rc.Context, job.ID)
		if readErr != nil {
			return readErr
		}
		if !ok {
			return errors.New("native installation job record expired")
		}
		job = current
		if job.State == store.JobSuccess {
			var result any
			if json.Unmarshal(job.Result, &result) != nil {
				return errors.New("native install job result unavailable")
			}
			if err := s.cleanupNativeInstallStagesLocked(rc.Context); err != nil {
				return err
			}
			return nativeInstallCompleted{Result: result}
		}
		if job.State == store.JobFailed || job.State == store.JobDead || job.State == store.JobCancelled {
			job, err = s.jobs.Retry(rc.Context, job.ID)
			if err != nil {
				return err
			}
		}
	}
	s.workerJobUpdated(job)
	s.workers.Wake()
	return nativeImagePendingError{ID: job.ID, Install: true}
}

func (s *Server) executeNativeInstallJob(ctx context.Context, job store.WorkerJob, report func(store.JobProgress)) (any, *worker.ExecutionError) {
	fail := func(code, msg string, retry bool) (any, *worker.ExecutionError) {
		return nil, &worker.ExecutionError{Code: code, Message: msg, Retryable: retry}
	}
	var p nativeInstallIntent
	if json.Unmarshal(job.Payload, &p) != nil || p.InstallationID == "" || len(p.ArtifactSHA256) != 64 || len(p.ResolvedSHA256) != 64 {
		return fail("NATIVE_INSTALL_INVALID", "Invalid native install intent.", false)
	}
	authority, readErr := s.store.AuthorizationSnapshot(ctx, job.OwnerID, job.OrganizationID, "")
	user, ok := authority.User, authority.Found
	if readErr != nil {
		return fail("SERVICE_UNAVAILABLE", "State unavailable; retry.", true)
	}
	if !ok || !technicalAdmin(user) {
		return fail("NATIVE_INSTALL_FORBIDDEN", "Install owner is no longer authorized.", false)
	}
	switch p.Method {
	case "nar.artifacts.install", "nar.bundles.install", "nar.inbox.install", "nar.installations.rollback":
		if !authz.DecideSnapshot(authority, "nelvi.bundles.manage").Allowed {
			return fail("NATIVE_INSTALL_FORBIDDEN", "Install permission is no longer available.", false)
		}
	case "repositories.install":
		if !authz.DecideSnapshot(authority, "nelvi.repositories.manage").Allowed {
			return fail("NATIVE_INSTALL_FORBIDDEN", "Repository permission is no longer available.", false)
		}
	default:
		return fail("NATIVE_INSTALL_INVALID", "Unsupported native install intent.", false)
	}
	report(store.JobProgress{Current: 1, Total: 3, Percent: 10, Phase: "validation", Message: "Checking package, permissions and pinned revision"})
	// A crash after commit but before the queue acknowledgement must not replay
	// a repository upgrade or overwrite its rollback slot. Never regrant access
	// on a replay if the organization assignment is absent.
	guard, lockErr := s.locks.Acquire(ctx, "nar.component-store")
	if lockErr != nil {
		return fail("LOCK_UNAVAILABLE", "Coordination lock unavailable.", true)
	}
	defer guard.Release()
	unlock := guard.Release
	current, found, err := s.narStore.Get(p.InstallationID)
	if err != nil {
		unlock()
		return fail("NATIVE_INSTALL_STATE", "Installation state unavailable.", true)
	}
	if found && current.SHA256 == p.ResolvedSHA256 && p.CurrentSHA256 != p.ResolvedSHA256 && current.SourceType == narstore.SourceTypeManual && current.Status != "broken" {
		if p.NativeAPK {
			if len(current.NativeAPKPublications) == 0 {
				unlock()
				return fail("NATIVE_INSTALL_CHANGED", "Native APK publication cannot be confirmed.", false)
			}
			for _, receipt := range current.NativeAPKPublications {
				if receipt.ProviderID != p.ProviderID {
					unlock()
					return fail("NATIVE_INSTALL_CHANGED", "Native APK provider changed.", false)
				}
			}
		}
		if p.Method != "repositories.install" && p.Method != "nar.installations.rollback" && user.OrganizationID != "" {
			allowed, readErr := s.store.OrganizationBundleAllowed(ctx, user.OrganizationID, current.BundleID)
			if readErr != nil {
				return fail("NATIVE_INSTALL_STATE", "Organization assignment unavailable.", true)
			}
			if !allowed {
				unlock()
				return fail("NATIVE_INSTALL_ASSIGNMENT_UNCONFIRMED", "Package exists but the organization assignment cannot be confirmed.", false)
			}
		}
		unlock()
		s.wakeNARRuntimes()
		s.broadcastNARInstallation("installed", current)
		report(store.JobProgress{Current: 3, Total: 3, Percent: 100, Phase: "committed", Message: "Package commit already present"})
		return map[string]any{"installation": current}, nil
	}
	if current.SHA256 != p.CurrentSHA256 {
		unlock()
		return fail("NATIVE_INSTALL_CHANGED", "Installed package changed since the request.", false)
	}
	unlock()
	rc := &requestContext{Context: ctx, server: s, request: protocol.Request{Protocol: protocol.Name, Type: "request", ID: job.ID, Method: p.Method, Params: p.Params}, traceID: job.TraceID, startedAt: time.Now().UTC(), nativeInstall: &p, nativeInstallProgress: report, nativeInstallAttempt: job.Attempts, nativeInstallLeaseOwner: job.LeaseOwner}
	var result dispatchResult
	var handled bool
	if p.Method == "repositories.install" {
		result, handled = s.dispatchRepositories(rc, user)
	} else {
		result, handled = s.dispatchNAR(rc, user)
	}
	if !handled || !result.response.OK {
		if e := result.response.Error; e != nil {
			return fail(e.Code, e.Message, e.Retryable)
		}
		return fail("NATIVE_INSTALL_FAILED", "Native installation failed.", false)
	}
	report(store.JobProgress{Current: 3, Total: 3, Percent: 100, Phase: "committed", Message: "Native package installed"})
	return result.response.Result, nil
}

type nativeInstallCompleted struct{ Result any }

func (nativeInstallCompleted) Error() string { return "native package installation completed" }

// Reconcile after durable queue retention cleanup. Do not infer absence from
// a paginated UI list or a failed shared-state read. The same lock is held by
// all native package stage/enqueue entry points.
func (s *Server) cleanupNativeInstallStages() error {
	if s.narStore == nil || s.store == nil {
		return errors.New("native install reference authority unavailable")
	}
	guard, lockErr := s.locks.Acquire(context.Background(), "nar.component-store")
	if lockErr != nil {
		return lockErr
	}
	unlock := guard.Release
	defer unlock()
	return s.cleanupNativeInstallStagesLocked(guard.Context())
}

// Caller holds nar.component-store, including the stage/enqueue gap.
func (s *Server) cleanupNativeInstallStagesLocked(ctx context.Context) error {
	jobs, err := s.store.WorkerJobsSnapshot(ctx)
	if err != nil {
		return err
	}
	retained := map[string]bool{}
	for _, job := range jobs {
		if job.Type != nativeInstallJobType {
			continue
		}
		var intent nativeInstallIntent
		if json.Unmarshal(job.Payload, &intent) != nil || len(intent.StageKey) != 64 {
			return errors.New("native install job reference invalid")
		}
		if _, err := hex.DecodeString(intent.StageKey); err != nil || strings.ToLower(intent.StageKey) != intent.StageKey {
			return errors.New("native install job reference invalid")
		}
		// Successful jobs already committed; their staged bytes are not needed
		// on replay. Keep all other retained jobs, including manual retries.
		if job.State != store.JobSuccess {
			retained[intent.StageKey] = true
		}
	}
	_, err = s.narStore.ReconcileNativeInstallStages(ctx, retained)
	return err
}
