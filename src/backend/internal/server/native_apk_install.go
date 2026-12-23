package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"nelvi/internal/authz"
	"net/http"
	"time"

	"nelvi/internal/nar"
	"nelvi/internal/narstore"
	"nelvi/internal/runtimeprovider"
	"nelvi/internal/servicecontroller"
	"nelvi/internal/store"
)

// A v2 installation may only target the unique enabled managed v2 provider.
// A missing/ambiguous provider is never a reason to use the v1 image path.
func (s *Server) nativeAPKProvider(ctx context.Context) (runtimeprovider.Provider, error) {
	var out runtimeprovider.Provider
	bad := errors.New("native runtime v2 revision preparation unavailable")
	if s.runtime == nil || ctx == nil || ctx.Err() != nil {
		return out, bad
	}
	providers, err := s.activeRuntimeProviders(ctx)
	if err != nil {
		return out, bad
	}
	for _, p := range providers {
		if p.Kind != "native-linux" || p.State != runtimeprovider.ProviderOnline || p.Metadata["nativeRuntimeContract"] != runtimeprovider.NativeRuntimeV2Contract || !runtimeprovider.NativeProviderLifecycle(p).Known() || !s.installedProviderEnabled(p) || !runtimeprovider.HasCapabilities(p, installedNativeCapabilities()) || p.Endpoint != s.cfg.ServiceControllerURL {
			continue
		}
		if out.ID != "" {
			return runtimeprovider.Provider{}, bad
		}
		out = p
	}
	if out.ID == "" {
		return out, bad
	}
	return out, nil
}

// Re-read the canonical job and signed staged bytes on every controller lease
// renewal. A stale claim, cancelled job, revoked permission, changed package
// or provider generation must not continue an installation.
func (s *Server) nativeAPKInstallDeclaration(ctx context.Context, proof runtimeprovider.NativeAPKInstallProof) (nar.NativeInstallDeclaration, error) {
	var zero nar.NativeInstallDeclaration
	deny := errors.New("native APK install authorization denied")
	if !proof.Valid() || ctx.Err() != nil || s.jobs == nil || s.narStore == nil {
		return zero, deny
	}
	if proof.Migration != nil {
		return s.nativeAPKMigrationDeclaration(ctx, proof)
	}
	p, err := s.nativeAPKProvider(ctx)
	if err != nil || p.ID != proof.ProviderID || runtimeprovider.NativeProviderLifecycle(p) != proof.Generation {
		return zero, deny
	}
	job, ok, jobReadErr := s.jobs.Get(ctx, proof.JobID)
	if jobReadErr != nil {
		return zero, jobReadErr
	}

	if !ok || job.Type != nativeInstallJobType || job.State != store.JobRunning || job.CancelRequested || job.Attempts != proof.Attempt || job.LeaseOwner != proof.LeaseOwner || !job.LeaseExpiresAt.After(time.Now().UTC()) {
		return zero, deny
	}
	var intent nativeInstallIntent
	if json.Unmarshal(job.Payload, &intent) != nil || !intent.NativeAPK || intent.ProviderID != p.ID {
		return zero, deny
	}
	authority, readErr := s.store.AuthorizationSnapshot(ctx, job.OwnerID, job.OrganizationID, "")
	owner, ok := authority.User, authority.Found
	if readErr != nil {
		return zero, readErr
	}
	if !ok || !owner.Enabled || !technicalAdmin(owner) {
		return zero, deny
	}
	switch intent.Method {
	case "nar.artifacts.install", "nar.bundles.install", "nar.inbox.install":
		if !authz.DecideSnapshot(authority, "nelvi.bundles.manage").Allowed {
			return zero, deny
		}
	case "repositories.install":
		if intent.RepositoryID == "" || !authz.DecideSnapshot(authority, "nelvi.repositories.manage").Allowed {
			return zero, deny
		}
	default:
		return zero, deny
	}
	current, _, err := s.narStore.Get(intent.InstallationID)
	if err != nil || current.SHA256 != intent.CurrentSHA256 {
		return zero, deny
	}
	name, raw, err := s.narStore.ReadNativeInstallArtifact(intent.StageKey, intent.ArtifactSHA256)
	if err != nil {
		return zero, deny
	}
	preview, err := narstore.InspectArtifact(name, raw)
	if err != nil || preview.ID != intent.InstallationID || preview.SHA256 != intent.ArtifactSHA256 {
		return zero, deny
	}
	declarations, key, scope, err := s.trustedNativeAPKDeclarations(preview, raw, intent.RepositoryID)
	if err != nil || scope != intent.PublisherScope || key.Fingerprint != intent.PublisherFingerprint {
		return zero, deny
	}
	for _, d := range declarations {
		if d.AppID == proof.AppID && d.ArtifactSHA256 == proof.ArtifactSHA256 && ctx.Err() == nil {
			return d, nil
		}
	}
	return zero, deny
}

func (s *Server) handleNativeAPKInstallAuthorization(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", 405)
		return
	}
	if !s.requireServiceAuth(w, r) {
		return
	}
	var proof runtimeprovider.NativeAPKInstallProof
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
	d.DisallowUnknownFields()
	if d.Decode(&proof) != nil || d.Decode(new(any)) != io.EOF || !proof.Valid() {
		http.Error(w, "invalid native APK install proof", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	declaration, err := s.nativeAPKInstallDeclaration(ctx, proof)
	if err != nil || ctx.Err() != nil {
		http.Error(w, "native APK install authorization denied", 403)
		return
	}
	if proof.Phase != "" {
		percent, message, _ := proof.Phase.Progress()
		updated, e := s.jobs.Progress(r.Context(), proof.JobID, proof.LeaseOwner, store.JobProgress{Current: 2, Total: 3, Percent: float64(percent), Phase: string(proof.Phase), Message: message})
		if e != nil {
			http.Error(w, "native APK progress denied", 403)
			return
		}
		s.workerJobUpdated(updated)
	}
	writeRuntimeJSON(w, 200, declaration)
}

func (s *Server) prepareNativeAPKArtifact(rc *requestContext, user store.PublicUser, preview narstore.ArtifactPreview, raw []byte, repositoryID string) error {
	if rc.nativeInstall == nil || !rc.nativeInstall.NativeAPK || rc.Context == nil {
		return errors.New("native APK installation requires a durable install job")
	}
	decls, _, _, err := s.trustedNativeAPKDeclarations(preview, raw, repositoryID)
	if err != nil {
		return err
	}
	p, err := s.nativeAPKProvider(rc.Context)
	if err != nil || p.ID != rc.nativeInstall.ProviderID {
		return errors.New("native APK provider changed")
	}
	job, ok, jobReadErr := s.jobs.Get(rc.Context, rc.request.ID)
	if jobReadErr != nil {
		return jobReadErr
	}
	if !ok || job.OwnerID != user.ID || job.OrganizationID != user.OrganizationID || job.Attempts != rc.nativeInstallAttempt || job.LeaseOwner != rc.nativeInstallLeaseOwner {
		return errors.New("native APK job claim changed")
	}
	client, err := servicecontroller.NewClient(s.cfg.ServiceControllerURL, s.cfg.ServiceControllerToken, &http.Client{Timeout: 30 * time.Minute})
	if err != nil {
		return err
	}
	var receipts []nar.NativeAPKPublication
	var proofs []runtimeprovider.NativeAPKInstallProof
	for _, d := range decls {
		proof := runtimeprovider.NativeAPKInstallProof{JobID: job.ID, Attempt: job.Attempts, LeaseOwner: job.LeaseOwner, ProviderID: p.ID, Generation: runtimeprovider.NativeProviderLifecycle(p), AppID: d.AppID, ArtifactSHA256: d.ArtifactSHA256}
		if _, err = s.nativeAPKInstallDeclaration(rc.Context, proof); err != nil {
			return err
		}
		if rc.nativeInstallProgress != nil {
			rc.nativeInstallProgress(store.JobProgress{Current: 2, Total: 3, Percent: 20, Phase: string(runtimeprovider.APKAuthority), Message: "Verifying install authority"})
		}
		receipt, e := client.PrepareNativeAPK(rc.Context, proof)
		if e != nil {
			return e
		}
		receipts = append(receipts, receipt)
		proofs = append(proofs, proof)
	}
	// All declarations must be published before the existing NAR transaction.
	// Do not retain partial receipts as a separate readiness record.
	for _, proof := range proofs {
		if _, err = s.nativeAPKInstallDeclaration(rc.Context, proof); err != nil {
			return err
		}
	}
	rc.nativeAPKPublications = receipts
	return rc.Context.Err()
}
