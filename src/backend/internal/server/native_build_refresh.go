package server

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"time"

	"nelvi/internal/nar"
	"nelvi/internal/narstore"
	"nelvi/internal/runtimeprovider"
	"nelvi/internal/servicecontroller"
)

const nativeRefreshPending = "NATIVE_IMAGE_REFRESH_PENDING"
const nativeRefreshFailed = "NATIVE_IMAGE_REFRESH_FAILED"

var nativeBaseIDPattern = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

// Called only after the installed app, window owner and managed provider have
// been authorized. No new session is bound to an obsolete derived image and
// no image build is initiated by a launch request. The finalizing worker owns
// the refresh path.
func (s *Server) nativeBuildRefreshGate(binding *runtimeprovider.NativeAppBinding, p runtimeprovider.Provider) string {
	if binding == nil || !nar.IsNativeBuildReference(binding.Spec.Image) || p.Metadata["managedNative"] != true {
		return ""
	}
	base, _ := p.Metadata["nativeRuntimeImageId"].(string)
	if !s.installedProviderEnabled(p) {
		return nativeRefreshFailed
	}
	if !nativeBaseIDPattern.MatchString(base) {
		return nativeRefreshFailed
	}
	record, ok, err := s.narStore.NativeImageApproval(binding.Spec.Image)
	if err != nil || !ok || record.ImageID != binding.Spec.ImageID {
		return nativeRefreshFailed
	}
	if record.BaseImageID == base {
		return ""
	}
	return nativeRefreshFailed
}

func (s *Server) refreshNativeBuild(ctx context.Context, old narstore.NativeImageRecord, provider runtimeprovider.Provider, base, operationID string) error {
	if s.cfg.SafeMode || s.cfg.RecoveryMode || !s.finalizingRefreshAuthorized(ctx, operationID, old.Reference, base) || s.shuttingDown.Load() {
		return errors.New("native build refresh update refresh not authorized")
	}
	// The existing install and GC lock keeps the exact signed artifact and the
	// newly pinned image from changing during build. Do not hold the native
	// session lifecycle lock across a long Docker build.
	guard, lockErr := s.locks.Acquire(ctx, "nar.component-store")
	if lockErr != nil {
		return lockErr
	}
	ctx = guard.Context()
	unlock := guard.Release
	defer unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	p, raw, err := s.narStore.NativeBuildRefreshArtifact(old)
	if err != nil {
		return err
	}
	recipes, key, source, err := s.trustedNativeBuildRecipes(p, raw, old.RepositoryID)
	if err != nil {
		return err
	}
	recipe, ok := recipes[old.Reference]
	if !ok || key.Publisher != old.Publisher || key.Fingerprint != old.KeyFingerprint || source != old.RepositoryID {
		return errors.New("native build refresh publisher or recipe changed")
	}
	var spec nar.NativeAppSpec
	for _, v := range p.NativeImages {
		if v.Image == old.Reference {
			spec = v
			break
		}
	}
	if spec.Validate() != nil || spec.Image != old.Reference || spec.ImageID != "" {
		return errors.New("native build refresh declaration invalid")
	}
	client, err := servicecontroller.NewClient(s.cfg.ServiceControllerURL, s.cfg.ServiceControllerToken, &http.Client{Timeout: 14*time.Minute + 30*time.Second})
	if err != nil {
		return err
	}
	// Fast check first; an active/suspended/failed-but-not-cleaned session
	// remains pinned to the old binding. Never mutate or terminate it here.
	if err = s.nativeRefreshUnreferenced(ctx, client, old); err != nil {
		return err
	}
	id, verifiedBase, err := client.BuildNativeImageForCurrentBase(ctx, spec, recipe)
	if err != nil {
		return err
	}
	if verifiedBase != base {
		return errors.New("native build refresh base changed")
	}
	release, err := s.runtime.LockNativeLifecycle(ctx)
	if err != nil {
		return err
	}
	defer release()
	if !s.finalizingRefreshAuthorized(ctx, operationID, old.Reference, base) || s.shuttingDown.Load() {
		return errors.New("native build refresh update refresh authorization expired")
	}
	current, err := s.runtime.GetProvider(ctx, provider.ID)
	if err != nil || !s.installedProviderEnabled(current) || current.State != runtimeprovider.ProviderOnline || current.LastSeenAt.Before(time.Now().UTC().Add(-s.cfg.RuntimeProviderTimeout)) || current.Metadata["nativeRuntimeImageId"] != base || runtimeprovider.NativeProviderLifecycle(current) != runtimeprovider.NativeProviderLifecycle(provider) || !runtimeprovider.HasCapabilities(current, []string{runtimeprovider.NativeImageBuildCapability}) {
		return errors.New("native build refresh provider changed")
	}
	if !s.repositories.NativePublisherKeyCurrent(source, key.Publisher, key.Fingerprint) {
		return errors.New("native build refresh publisher revoked")
	}
	if err = s.nativeRefreshUnreferenced(ctx, client, old); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.narStore.RefreshNativeBuildApproval(ctx, old, id, verifiedBase)
}

func (s *Server) nativeRefreshUnreferenced(ctx context.Context, c *servicecontroller.Client, old narstore.NativeImageRecord) error {
	sessions, err := s.runtime.ListSessions(ctx, "", "")
	if err != nil {
		return err
	}
	for _, session := range sessions {
		if session.Native != nil && session.State != runtimeprovider.SessionTerminated && (session.Native.Spec.Image == old.Reference || session.Native.Spec.ImageID == old.ImageID) {
			return errors.New("native build refresh requires old sessions to be closed")
		}
	}
	counts, err := c.NativeImageContainerReferences(ctx, []string{old.ImageID})
	if err != nil {
		return err
	}
	if counts[old.ImageID] != 0 {
		return errors.New("native build refresh requires old containers to be closed")
	}
	return nil
}

func (s *Server) finalizingRefreshAuthorized(ctx context.Context, id, ref, base string) bool {
	st, err := s.readPendingUpdate()
	if err != nil || st.ID != id || st.Completed || st.Finalization == nil || st.Finalization.Base != base {
		return false
	}
	for _, task := range st.Finalization.Tasks {
		if task.Reference == ref && !task.Done && task.JobID != "" {
			return true
		}
	}
	return false
}
