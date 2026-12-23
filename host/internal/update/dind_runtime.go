package update

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/instances"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Each installed DinD owns a copy of the exact host release. Never overwrite
// a published release or adopt an unverified directory from an interrupted cp.
const dinDReleaseBase = "/opt/nelvi/host/shared/releases"
const dinDReleasePathChecks = `
set -eu
[ "$(docker info --format '{{.ID}}')" = "$1" ]
base=/opt/nelvi/host/shared/releases
for d in /opt/nelvi /opt/nelvi/host /opt/nelvi/host/shared "$base"; do
 [ -d "$d" ] && [ ! -L "$d" ] || exit 31
done
`
const dinDVerifyReleaseScript = dinDReleasePathChecks + `
d="$base/$2"
[ -d "$d" ] && [ ! -L "$d" ] || exit 32
[ -z "$(find "$d" ! -type d ! -type f -print)" ] || exit 33
[ "$(find "$d" -type f -print | wc -l)" -eq "$3" ] || exit 34
cd "$d"
sha256sum -c - >/dev/null || exit 35
`
const dinDPrepareReleaseScript = dinDReleasePathChecks + `
final="$base/$2"
if [ -e "$final" ] || [ -L "$final" ]; then
 [ -d "$final" ] && [ ! -L "$final" ] || exit 32
 printf 'existing\n'
else
 umask 077
 mkdir "$base/$3"
 printf 'staged\n'
fi
`
const dinDPublishReleaseScript = dinDReleasePathChecks + `
source="$base/$3"; final="$base/$2"
[ -d "$source" ] && [ ! -L "$source" ] || exit 32
[ ! -e "$final" ] && [ ! -L "$final" ] || exit 36
# The copied release is already verified and readonly. Sync the filesystem
# before publishing and again after the single same-filesystem rename.
chmod 0555 "$source"
sync
mv -T "$source" "$final"
sync
`
const dinDCleanupReleaseScript = dinDReleasePathChecks + `
d="$base/$2"
if [ -d "$d" ] && [ ! -L "$d" ]; then
 find "$d" -type d -exec chmod u+w {} \;
 rm -rf -- "$d"
fi
`

func dinDReleaseAuthority(ctx context.Context, cli engine.Client) (string, error) {
	instance := strings.TrimPrefix(cli.InnerContainer, "nelvi-dind-")
	if instance == cli.InnerContainer || hostpath.ValidateID(instance) != nil {
		return "", errors.New("DIND_REQUIRES_INNER_ENGINE")
	}
	outer, err := getDinDOuter(ctx, cli, cli.InnerContainer)
	if err != nil || !outer.State.Running || verifyDinDOuterIdentity(outer, instance) != nil {
		return "", errors.New("DIND_RELEASE_OWNER_UNVERIFIED")
	}
	return cli.Daemon(ctx)
}

func releaseChecksums(home, version string, meta Manifest) (string, error) {
	raw, err := hostpath.SafeFile(filepath.Join(home, "shared", "releases", version, "release.json"))
	if err != nil {
		return "", err
	}
	paths := make([]string, 0, len(meta.Files))
	for rel := range meta.Files {
		if !safeReleaseRelativePath(rel) || !releaseFileDigest.MatchString(meta.Files[rel]) {
			return "", errors.New("INVALID_RELEASE_CHECKSUM_PATH")
		}
		paths = append(paths, rel)
	}
	sort.Strings(paths)
	var b strings.Builder
	fmt.Fprintf(&b, "%s  release.json\n", hashBytes(raw))
	for _, rel := range paths {
		fmt.Fprintf(&b, "%s  %s\n", meta.Files[rel], rel)
	}
	return b.String(), nil
}

func verifyDinDReleaseAt(ctx context.Context, cli engine.Client, daemon, name, checksums string, count int) error {
	if err := cli.StreamHost(ctx, 15*time.Minute, strings.NewReader(checksums), io.Discard, 2<<20, "exec", "-i", cli.InnerContainer, "sh", "-ec", dinDVerifyReleaseScript, "nelvi-release-verify", daemon, name, strconv.Itoa(count)); err != nil {
		return fmt.Errorf("DIND_RELEASE_COPY_MISMATCH: %w", err)
	}
	return nil
}

// VerifyDinDRelease rechecks the entire already published release on recovery.
// A missing or corrupt remote release is never repaired over an active mount.
func VerifyDinDRelease(ctx context.Context, reg instances.Registry, cli engine.Client, version string) error {
	meta, err := VerifyRelease(reg.Home, version)
	if err != nil {
		return err
	}
	daemon, err := dinDReleaseAuthority(ctx, cli)
	if err != nil {
		return err
	}
	checksums, err := releaseChecksums(reg.Home, version, meta)
	if err != nil {
		return err
	}
	return verifyDinDReleaseAt(ctx, cli, daemon, version, checksums, len(meta.Files)+1)
}

func StageDinDRelease(ctx context.Context, reg instances.Registry, cli engine.Client, version string) error {
	meta, err := VerifyRelease(reg.Home, version)
	if err != nil {
		return err
	}
	daemon, err := dinDReleaseAuthority(ctx, cli)
	if err != nil {
		return err
	}
	checksums, err := releaseChecksums(reg.Home, version, meta)
	if err != nil {
		return err
	}
	nonce := make([]byte, 12)
	if _, err = rand.Read(nonce); err != nil {
		return err
	}
	temp := ".stage-" + version + "-" + hex.EncodeToString(nonce)
	c := cli
	c.Timeout = 15 * time.Minute
	action, err := c.RunHost(ctx, "exec", c.InnerContainer, "sh", "-ec", dinDPrepareReleaseScript, "nelvi-release-stage", daemon, version, temp)
	if err != nil {
		return fmt.Errorf("DIND_RELEASE_STAGE_FAILED: %w", err)
	}
	switch action {
	case "existing":
		return verifyDinDReleaseAt(ctx, c, daemon, version, checksums, len(meta.Files)+1)
	case "staged":
	default:
		return errors.New("DIND_RELEASE_STAGE_UNVERIFIED")
	}
	published := false
	defer func() {
		if !published {
			cleanup, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			_, _ = c.RunHost(cleanup, "exec", c.InnerContainer, "sh", "-ec", dinDCleanupReleaseScript, "nelvi-release-cleanup", daemon, temp)
		}
	}()
	src := filepath.Join(reg.Home, "shared", "releases", version)
	if _, err = c.RunHost(ctx, "cp", src+"/.", c.InnerContainer+":"+dinDReleaseBase+"/"+temp); err != nil {
		return fmt.Errorf("DIND_RELEASE_COPY_FAILED: %w", err)
	}
	if err = verifyDinDReleaseAt(ctx, c, daemon, temp, checksums, len(meta.Files)+1); err != nil {
		return err
	}
	if _, err = c.RunHost(ctx, "exec", c.InnerContainer, "sh", "-ec", dinDPublishReleaseScript, "nelvi-release-publish", daemon, version, temp); err != nil {
		return fmt.Errorf("DIND_RELEASE_PUBLISH_FAILED: %w", err)
	}
	published = true
	return verifyDinDReleaseAt(ctx, c, daemon, version, checksums, len(meta.Files)+1)
}
func dindRuntimeDirectory(instance, release string) (string, error) {
	if err := hostpath.ValidateID(instance); err != nil {
		return "", err
	}
	if !releaseRe.MatchString(release) {
		return "", errors.New("INVALID_TARGET_RELEASE")
	}
	return "/opt/nelvi/host/instances/" + instance + "/runtime", nil
}

// DinDRuntimeEnvironment is the canonical inner-engine mount configuration.
// Host filesystem paths must never leak into the inner Docker Compose inputs.
func DinDRuntimeEnvironment(instance, release string) (string, error) {
	if _, err := dindRuntimeDirectory(instance, release); err != nil {
		return "", err
	}
	return fmt.Sprintf("NELVI_ENGINE_RELEASE_DIR=\"%s/%s\"\nNELVI_ENGINE_SHARED_RELEASES_DIR=\"%s\"\nNELVI_ENGINE_INSTANCE_DIR=\"/opt/nelvi/host/instances/%s\"\n", dinDReleaseBase, release, dinDReleaseBase, instance), nil
}

// InitializeDinDRuntime publishes the initial runtime inputs under the existing
// installation authority. No already running instance may use this entry point.
func InitializeDinDRuntime(ctx context.Context, reg instances.Registry, cli engine.Client, instance, release string) error {
	inst, err := reg.Read(instance)
	if err != nil {
		return err
	}
	if inst.Status != "prepared" || inst.ActiveRelease != nil || inst.SelectedRelease != release {
		return errors.New("INSTALL_RUNTIME_AUTHORITY_REQUIRED")
	}
	return publishDinDRuntime(ctx, reg, cli, instance, "", release)
}

// publishDinDRuntime is the common publication path for first installation and
// cutover. The caller holds its existing lifecycle authority; only the initial
// installation may create a missing frontend link. Active-release is written
// last, after all dependent runtime inputs have been published.
func publishDinDRuntime(ctx context.Context, reg instances.Registry, cli engine.Client, instance, source, target string, superseded ...string) error {
	if cli.InnerContainer != "nelvi-dind-"+instance {
		return errors.New("DIND_REQUIRES_INNER_ENGINE")
	}
	remote, err := dindRuntimeDirectory(instance, target)
	if err != nil {
		return err
	}
	if source != "" && !releaseRe.MatchString(source) {
		return errors.New("INVALID_SOURCE_RELEASE")
	}
	base, err := reg.Dir(instance)
	if err != nil {
		return err
	}
	local := filepath.Join(base, "runtime")
	if err = hostpath.NoSymlinkPath(local); err != nil {
		return err
	}
	newLink := "/nelvi/releases/" + target + "/frontend"
	active, err := hostpath.SafeFile(filepath.Join(local, "active-release"))
	if err != nil || strings.TrimSpace(string(active)) != target {
		return errors.New("DIND_LOCAL_ACTIVE_RELEASE_MISMATCH")
	}
	if link, e := os.Readlink(filepath.Join(local, "live-frontend")); e != nil || link != newLink {
		return errors.New("DIND_LOCAL_FRONTEND_POINTER_MISMATCH")
	}
	for _, name := range []string{FrontendLocationFile, "host-plan.json"} {
		if _, err = hostpath.SafeFile(filepath.Join(local, name)); err != nil {
			return err
		}
	}
	c := cli
	c.Timeout = 2 * time.Minute
	var link string
	if source == "" {
		// Distinguish an absent initial link from a failed Docker operation
		// or an unexpected regular file. A retried installation may already
		// have published the exact target link.
		link, err = c.RunHost(ctx, "exec", cli.InnerContainer, "sh", "-ec", `
if [ ! -e "$1" ] && [ ! -L "$1" ]; then
 mkdir -m 0755 "$1"
fi
[ -d "$1" ] && [ ! -L "$1" ] || exit 1
if [ -L "$1/live-frontend" ]; then
 [ "$(readlink "$1/live-frontend")" = "$2" ] || exit 1
 printf '%s\n' "$2"
elif [ -e "$1/live-frontend" ]; then
 exit 1
fi
# The Core and managed services run unprivileged and mount this directory
# read-only. Only the carrier's root can publish or replace the files.
chmod 0755 "$1"`, "nelvi-runtime-init", remote, newLink)
		if err != nil || (link != "" && link != newLink) {
			return errors.New("DIND_FRONTEND_POINTER_CHANGED")
		}
	} else {
		oldLink := "/nelvi/releases/" + source + "/frontend"
		link, err = c.RunHost(ctx, "exec", cli.InnerContainer, "readlink", remote+"/live-frontend")
		known := link == oldLink || link == newLink || slices.ContainsFunc(superseded, func(r string) bool { return link == "/nelvi/releases/"+r+"/frontend" })
		if err != nil || !known {
			return errors.New("DIND_FRONTEND_POINTER_CHANGED")
		}
	}
	for _, name := range []string{FrontendLocationFile, "host-plan.json"} {
		if _, err = c.RunHost(ctx, "cp", filepath.Join(local, name), cli.InnerContainer+":"+remote+"/"+name); err != nil {
			return fmt.Errorf("DIND_RUNTIME_COPY_%s: %w", name, err)
		}
	}
	// Never copy host-specific mount paths into the inner engine.
	env, err := DinDRuntimeEnvironment(instance, target)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp("", "nelvi-dind-runtime-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.WriteString(env); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if _, err = c.RunHost(ctx, "cp", f.Name(), cli.InnerContainer+":"+remote+"/runtime-host.env"); err != nil {
		return err
	}
	if link != newLink {
		if _, err = c.RunHost(ctx, "exec", cli.InnerContainer, "ln", "-sfn", newLink, remote+"/live-frontend"); err != nil {
			return err
		}
	}
	_, err = c.RunHost(ctx, "cp", filepath.Join(local, "active-release"), cli.InnerContainer+":"+remote+"/active-release")
	return err
}

func syncDinDRuntime(ctx context.Context, reg instances.Registry, cli engine.Client, j DurableJournal) error {
	if j.SourceRelease == "" {
		return errors.New("INVALID_SOURCE_RELEASE")
	}
	if err := publishDinDRuntime(ctx, reg, cli, j.InstanceID, j.SourceRelease, j.TargetRelease, j.SupersededReleases...); err != nil {
		return err
	}
	return verifyDinDRuntime(ctx, cli, j)
}

// VerifyDinDReleasePointers checks the same three runtime inputs before first
// activation and after an update cutover, under the caller's pinned DinD owner.
func VerifyDinDReleasePointers(ctx context.Context, cli engine.Client, instance, release string) error {
	if cli.InnerContainer != "nelvi-dind-"+instance {
		return errors.New("DIND_REQUIRES_INNER_ENGINE")
	}
	remote, err := dindRuntimeDirectory(instance, release)
	if err != nil {
		return err
	}
	expectedEnv, err := DinDRuntimeEnvironment(instance, release)
	if err != nil {
		return err
	}
	c := cli
	c.Timeout = time.Minute
	active, err := c.RunHost(ctx, "exec", cli.InnerContainer, "cat", remote+"/active-release")
	if err != nil || active != release {
		return errors.New("DIND_ACTIVE_RELEASE_NOT_SWITCHED")
	}
	link, err := c.RunHost(ctx, "exec", cli.InnerContainer, "readlink", remote+"/live-frontend")
	if err != nil || link != "/nelvi/releases/"+release+"/frontend" {
		return errors.New("DIND_FRONTEND_LINK_NOT_SWITCHED")
	}
	env, err := c.RunHost(ctx, "exec", cli.InnerContainer, "cat", remote+"/runtime-host.env")
	if err != nil || env != strings.TrimSpace(expectedEnv) {
		return errors.New("DIND_RUNTIME_RELEASE_PATH_NOT_SWITCHED")
	}
	return nil
}

func verifyDinDRuntime(ctx context.Context, cli engine.Client, j DurableJournal) error {
	if err := VerifyDinDReleasePointers(ctx, cli, j.InstanceID, j.TargetRelease); err != nil {
		return err
	}
	remote, err := dindRuntimeDirectory(j.InstanceID, j.TargetRelease)
	if err != nil {
		return err
	}
	c := cli
	c.Timeout = time.Minute
	plan, err := c.RunHost(ctx, "exec", cli.InnerContainer, "cat", remote+"/host-plan.json")
	if err != nil || !strings.Contains(plan, "\"release\": \""+j.TargetRelease+"\"") {
		return errors.New("DIND_RUNTIME_PLAN_NOT_SWITCHED")
	}
	if strings.Contains(plan, `"terminalRuntimeDisabled": true`) != j.TerminalRuntimeDisabled {
		return errors.New("TERMINAL_RUNTIME_PLAN_MISMATCH")
	}
	if strings.Contains(plan, `"nativeRuntimeDisabled": true`) != j.nativeRuntimeDisabled() {
		return errors.New("DIND_NATIVE_SELECTION_NOT_SWITCHED")
	}
	if strings.Contains(plan, `"managedNativeProvider": true`) != (j.NativeImageMount && !j.nativeRuntimeDisabled()) {
		return errors.New("DIND_NATIVE_PROVIDER_PLAN_NOT_SWITCHED")
	}
	if strings.Contains(plan, `"managedNativeEgress": true`) != (j.NativeEgressMount && !j.nativeRuntimeDisabled()) {
		return errors.New("DIND_NATIVE_EGRESS_PLAN_NOT_SWITCHED")
	}
	if strings.Contains(plan, `"nativeRuntimeContract": "nelvi.native-runtime/v2"`) != (j.NativeV2Target != nil && j.NativeV2Target.Active) {
		return errors.New("DIND_NATIVE_V2_PLAN_NOT_SWITCHED")
	}
	return nil
}
