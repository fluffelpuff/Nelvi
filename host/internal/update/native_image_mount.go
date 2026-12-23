package update

import (
	"context"
	"errors"
	"fmt"
	"nelvi.host/internal/engine"
	"strings"
)

// DinD owns an independent Docker daemon and a persistent installation volume.
// Its inode is the existing image-coordination flock authority.
// The root-owned recovery subdirectory contains only host-verified release archives.
const nativeImageLockSource = "/opt/nelvi/native-image-coordination"
const nativeImageLockTarget = "/run/nelvi-native-images"
const nativeImageLockKey = "nelvi-service-controller:" + nativeImageLockTarget
const nativeImageLockIdentity = "bind||" + nativeImageLockSource + "|false"

func planNativeImageMount(cli engine.Client, mounts map[string]string) (bool, error) {
	if cli.InnerContainer == "" {
		return false, errors.New("DIND_REQUIRES_INNER_ENGINE")
	}
	if old, exists := mounts[nativeImageLockKey]; exists {
		if old != nativeImageLockIdentity {
			return false, errors.New("NATIVE_IMAGE_COORDINATION_MOUNT_CHANGED")
		}
	}
	return true, nil
}

// Only the already verified managed outer container is allowed to create the
// fixed root-owned directory. Never create it on the macOS host or remote path.
func PrepareNativeImageMount(ctx context.Context, cli engine.Client, instance, daemon string) error {
	if cli.InnerContainer != "nelvi-dind-"+instance || !nativeEgressDaemonID.MatchString(daemon) {
		return errors.New("NATIVE_IMAGE_COORDINATION_ENGINE_INVALID")
	}
	outer, err := getDinDOuter(ctx, cli, cli.InnerContainer)
	if err != nil {
		return err
	}
	if err = verifyDinDOuterIdentity(outer, instance); err != nil {
		return err
	}
	if !outer.State.Running {
		return errors.New("NATIVE_IMAGE_COORDINATION_ENGINE_STOPPED")
	}
	actual, err := cli.Daemon(ctx)
	if err != nil || actual != daemon {
		return errors.New("NATIVE_IMAGE_COORDINATION_ENGINE_CHANGED")
	}
	_, err = cli.RunHost(ctx, "exec", cli.InnerContainer, "sh", "-ec", `
 p=/opt/nelvi/native-image-coordination
 test ! -L /opt/nelvi && test "$(stat -c %u /opt/nelvi)" = 0
 if test ! -e "$p" && test ! -L "$p"; then mkdir -m 0750 "$p"; fi
 test ! -L "$p" && test -d "$p" && test "$(stat -c %u:%a "$p")" = 0:750
 for entry in "$p"/* "$p"/.[!.]* "$p"/..?*; do
   if test -e "$entry" || test -L "$entry"; then test "$entry" = "$p/recovery"; fi
 done
 if test ! -e "$p/recovery" && test ! -L "$p/recovery"; then mkdir -m 0700 "$p/recovery"; fi
 test ! -L "$p/recovery" && test -d "$p/recovery" && test "$(stat -c %u:%a "$p/recovery")" = 0:700
 `)
	if err != nil {
		return fmt.Errorf("NATIVE_IMAGE_COORDINATION_DIRECTORY_INVALID: %w", err)
	}
	actual, err = cli.Daemon(ctx)
	if err != nil || actual != daemon {
		return errors.New("NATIVE_IMAGE_COORDINATION_ENGINE_CHANGED")
	}
	return nil
}

// Shared overlay uses the same Core service authority and exact daemon pin as
// managed Egress. No public-network capability follows from this flag.
func NativeImageOverlay(daemon string) (string, error) {
	if !nativeEgressDaemonID.MatchString(daemon) {
		return "", errors.New("INVALID_NATIVE_IMAGE_OVERLAY_IDENTITY")
	}
	return fmt.Sprintf(`services:
  nelvi-service-controller:
    environment:
      NELVI_NATIVE_IMAGE_PROVIDER: "true"
      NELVI_NATIVE_EGRESS_CORE_URL: http://nelvi-core:8080
      NELVI_SERVICE_CONTROLLER_DOCKER_DAEMON_ID: "%s"
      NELVI_SERVICE_CONTROLLER_REQUIRE_DAEMON_ID: "true"
      NELVI_SERVICE_TOKEN: ${NELVI_SERVICE_TOKEN:?set NELVI_SERVICE_TOKEN}
      NELVI_NATIVE_IMAGE_APPROVALS: ${NELVI_NATIVE_IMAGE_APPROVALS:-}
    volumes:
      - type: bind
        source: %s
        target: %s
        read_only: true
        bind:
          create_host_path: false
`, daemon, nativeImageLockSource, nativeImageLockTarget), nil
}

// A single Compose overlay is used; when both modes are selected the external
// egress overlay is extended, not replaced. Each mount remains independent.
func NativeProviderOverlay(gid uint32, daemon string, images bool, baseID ...string) (overlay string, err error) {
	if len(baseID) == 1 && baseID[0] == "" {
		baseID = nil
	}
	if len(baseID) > 1 || (len(baseID) == 1 && !dockerImageDigest.MatchString(baseID[0])) {
		return "", errors.New("INVALID_NATIVE_RUNTIME_IMAGE_PROOF")
	}
	defer func() {
		if err == nil && len(baseID) == 1 && overlay != "" {
			overlay = strings.Replace(overlay, "    environment:\n", fmt.Sprintf("    environment:\n      NELVI_NATIVE_RUNTIME_IMAGE_ID: %q\n", baseID[0]), 1)
		}
	}()
	if gid == 0 {
		if images {
			return NativeImageOverlay(daemon)
		}
		return "", nil
	}
	egress, err := NativeEgressOverlay(gid, daemon)
	if err != nil || !images {
		return egress, err
	}
	// The egress overlay already defines common authority, daemon and volumes.
	// Insert the image flag before the common environment fields and append its mount.
	return appendNativeImageMount(egress), nil
}

func appendNativeImageMount(overlay string) string {
	return strings.Replace(overlay, "    environment:\n", "    environment:\n      NELVI_NATIVE_IMAGE_PROVIDER: \"true\"\n", 1) + fmt.Sprintf(`      - type: bind
        source: %s
        target: %s
        read_only: true
        bind:
          create_host_path: false
`, nativeImageLockSource, nativeImageLockTarget)
}
