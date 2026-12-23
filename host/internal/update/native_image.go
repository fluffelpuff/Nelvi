package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/instances"
	"path/filepath"
	"strings"
	"time"
)

// The generic base is release-owned. App-specific images and their digest
// approvals remain a separate explicit contract (S7c).
func validSourceForNative(root, target string) bool {
	if !validControllerProof("sha256:"+strings.Repeat("0", 64), root, target) {
		return false
	}
	for _, p := range []string{"docker/native-runtime/Dockerfile", "docker/native-runtime/start.sh", "docker/native-runtime/sway.conf", "docker/native-runtime/wayvnc.conf", "src/backend/go.mod", "src/backend/cmd/nelvi-native-display/main.go", "src/backend/cmd/nelvi-native-rfb/main.go", "src/backend/cmd/nelvi-native-egress/main.go"} {
		if _, err := hostpath.SafeFile(filepath.Join(root, p)); err != nil {
			return false
		}
	}
	return true
}

func parseNativeRuntimeImage(raw, target, architecture string) (string, error) {
	var images []struct {
		ID           string `json:"Id"`
		OS           string `json:"Os"`
		Architecture string `json:"Architecture"`
		Config       struct {
			Labels     map[string]string
			User       string
			Entrypoint []string
			Cmd        []string
			OnBuild    []string
			Volumes    map[string]any
		}
	}
	if !releaseRe.MatchString(target) || json.Unmarshal([]byte(raw), &images) != nil || len(images) != 1 {
		return "", errors.New("NATIVE_RUNTIME_IMAGE_IDENTITY_INVALID")
	}
	im := images[0]
	if !dockerImageDigest.MatchString(im.ID) || im.OS != "linux" || (im.Architecture != "amd64" && im.Architecture != "arm64") || (architecture != "" && im.Architecture != architecture) || im.Config.Labels["org.nelvi.component"] != "native-runtime-base" || im.Config.Labels["org.nelvi.version"] != target || im.Config.Labels["org.nelvi.native.runtime-contract"] != "nelvi.native-runtime/v1" || im.Config.User != "65532:65532" || len(im.Config.Entrypoint) != 1 || im.Config.Entrypoint[0] != "/usr/local/bin/nelvi-native-start" || len(im.Config.Cmd) != 0 || len(im.Config.OnBuild) != 0 || len(im.Config.Volumes) != 0 || im.Config.Labels["org.nelvi.native.build-ref"] != "" {
		return "", errors.New("NATIVE_RUNTIME_IMAGE_IDENTITY_INVALID")
	}
	return im.ID, nil
}
func inspectNativeRuntimeImage(ctx context.Context, cli engine.Client, target string) (string, error) {
	return inspectNativeRuntimeImageForArch(ctx, cli, target, "")
}
func inspectNativeRuntimeImageForArch(ctx context.Context, cli engine.Client, target, architecture string) (string, error) {
	return inspectNativeRuntimeImageWith(ctx, cli.Run, target, architecture)
}
func inspectNativeRuntimeImageWith(ctx context.Context, run func(context.Context, ...string) (string, error), target, architecture string) (string, error) {
	if !releaseRe.MatchString(target) {
		return "", errors.New("INVALID_NATIVE_RUNTIME_RELEASE")
	}
	raw, err := run(ctx, "image", "inspect", "nelvi-native-runtime:"+target)
	if err != nil {
		return "", err
	}
	return parseNativeRuntimeImage(raw, target, architecture)
}

// PrepareNativeRuntimeImage uses the same verified inner build path as
// the controller and terminal runtime; exact recovery exports remain pinned.
func PrepareNativeRuntimeImage(ctx context.Context, root, home, target, architecture string, cli engine.Client) (string, error) {
	if cli.InnerContainer == "" {
		return "", errors.New("DIND_REQUIRES_INNER_ENGINE")
	}
	if !validSourceForNative(root, target) || (architecture != "amd64" && architecture != "arm64") {
		return "", errors.New("NATIVE_RUNTIME_SOURCE_NOT_VERIFIED")
	}
	proofs, err := nativeBaseHistory(instances.Registry{Home: home}, target)
	if err != nil {
		return "", err
	}
	if len(proofs) != 0 {
		daemon, e := cli.Daemon(ctx)
		if e != nil {
			return "", e
		}
		if expected := proofs[daemon]; expected != "" {
			if actual, e := inspectNativeRuntimeImageForArch(ctx, cli, target, architecture); e == nil {
				if actual != expected {
					return "", errors.New("NATIVE_RUNTIME_PINNED_IMAGE_CHANGED")
				}
				return preserveNativeRuntimeRecovery(ctx, cli, target, architecture, actual)
			}
		}
	}
	if err := buildManagedReleaseImage(ctx, root, home, target, architecture, cli, "nelvi-native-runtime", "docker/native-runtime/Dockerfile", "NATIVE_RUNTIME_BASE"); err != nil {
		return "", err
	}
	id, err := inspectNativeRuntimeImageForArch(ctx, cli, target, architecture)
	if err != nil {
		return "", err
	}
	return preserveNativeRuntimeRecovery(ctx, cli, target, architecture, id)
}

// Keep the verified image export within the owned DinD installation volume.
// This is recovery material for the exact ID already pinned in the update
// journal, not a second registry or an authority to choose a new base image.
const saveNativeRuntimeRecoveryScript = `
set -eu
umask 077
p=/opt/nelvi/native-image-coordination
r="$p/recovery"
test ! -L "$p" && test -d "$p" && test "$(stat -c %u:%a "$p")" = 0:750
test ! -L "$r" && test -d "$r" && test "$(stat -c %u:%a "$r")" = 0:700
exec 9<"$p"
flock -w 120 9
test "$(docker info --format '{{.ID}}')" = "$1"
test "$(docker image inspect --format '{{.Id}}' "$2")" = "$3"
dest="$r/${3#sha256:}"
if test -e "$dest" || test -L "$dest"; then
 test ! -L "$dest" && test -d "$dest" && test "$(stat -c %u:%a "$dest")" = 0:700
 for f in "$dest/image.tar" "$dest/image.sha256"; do
   test ! -L "$f" && test -f "$f" && test "$(stat -c %u:%a "$f")" = 0:600
 done
 proof=$(sha256sum "$dest/image.tar")
 test "${proof%% *}" = "$(cat "$dest/image.sha256")"
else
 tmp=$(mktemp -d "$r/.export-XXXXXXXXXX")
 trap 'rm -rf -- "$tmp"' EXIT
 trap 'exit 46' HUP INT TERM
 docker image save --platform "linux/$4" --output "$tmp/image.tar" "$2"
 chmod 0600 "$tmp/image.tar"
 test "$(docker image inspect --format '{{.Id}}' "$2")" = "$3"
 proof=$(sha256sum "$tmp/image.tar")
 printf '%s\n' "${proof%% *}" > "$tmp/image.sha256"
 mv -T "$tmp" "$dest"
fi
test "$(docker info --format '{{.ID}}')" = "$1"
test "$(docker image inspect --format '{{.Id}}' "$2")" = "$3"
`

func preserveNativeRuntimeRecovery(ctx context.Context, cli engine.Client, target, architecture, id string) (string, error) {
	if !releaseRe.MatchString(target) || !dockerImageDigest.MatchString(id) || (architecture != "amd64" && architecture != "arm64") || !strings.HasPrefix(cli.InnerContainer, "nelvi-dind-") {
		return "", errors.New("NATIVE_RUNTIME_RECOVERY_IDENTITY_INVALID")
	}
	daemon, err := cli.Daemon(ctx)
	if err != nil || !nativeEgressDaemonID.MatchString(daemon) {
		return "", errors.New("NATIVE_RUNTIME_RECOVERY_DAEMON_INVALID")
	}
	cli.Timeout = 20 * time.Minute
	if _, err = cli.RunHost(ctx, "exec", cli.InnerContainer, "sh", "-ec", saveNativeRuntimeRecoveryScript, "nelvi-native-recovery", daemon, "nelvi-native-runtime:"+target, id, architecture); err != nil {
		return "", fmt.Errorf("NATIVE_RUNTIME_RECOVERY_EXPORT_FAILED: %w", err)
	}
	actual, err := inspectNativeRuntimeImageForArch(ctx, cli, target, architecture)
	if err != nil || actual != id {
		return "", errors.New("NATIVE_RUNTIME_RECOVERY_IMAGE_CHANGED")
	}
	current, err := cli.Daemon(ctx)
	if err != nil || current != daemon {
		return "", errors.New("NATIVE_RUNTIME_RECOVERY_DAEMON_CHANGED")
	}
	return id, nil
}
