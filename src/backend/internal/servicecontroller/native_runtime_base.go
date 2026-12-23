package servicecontroller

import (
	"context"
	"errors"
	"nelvi/internal/nar"
	"strings"
	"time"
)

var errNativeRuntimeBaseUnavailable = errors.New("requested Nelvi native runtime base is not prepared")
var errNativeRuntimeBaseIdentity = errors.New("native runtime contract base identity mismatch")

func (c *DockerController) nativeBuildArchitecture(ctx context.Context) (string, error) {
	raw, err := c.runner.Run(ctx, c.cfg.TempDir, "info", "--format", "{{.OSType}}/{{.Architecture}}")
	if err != nil {
		return "", errNativeRuntimeBaseUnavailable
	}
	switch strings.TrimSpace(string(raw)) {
	case "linux/x86_64", "linux/amd64":
		return "amd64", nil
	case "linux/aarch64", "linux/arm64":
		return "arm64", nil
	default:
		return "", errNativeRuntimeBaseIdentity
	}
}

func (c *DockerController) inspectNativeRuntimeBase(ctx context.Context, arch, ref string) (nar.NativeImageInspection, error) {
	var zero nar.NativeImageInspection
	if !nativeRuntimeReleasePattern.MatchString(c.cfg.NativeRuntimeRelease) || !validNativeImageID(c.cfg.NativeRuntimeImageID) {
		return zero, errNativeRuntimeBaseIdentity
	}
	raw, err := c.runner.Run(ctx, c.cfg.TempDir, "image", "inspect", ref)
	if err != nil {
		return zero, errNativeRuntimeBaseUnavailable
	}
	base, err := nar.InspectNativeImageConfiguration(raw)
	if err != nil || base.ID != c.cfg.NativeRuntimeImageID || base.Architecture != arch || base.Config.Labels["org.nelvi.version"] != c.cfg.NativeRuntimeRelease || base.Config.Labels[nar.NativeRuntimeContractLabel] != nar.NativeRuntimeContractV1 || base.Config.Labels[nativeBuildLabel] != "" || base.RootFS.Type != "layers" || len(base.RootFS.Layers) == 0 {
		return zero, errNativeRuntimeBaseIdentity
	}
	return base, nil
}

// Readiness is distinct from session and egress readiness. No mutation here.
func (c *DockerController) NativeImageBuildReady(ctx context.Context) bool {
	if c.cfg.NativeV2 != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if !c.nativeImageProviderEnabled() || !c.cfg.RequireExpectedDaemon || c.cfg.ExpectedDaemonID == "" || c.cfg.NativeImageReferenceLock == nil {
		return false
	}
	if _, err := c.RuntimeReadiness(ctx); err != nil {
		return false
	}
	arch, err := c.nativeBuildArchitecture(ctx)
	if err != nil {
		return false
	}
	_, err = c.inspectNativeRuntimeBase(ctx, arch, "nelvi-native-runtime:"+c.cfg.NativeRuntimeRelease)
	return err == nil
}

// Caller holds both canonical image locks and has verified the pinned daemon.
func (c *DockerController) ensureNativeRuntimeBase(ctx context.Context, arch string) (nar.NativeImageInspection, error) {
	return c.ensureNativeRuntimeBaseAt(ctx, arch, nativeRuntimeRecoveryDirectory)
}

func (c *DockerController) ensureNativeRuntimeBaseAt(ctx context.Context, arch, directory string) (nar.NativeImageInspection, error) {
	ref := "nelvi-native-runtime:" + c.cfg.NativeRuntimeRelease
	base, err := c.inspectNativeRuntimeBase(ctx, arch, ref)
	if err == nil || !errors.Is(err, errNativeRuntimeBaseUnavailable) {
		return base, err
	}
	aliases, ids, inventoryErr := c.nativeImageAliases(ctx)
	if inventoryErr != nil {
		return nar.NativeImageInspection{}, errNativeRuntimeBaseUnavailable
	}
	if id := aliases[ref]; id != "" {
		if id != c.cfg.NativeRuntimeImageID {
			return nar.NativeImageInspection{}, errNativeRuntimeBaseIdentity
		}
		return nar.NativeImageInspection{}, errNativeRuntimeBaseUnavailable
	}
	// A removed tag can be restored only from the already pinned immutable ID.
	base, err = c.inspectNativeRuntimeBase(ctx, arch, c.cfg.NativeRuntimeImageID)
	if errors.Is(err, errNativeRuntimeBaseUnavailable) && !ids[c.cfg.NativeRuntimeImageID] {
		if err = c.loadNativeRuntimeRecovery(ctx, directory, ref); err != nil {
			return nar.NativeImageInspection{}, err
		}
		return c.inspectNativeRuntimeBase(ctx, arch, ref)
	}
	if err != nil {
		return base, err
	}
	if err = c.nativeTag(ctx, base.ID, ref); err != nil {
		return nar.NativeImageInspection{}, errNativeRuntimeBaseUnavailable
	}
	return c.inspectNativeRuntimeBase(ctx, arch, ref)
}

// Recovery is independent of registration and sessions. The existing
// daemon-wide image lock serializes it against install builds and collection.
func (c *DockerController) RunNativeRuntimeRecovery(ctx context.Context) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		if c.nativeImageProviderEnabled() && !c.NativeImageBuildReady(ctx) && c.nativeImageMu.TryLock() {
			func() {
				defer c.nativeImageMu.Unlock()
				attempt, cancel := context.WithTimeout(ctx, 10*time.Minute)
				defer cancel()
				release, err := c.nativeReferenceLock(attempt)
				if err != nil {
					return
				}
				defer release()
				if _, err = c.RuntimeReadiness(attempt); err != nil {
					return
				}
				arch, err := c.nativeBuildArchitecture(attempt)
				if err != nil {
					return
				}
				_, _ = c.ensureNativeRuntimeBase(attempt, arch)
			}()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
