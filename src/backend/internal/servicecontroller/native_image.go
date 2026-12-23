package servicecontroller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"nelvi/internal/nar"
	"nelvi/internal/runtimeprovider"
)

const nativeBaseComponent = nar.NativeRuntimeBaseComponent
const nativeImageLabel = "org.nelvi.native.image-ref"
const nativeArtifactLabel = "org.nelvi.native.artifact"
const nativeCPUlabel = "org.nelvi.native.cpu-milli"
const nativeMemoryLabel = "org.nelvi.native.memory-mib"
const nativePIDsLabel = "org.nelvi.native.pids"
const nativeInstalledComponent = "native-session-installed"

// An operator must independently approve the exact repository digest AND local
// image ID. Only these immutable references may be provisioned; no registry
// credentials or arbitrary builds are accepted from the application.
// A label alone is not proof of base-image provenance.
func ParseNativeImageApprovals(raw string) (map[string]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var pins map[string]string
	if len(raw) > 64<<10 || json.Unmarshal([]byte(raw), &pins) != nil || len(pins) == 0 || len(pins) > 64 {
		return nil, errors.New("invalid native image approvals")
	}
	for ref, id := range pins {
		spec := nar.NativeAppSpec{Image: ref, CPUMilli: 1, MemoryMiB: 1, PIDs: 1, Network: "none", Persistence: "none"}
		if spec.Validate() != nil || nar.IsNativeBuildReference(ref) || !validNativeImageID(id) {
			return nil, errors.New("invalid native image approval")
		}
	}
	return pins, nil
}
func validNativeImageID(id string) bool {
	return strings.HasPrefix(id, "sha256:") && containerIDPattern.MatchString(strings.TrimPrefix(id, "sha256:"))
}

type nativeImageInspection = nar.NativeImageInspection

var errNativeImageNotPrepared = errors.New("approved native image is not locally prepared")

// Resolve only a locally available, explicitly approved image on the selected daemon.
// This does not assert signature verification or trustworthy code inside it.
func (c *DockerController) resolveNativeImage(ctx context.Context, spec nar.NativeAppSpec) (string, error) {
	if err := spec.Validate(); err != nil {
		return "", err
	}
	pin := c.nativeImagePin(ctx, spec.Image)
	if !validNativeImageID(pin) || (spec.ImageID != "" && spec.ImageID != pin) {
		return "", errors.New("native image is not operator approved")
	}
	if nar.IsNativeBuildReference(spec.Image) {
		if _, err := c.nativeBuildInspect(ctx, pin, spec.Image); err != nil {
			return "", err
		}
		return pin, nil
	}
	raw, err := c.runner.Run(ctx, c.cfg.TempDir, "image", "inspect", spec.Image)
	if err != nil {
		return "", errNativeImageNotPrepared
	}
	if _, err := nar.InspectNativeImage(spec.Image, pin, raw); err != nil {
		return "", err
	}
	return pin, nil
}

// PrepareNativeImage is the install-time provisioner. Launch remains offline
// (--pull=never), so an app session never triggers a registry request.
func (c *DockerController) PrepareNativeImage(ctx context.Context, spec nar.NativeAppSpec) (string, error) {
	if c.cfg.NativeV2 != nil {
		return "", errors.New("native v1 image preparation is disabled")
	}
	if err := spec.Validate(); err != nil {
		return "", err
	}
	if !c.nativeImageProviderEnabled() || !c.cfg.RequireExpectedDaemon || c.cfg.ExpectedDaemonID == "" {
		return "", errors.New("managed native image provider unavailable")
	}
	if !validNativeImageID(c.nativeImagePin(ctx, spec.Image)) {
		return "", errors.New("native image is not operator approved")
	}
	c.nativeImageMu.Lock()
	defer c.nativeImageMu.Unlock()
	coordinated := c.cfg.NativeImageReferenceLock != nil
	if coordinated {
		release, err := c.nativeReferenceLock(ctx)
		if err != nil {
			return "", err
		}
		defer release()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if _, err := c.RuntimeReadiness(ctx); err != nil {
		return "", err
	}
	id, err := c.resolveNativeImage(ctx, spec)
	if !errors.Is(err, errNativeImageNotPrepared) {
		if err == nil && coordinated {
			err = c.nativeTag(ctx, id, c.nativePinAlias(id))
		}
		return id, err
	}
	if nar.IsNativeBuildReference(spec.Image) {
		return "", errNativeImageNotPrepared
	}
	var before map[string]bool
	if coordinated {
		_, before, err = c.nativeImageAliases(ctx)
		if err != nil {
			return "", err
		}
	}
	if _, err := c.runner.Run(ctx, c.cfg.TempDir, "image", "pull", spec.Image); err != nil {
		return "", errors.New("approved native image download failed")
	}
	if _, err := c.RuntimeReadiness(ctx); err != nil {
		return "", err
	}
	id, err = c.resolveNativeImage(ctx, spec)
	if err != nil || !coordinated {
		return id, err
	}
	if !before[id] {
		if err = c.nativeTag(ctx, id, nativeOwnedAlias(spec.Image, id)); err != nil {
			return "", err
		}
	}
	if err = c.nativeTag(ctx, id, c.nativePinAlias(id)); err != nil {
		return "", err
	}
	return id, nil
}

// A deliberately limited S7 laboratory execution contract. No fallback from
// requested internet or persistent storage to weaker behavior is allowed.
func (c *DockerController) prepareInstalledNative(ctx context.Context, s runtimeprovider.Session) (string, error) {
	if s.Native == nil || s.AppID == nativeFixtureApp || !nar.ValidIdentifier(s.AppID) {
		return "", errors.New("installed native binding required")
	}
	if s.Native.RevisionSHA256 != "" {
		return "", errors.New("APK revision requires native runtime v2")
	}
	if _, err := runtimeprovider.NormalizeSession(s); err != nil {
		return "", err
	}
	spec := s.Native.Spec
	if spec.Network != "none" {
		if spec.Network != "public-internet" {
			return "", errors.New("invalid native network mode")
		}
		if err := c.managedEgressReady(ctx); err != nil {
			return "", err
		}
	}
	if c.cfg.ExpectedDaemonID == "" || !c.cfg.RequireExpectedDaemon {
		return "", errors.New("native daemon identity must be pinned")
	}
	if _, err := c.RuntimeReadiness(ctx); err != nil {
		return "", err
	}
	return c.resolveNativeImage(ctx, spec)
}

// Same controller-owned constraints for every installed native app. No raw
// application-supplied Docker arguments are accepted. CPU is passed as an exact
// decimal, not a locale-dependent float.
func installedNativeResourceArgs(s nar.NativeAppSpec) []string {
	return []string{"--pids-limit", fmt.Sprint(s.PIDs), "--memory", fmt.Sprintf("%dm", s.MemoryMiB), "--memory-swap", fmt.Sprintf("%dm", s.MemoryMiB), "--cpus", fmt.Sprintf("%d.%03d", s.CPUMilli/1000, s.CPUMilli%1000)}
}

// Remove an installed lab container only after independently verifying its
// ownership. Unlike the stream inspection, cleanup tolerates a failed security
// configuration: it must be possible to remove a rejected created container.
// If the expected session is supplied, also match its original artifact, app,
// tenant, user and image reference. Caller holds the existing controller mutex.
func (c *DockerController) cleanupInstalledNative(ctx context.Context, id string, expected *runtimeprovider.Session) error {
	if !nativeSessionID.MatchString(id) {
		return errors.New("invalid native cleanup session")
	}
	if c.cfg.ExpectedDaemonID == "" || !c.cfg.RequireExpectedDaemon {
		return errors.New("native cleanup requires pinned daemon")
	}
	if _, err := c.RuntimeReadiness(ctx); err != nil {
		return err
	}
	name := c.nativeName(id)
	raw, err := c.runner.Run(ctx, c.cfg.TempDir, "ps", "-aq", "--no-trunc", "--filter", "name=^/"+name+"$")
	if err != nil {
		return err
	}
	ids := strings.Fields(string(raw))
	if len(ids) == 0 {
		return nil
	}
	if len(ids) != 1 || !containerIDPattern.MatchString(ids[0]) {
		return errors.New("ambiguous native cleanup identity")
	}
	raw, err = c.runner.Run(ctx, c.cfg.TempDir, "container", "inspect", ids[0])
	if err != nil {
		return err
	}
	var list []nativeInspection
	if json.Unmarshal(raw, &list) != nil || len(list) != 1 {
		return errors.New("invalid native cleanup inspection")
	}
	n := list[0]
	l := n.Config.Labels
	if n.ID != ids[0] || n.Name != "/"+name || l[managedLabel] != "true" || l[coreInstanceLabel] != c.cfg.CoreInstanceID || l[componentLabel] != nativeInstalledComponent || l[instanceIDLabel] != id || !nar.ValidIdentifier(l[serviceIDLabel]) || !contextIDPattern.MatchString(l[userIDLabel]) || !contextIDPattern.MatchString(l[organizationIDLabel]) || !containerIDPattern.MatchString(l[nativeArtifactLabel]) {
		return errors.New("native cleanup owner mismatch")
	}
	if expected != nil && (expected.Native == nil || l[serviceIDLabel] != expected.AppID || l[userIDLabel] != expected.UserID || l[organizationIDLabel] != expected.OrganizationID || l[nativeArtifactLabel] != expected.Native.ArtifactSHA256 || l[nativeImageLabel] != expected.Native.Spec.Image || n.Image != c.nativeImagePin(ctx, expected.Native.Spec.Image)) {
		return errors.New("native cleanup binding mismatch")
	}
	c.logNativeRuntimeExit(ctx, &n)
	if _, err = c.runner.Run(ctx, c.cfg.TempDir, "rm", "-f", n.ID); err != nil {
		return err
	}
	raw, err = c.runner.Run(ctx, c.cfg.TempDir, "ps", "-aq", "--no-trunc", "--filter", "name=^/"+name+"$")
	if err != nil || len(strings.Fields(string(raw))) != 0 {
		return errors.New("native cleanup removal not verified")
	}
	return nil
}

// Local explicit approvals retain precedence. The managed provider otherwise
// reads the durable publisher approval through its existing Core authority.
func (c *DockerController) nativeImagePin(ctx context.Context, ref string) string {
	if id := c.cfg.NativeImageApprovals[ref]; !nar.IsNativeBuildReference(ref) && validNativeImageID(id) {
		return id
	}
	if c.nativeImageProviderEnabled() && c.cfg.NativeImageApproval != nil {
		id, err := c.cfg.NativeImageApproval(ctx, ref)
		if err == nil && validNativeImageID(id) {
			return id
		}
	}
	return ""
}

// Image provisioning and installed offline sessions require an authenticated
// provider and a pinned daemon, not a public-network lease. The standalone
// provider always has an engine-scoped coordination lock.
func (c *DockerController) nativeImageProviderEnabled() bool {
	return c.cfg.ManagedNativeEgress || (c.cfg.NativeImageProvider && c.cfg.NativeImageReferenceLock != nil)
}
