package update

// Legacy transfer fixtures retained for the existing pre-integration tests.
// Production Native builds now compile directly in the verified inner daemon.
import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"os"
	"os/exec"
	"regexp"
	"time"
)

// Image inspect IDs may refer to different digest types with different
// Docker image stores (containerd vs legacy graphdriver). A transferred
// archive's SHA-256 is byte-for-byte comparable across both daemons.
func controllerArchiveSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Historical verified image-transfer fixture; not a production build path.
func transferVerifiedImage(ctx context.Context, home, target, tag string, cli engine.Client, inspect func(context.Context, func(context.Context, ...string) (string, error), string) (string, error)) (string, error) {
	if cli.InnerContainer == "" {
		return "", errors.New("DIND_REQUIRES_INNER_ENGINE")
	}
	// The image is built on the authenticated outer engine and imported into
	// the pinned inner engine. No image download or untrusted build context
	// occurs inside the privileged DinD container.
	outer := cli
	outer.InnerContainer = ""
	outer.Timeout = 2 * time.Minute
	imageID, err := inspect(ctx, outer.RunHost, target)
	if err != nil {
		return "", err
	}
	if existing, e := inspect(ctx, cli.Run, target); e == nil && existing == imageID {
		return existing, nil
	}
	if err := hostpath.NoSymlinkPath(home); err != nil {
		return "", err
	}
	temp, err := os.CreateTemp("", "nelvi-managed-image-*.tar")
	if err != nil {
		return "", err
	}
	path := temp.Name()
	if err = temp.Close(); err != nil {
		os.Remove(path)
		return "", err
	}
	defer os.Remove(path)
	outer.Timeout = 20 * time.Minute
	if _, err = outer.RunHost(ctx, "save", "-o", path, tag); err != nil {
		return "", fmt.Errorf("CONTROLLER_IMAGE_EXPORT_FAILED: %w", err)
	}
	// Protect the exact exported bytes, rather than assuming that differing
	// daemon image ID representations are interchangeable. The inner image
	// ID is separately inspected and pinned in the update journal.
	archiveSHA, err := controllerArchiveSHA256(path)
	if err != nil {
		return "", fmt.Errorf("CONTROLLER_IMAGE_ARCHIVE_HASH_FAILED: %w", err)
	}
	if currentID, e := inspect(ctx, outer.RunHost, target); e != nil || currentID != imageID {
		return "", errors.New("MANAGED_OUTER_IMAGE_CHANGED_DURING_EXPORT")
	}
	if err := importVerifiedArchive(ctx, outer, cli.InnerContainer, path, archiveSHA); err != nil {
		return "", err
	}
	innerID, err := inspect(ctx, cli.Run, target)
	if err != nil {
		return "", fmt.Errorf("CONTROLLER_INNER_IMAGE_INSPECT_FAILED: %w", err)
	}
	// Pin the target daemon's inspected immutable image identity. The
	// journal and cutover both verify this exact inner image ID, while the
	// remote archive hash proves that the imported bytes came from our build.
	return innerID, nil
}

// Use the running container's mount namespace for every archive operation.
// docker cp writes through the daemon's filesystem view, which can differ
// from docker exec (notably the official DinD wrapper's private /tmp mount).
// A private, short-lived directory on the outer container's writable layer
// also avoids storing a large image on a tmpfs or in persistent data volumes.
const importArchiveScript = `
set -eu
umask 077
work=$(mktemp -d /nelvi-image-XXXXXXXXXX) || exit 41
trap 'rm -rf -- "$work"' EXIT
trap 'exit 46' HUP INT TERM
archive="$work/image.tar"
cat > "$archive" || exit 42
proof=$(sha256sum "$archive") || exit 43
[ "${proof%% *}" = "$1" ] || exit 44
docker load -i "$archive" || exit 45
`

func importVerifiedArchive(ctx context.Context, outer engine.Client, container, path, expected string) error {
	if !regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString(expected) || !regexp.MustCompile(`^nelvi-dind-[a-z][a-z0-9-]{0,59}$`).MatchString(container) || outer.InnerContainer != "" {
		return errors.New("CONTROLLER_IMAGE_TRANSFER_INVALID_TARGET_OR_DIGEST")
	}
	archive, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("CONTROLLER_IMAGE_TRANSFER_OPEN_FAILED: %w", err)
	}
	defer archive.Close()
	// The argument vector is fixed; expected is a validated digest, never
	// interpolated into the script. No TTY: image bytes remain binary exact.
	err = outer.StreamHost(ctx, 20*time.Minute, archive, io.Discard, 2<<20,
		"exec", "-i", container, "sh", "-c", importArchiveScript, "nelvi-image-import", expected)
	if err == nil {
		return nil
	}
	// Keep the Docker client's secret-safe stderr policy. The private script
	// reports only a bounded stage code; never echo arbitrary daemon stderr.
	var status *exec.ExitError
	if errors.As(err, &status) {
		switch status.ExitCode() {
		case 41:
			return errors.New("CONTROLLER_IMAGE_TRANSFER_STAGING_FAILED")
		case 42:
			return errors.New("CONTROLLER_IMAGE_TRANSFER_WRITE_FAILED")
		case 43:
			return errors.New("CONTROLLER_IMAGE_TRANSFER_VERIFY_FAILED: REMOTE_SHA256_FAILED")
		case 44:
			return errors.New("CONTROLLER_IMAGE_TRANSFER_ARCHIVE_MISMATCH")
		case 45:
			return errors.New("CONTROLLER_IMAGE_IMPORT_FAILED")
		case 46:
			return errors.New("CONTROLLER_IMAGE_TRANSFER_INTERRUPTED")
		}
	}
	return fmt.Errorf("CONTROLLER_IMAGE_TRANSFER_EXEC_FAILED: %w", err)
}
