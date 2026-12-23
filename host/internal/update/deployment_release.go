package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/instances"
)

// The deployment root is part of the existing immutable release, not a second
// artifact store. Only the inputs used by the managed DinD image builds and
// deployment graph are included. Never copy a user's arbitrary checkout, .env,
// credentials, host registry, compiler cache or runtime data.
const deploymentDir = "deployment"

var deploymentFiles = []string{
	"VERSION", ".dockerignore", "compose.yml", "compose.host-runtime.yml",
	"src/VERSION", "src/package.json", "src/package-lock.json", "src/angular.json",
	"src/tsconfig.json", "src/tsconfig.app.json", "src/tsconfig.compose.json",
	"src/tools/nelvi-secure-critical-css.mjs", "src/tools/nelvi-deferred-styles.js",
	"host/tools/native-host-egress-dev.sh", "host/tools/native-host-egress-install.sh", "host/tools/native-host-egress.service",
	"bin/nelvi-native-egress.sha256", "bin/nelvi-native-egress-linux-amd64", "bin/nelvi-native-egress-linux-arm64",
}
var deploymentTrees = []string{
	"docker/core", "docker/dind", "docker/host-runtime", "docker/frontend", "docker/service-controller",
	"docker/native-runtime", "docker/native-gateway", "docker/terminal-runtime", "docker/compose",
	"docker/docker-read-proxy", "docker/metrics-agent", "docker/file-service",
	"host/internal/services/native-runtime", "src/backend", "src/compose", "src/frontend/src/app",
}

// Required entrypoints in the copied source trees. The complete trees are
// also inventoried; an incomplete tree must not qualify as a release.
var deploymentRequiredFiles = []string{
	"docker/core/Dockerfile", "docker/dind/Dockerfile", "docker/dind/egress-entrypoint.sh",
	"docker/host-runtime/Dockerfile.core", "docker/host-runtime/Dockerfile.frontend", "docker/host-runtime/nelvi-supervisor.sh",
	"docker/frontend/nginx.conf", "docker/frontend/security-headers.conf", "docker/frontend/nexa-location.conf",
	"docker/service-controller/Dockerfile", "docker/native-runtime/Dockerfile", "docker/native-runtime/start.sh",
	"docker/native-runtime/sway.conf", "docker/native-runtime/wayvnc.conf", "docker/native-gateway/Dockerfile",
	"docker/terminal-runtime/Dockerfile", "docker/terminal-runtime/bashrc", "docker/compose/Dockerfile",
	"docker/docker-read-proxy/Dockerfile", "docker/metrics-agent/Dockerfile", "docker/file-service/Dockerfile",
	"host/internal/services/native-runtime/Dockerfile", "host/internal/services/native-runtime/entrypoint.sh",
	"src/backend/go.mod", "src/backend/cmd/nelvi-service-controller/main.go", "src/backend/cmd/nelvi-native-display/main.go",
	"src/backend/cmd/nelvi-native-rfb/main.go", "src/backend/cmd/nelvi-native-egress/main.go", "src/backend/cmd/nelvi-native-gateway/main_linux.go",
	"src/backend/cmd/nelvi-terminal-agent/main.go", "src/backend/cmd/nelvi-compose/main.go",
}
var releaseFileDigest = regexp.MustCompile(`^[a-f0-9]{64}$`)

func safeReleaseRelativePath(rel string) bool {
	return rel != "" && rel != "." && !strings.ContainsAny(rel, "\\\r\n\x00") && !strings.HasPrefix(rel, "/") && filepath.ToSlash(filepath.Clean(filepath.FromSlash(rel))) == rel && rel != ".." && !strings.HasPrefix(rel, "../")
}

func stageDeployment(ctx context.Context, root string, copyChecked func(string, string, os.FileMode) error) error {
	if !filepath.IsAbs(root) {
		return errors.New("DEPLOYMENT_SOURCE_MUST_BE_ABSOLUTE")
	}
	if err := hostpath.NoSymlinkPath(root); err != nil {
		return err
	}
	copyFile := func(p, rel string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !safeReleaseRelativePath(rel) {
			return errors.New("DEPLOYMENT_SOURCE_PATH_INVALID")
		}
		st, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if !st.Mode().IsRegular() {
			return errors.New("DEPLOYMENT_SOURCE_NOT_REGULAR")
		}
		mode := os.FileMode(0444)
		if st.Mode().Perm()&0111 != 0 {
			mode = 0555
		}
		return copyChecked(p, deploymentDir+"/"+rel, mode)
	}
	for _, rel := range deploymentFiles {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := hostpath.NoSymlinkPath(filepath.Dir(p)); err != nil {
			return err
		}
		if err := copyFile(p, rel); err != nil {
			return fmt.Errorf("DEPLOYMENT_INPUT_%s: %w", rel, err)
		}
	}
	for _, tree := range deploymentTrees {
		p := filepath.Join(root, filepath.FromSlash(tree))
		if err := hostpath.NoSymlinkPath(p); err != nil {
			return err
		}
		err := filepath.WalkDir(p, func(path string, e os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			// Only source trees, never local build output or private environment files.
			name := e.Name()
			if name == ".git" || name == "node_modules" || name == "dist" || name == "dist-server" || name == ".angular" || name == ".cache" || name == ".env" || strings.HasPrefix(name, ".env.") && name != ".env.example" {
				if e.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if e.Type()&os.ModeSymlink != 0 {
				return errors.New("DEPLOYMENT_SOURCE_SYMLINK_REJECTED")
			}
			if e.IsDir() {
				return nil
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			return copyFile(path, filepath.ToSlash(rel))
		})
		if err != nil {
			return fmt.Errorf("DEPLOYMENT_TREE_%s: %w", tree, err)
		}
	}
	return nil
}

func verifyDeploymentManifest(base string, meta Manifest) error {
	arch, e := coreArchitecture(filepath.Join(base, "bin", "nelvi-core"))
	if e != nil || arch != meta.Architecture {
		return errors.New("RELEASE_CORE_ARCHITECTURE_MISMATCH")
	}
	if !meta.Deployment {
		return errors.New("RELEASE_DEPLOYMENT_ARTIFACTS_MISSING")
	}
	for _, rel := range append(append([]string(nil), deploymentFiles...), deploymentRequiredFiles...) {
		if !releaseFileDigest.MatchString(meta.Files[deploymentDir+"/"+rel]) {
			return fmt.Errorf("RELEASE_DEPLOYMENT_FILE_MISSING: %s", rel)
		}
	}
	for _, tree := range deploymentTrees {
		found := false
		for rel := range meta.Files {
			if strings.HasPrefix(rel, deploymentDir+"/"+tree+"/") {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("RELEASE_DEPLOYMENT_TREE_MISSING: %s", tree)
		}
	}
	if !releaseFileDigest.MatchString(meta.Files["distribution/distribution.json"]) {
		return errors.New("RELEASE_DISTRIBUTION_MANIFEST_MISSING")
	}
	root := filepath.Join(base, deploymentDir)
	for _, rel := range []string{"VERSION", "src/VERSION"} {
		raw, err := hostpath.SafeFile(filepath.Join(root, rel))
		if err != nil || strings.TrimSpace(string(raw)) != meta.Version {
			return errors.New("RELEASE_DEPLOYMENT_VERSION_MISMATCH")
		}
	}
	// Verify the exact two Linux binaries and the canonical checksum inventory
	// before a Docker image can consume them. Do not generate replacement hashes.
	raw, err := hostpath.SafeFile(filepath.Join(root, "bin/nelvi-native-egress.sha256"))
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		f := strings.Fields(line)
		if len(f) != 2 || (f[1] != "nelvi-native-egress-linux-amd64" && f[1] != "nelvi-native-egress-linux-arm64") || seen[f[1]] || f[0] != meta.Files[deploymentDir+"/bin/"+f[1]] {
			return errors.New("RELEASE_DEPLOYMENT_EGRESS_CHECKSUM_INVALID")
		}
		seen[f[1]] = true
		arch, e := coreArchitecture(filepath.Join(root, "bin", f[1]))
		if e != nil || f[1] != "nelvi-native-egress-linux-"+arch {
			return errors.New("RELEASE_DEPLOYMENT_EGRESS_ARCHITECTURE_INVALID")
		}
	}
	if len(seen) != 2 {
		return errors.New("RELEASE_DEPLOYMENT_EGRESS_CHECKSUM_INCOMPLETE")
	}
	_, err = plannedNativeEgressHostDigest(root, true)
	return err
}

// DeploymentRelease returns only a verified canonical root. Callers must never
// fall back to the original ZIP when the permanent release is missing/changed.
func DeploymentRelease(home, version string) (string, Manifest, string, error) {
	if !releaseRe.MatchString(version) {
		return "", Manifest{}, "", errors.New("INVALID_RELEASE_ID")
	}
	base := filepath.Join(home, "shared", "releases", version)
	if err := hostpath.NoSymlinkPath(base); err != nil {
		return "", Manifest{}, "", err
	}
	before, err := hostpath.SafeFile(filepath.Join(base, "release.json"))
	if err != nil {
		return "", Manifest{}, "", err
	}
	meta, err := VerifyRelease(home, version)
	if err != nil {
		return "", Manifest{}, "", err
	}
	if !meta.Deployment {
		return "", Manifest{}, "", errors.New("RELEASE_DEPLOYMENT_ARTIFACTS_MISSING")
	}
	raw, err := hostpath.SafeFile(filepath.Join(base, "release.json"))
	if err != nil {
		return "", Manifest{}, "", err
	}
	if hashBytes(before) != hashBytes(raw) {
		return "", Manifest{}, "", errors.New("RELEASE_MANIFEST_CHANGED_DURING_VERIFICATION")
	}
	return filepath.Join(base, deploymentDir), meta, hashBytes(raw), nil
}

// PrepareDeploymentRelease is the shared source-to-deployment path for first
// installation, update and same-version reconfiguration. The caller supplies
// only the compiler authority (temporary carrier or the existing instance).
// Never rebuild an already verified artifact or replace its immutable files.
func PrepareDeploymentRelease(ctx context.Context, home, artifact, sourceRoot, mode, arch, distribution string, build func(context.Context) error) (string, Manifest, string, error) {
	if !releaseRe.MatchString(artifact) || (arch != "amd64" && arch != "arm64") {
		return "", Manifest{}, "", errors.New("INVALID_DEPLOYMENT_RELEASE_SELECTION")
	}
	if _, err := ValidateSourceBuildSelection(sourceRoot, hostpath.ProductVersion(artifact), mode); err != nil {
		return "", Manifest{}, "", err
	}
	if expected, err := ReleaseArtifact(hostpath.ProductVersion(artifact), mode); err != nil || expected != artifact {
		return "", Manifest{}, "", errors.New("RELEASE_ARTIFACT_ID_MISMATCH")
	}
	if err := ctx.Err(); err != nil {
		return "", Manifest{}, "", err
	}
	// An existing corrupt or incomplete release is not a cache miss. The
	// immutable store must never be repaired by rebuilding over it.
	if _, err := os.Lstat(filepath.Join(home, "shared", "releases", artifact)); os.IsNotExist(err) {
		if err = build(ctx); err != nil {
			return "", Manifest{}, "", fmt.Errorf("RELEASE_BUILD_FEHLGESCHLAGEN: %w", err)
		}
	} else if err != nil {
		return "", Manifest{}, "", err
	}
	root, meta, digest, err := DeploymentRelease(home, artifact)
	if err != nil {
		return "", Manifest{}, "", err
	}
	if err = meta.CheckSourceSelection(sourceRoot, mode); err != nil {
		return "", Manifest{}, "", err
	}
	if meta.Architecture != arch {
		return "", Manifest{}, "", errors.New("RELEASE_ARCHITECTURE_MISMATCH")
	}
	if err = verifyDeploymentDistribution(home, artifact, distribution, meta); err != nil {
		return "", Manifest{}, "", err
	}
	return root, meta, digest, nil
}

func verifyJournalDeployment(home string, j DurableJournal) error {
	// Old journals have no new manifest proof. Preserve their existing fail-closed
	// checks; never silently repin an interrupted transaction to another release.
	if j.ReleaseManifestSHA256 == "" {
		return nil
	}
	root, meta, digest, err := DeploymentRelease(home, j.TargetRelease)
	if err != nil || root != j.deploymentRoot(home) || digest != j.ReleaseManifestSHA256 || (j.ServiceRuntimeImageID != "" && meta.RuntimeLauncher != j.RuntimeLauncher) {
		return errors.New("UPDATE_PINNED_RELEASE_MANIFEST_CHANGED")
	}
	if j.ControllerArtifact != (meta.Services["nelvi-service-controller"].Executable == "bin/nelvi-service-controller") {
		return errors.New("UPDATE_PINNED_CONTROLLER_ARTIFACT_CHANGED")
	}
	if j.NativeV2Candidates != nil && j.NativeV2Candidates.Release == j.TargetRelease {
		if j.nativeRuntimeDisabled() && len(j.NativeV2Candidates.Images) == 0 {
			if _, err := nativeProfileManagerArtifact(meta); err != nil {
				return err
			}
		} else if err := VerifyNativeV2ReleaseArtifacts(meta, *j.NativeV2Candidates); err != nil {
			return err
		}
	}
	if j.SourceManifestSHA256 != "" {
		source, e := sourceReleaseDigest(home, j.SourceRelease)
		if e != nil || source != j.SourceManifestSHA256 {
			return errors.New("UPDATE_PINNED_SOURCE_RELEASE_CHANGED")
		}
	}
	return nil
}

// deploymentImageProofs identifies the prepared images without depending on
// either the install launch record or the update journal. The caller retains
// its own authority over which components are required.
type deploymentImageProofs struct {
	core, frontend, services, controller, native, terminal string
}

// verifyDeploymentImages is read-only. Neither install recovery nor update may
// rebuild or retag an image once its identity has been recorded.
func verifyDeploymentImages(ctx context.Context, cli engine.Client, daemon, release, arch, launcher string, p deploymentImageProofs) error {
	if actual, err := cli.Daemon(ctx); err != nil || actual != daemon {
		return errors.New("DOCKER_ENGINE_CHANGED")
	}
	for _, image := range []struct {
		id, code string
		inspect  func() (string, error)
	}{
		{p.services, "MANAGED_SERVICE_RUNTIME_IMAGE_CHANGED_AFTER_BUILD", func() (string, error) {
			return ServiceRuntimeImage(ctx, cli, arch, launcher)
		}},
		{p.frontend, "FRONTEND_RUNTIME_IMAGE_CHANGED_AFTER_BUILD", func() (string, error) {
			return FrontendRuntimeImage(ctx, cli, arch)
		}},
		{p.core, "CORE_RUNTIME_IMAGE_CHANGED_AFTER_BUILD", func() (string, error) {
			return CoreRuntimeImage(ctx, cli, arch, launcher)
		}},
		{p.controller, "CONTROLLER_IMAGE_CHANGED_AFTER_BUILD", func() (string, error) {
			return runtimeLauncherImage(ctx, cli, arch, ControllerRuntimeTag, false, runtimeLauncherV2)
		}},
		{p.terminal, "TERMINAL_RUNTIME_IMAGE_CHANGED_AFTER_BUILD", func() (string, error) {
			return inspectTerminalImage(ctx, cli, release)
		}},
		{p.native, "NATIVE_RUNTIME_IMAGE_CHANGED_AFTER_BUILD", func() (string, error) {
			return inspectNativeRuntimeImageForArch(ctx, cli, release, arch)
		}},
	} {
		if image.id == "" {
			continue
		}
		if !dockerImageDigest.MatchString(image.id) {
			return errors.New(image.code)
		}
		if id, err := image.inspect(); err != nil || id != image.id {
			return errors.New(image.code)
		}
	}
	return nil
}

// Per-daemon image IDs are stored in the canonical transaction journal, not
// global mutable image tags in release.json. Recheck each proof before use.
func verifyPreparedReleaseImages(ctx context.Context, cli engine.Client, j DurableJournal, arch string, nativeDisabled bool) error {
	if err := verifyDeploymentImages(ctx, cli, j.EngineID, j.TargetRelease, arch, j.RuntimeLauncher, deploymentImageProofs{
		core: j.CoreRuntimeImageID, frontend: j.FrontendRuntimeImageID, services: j.ServiceRuntimeImageID,
		controller: j.ControllerImageID, native: j.NativeRuntimeImageID, terminal: j.TerminalImageID,
	}); err != nil {
		return err
	}
	if j.NativeV2Candidates != nil {
		if err := verifyNativeV2CandidateImages(ctx, cli.Run, *j.NativeV2Candidates, j.InstanceID, j.EngineID, j.TargetRelease, arch, nativeDisabled); err != nil {
			return err
		}
	}
	return nil
}

// Deployment inputs always come from the canonical immutable release store.
func (j DurableJournal) deploymentRoot(home string) string {
	return filepath.Join(home, "shared", "releases", j.TargetRelease, deploymentDir)
}

func sourceReleaseDigest(home, version string) (string, error) {
	if !releaseRe.MatchString(version) {
		return "", errors.New("INVALID_RELEASE_ID")
	}
	path := filepath.Join(home, "shared", "releases", version, "release.json")
	before, err := hostpath.SafeFile(path)
	if err != nil {
		return "", err
	}
	if _, err = VerifyRelease(home, version); err != nil {
		return "", err
	}
	after, err := hostpath.SafeFile(path)
	if err != nil || hashBytes(before) != hashBytes(after) {
		return "", errors.New("SOURCE_RELEASE_MANIFEST_CHANGED")
	}
	return hashBytes(after), nil
}

// Live recovery requires both immutable release identities. Historical DEV
// journals remain readable, but cannot authorize a new container mutation.
func recoveryDeploymentRoot(home string, j DurableJournal) (string, error) {
	if !releaseFileDigest.MatchString(j.SourceManifestSHA256) || !releaseFileDigest.MatchString(j.ReleaseManifestSHA256) || j.ControllerSource != "" {
		return "", errors.New("UPDATE_PINNED_RELEASE_MANIFEST_REQUIRED")
	}
	if !j.ControllerArtifact || !dockerImageDigest.MatchString(j.ControllerImageID) {
		return "", errors.New("UPDATE_CONTROLLER_ARTIFACT_REQUIRED")
	}
	// Historical journals remain readable for diagnosis and retention, but
	// only current launcher identities may authorize an executable update.
	if j.RuntimeLauncher != runtimeLauncherV2 || !dockerImageDigest.MatchString(j.CoreRuntimeImageID) || !dockerImageDigest.MatchString(j.ServiceRuntimeImageID) || j.FrontendOriginalTag != instances.FrontendRuntimeV3 || !dockerImageDigest.MatchString(j.FrontendRuntimeImageID) {
		return "", errors.New("UPDATE_CURRENT_RUNTIME_LAUNCHER_REQUIRED")
	}
	for name, migration := range j.ServiceRuntimeMigrations {
		_, targetID := j.runtimeImage(name)
		if migration.OriginalImageID != targetID {
			return "", errors.New("UPDATE_OBSOLETE_LAUNCHER_MIGRATION_UNSUPPORTED")
		}
		if name != "nelvi-core" && name != "nelvi-frontend" {
			for key, expected := range runtimeMounts(j, name) {
				if j.VolumeIDs[key] != expected {
					return "", errors.New("UPDATE_OBSOLETE_LAUNCHER_MIGRATION_UNSUPPORTED")
				}
			}
		}
	}
	if err := verifyJournalDeployment(home, j); err != nil {
		return "", err
	}
	return j.deploymentRoot(home), nil
}

// VerifyDistribution binds the existing immutable artifact to the instance's
// applied distribution instead of silently reusing a different recipe.
func VerifyDistribution(home, artifact, distribution string) error {
	meta, err := VerifyRelease(home, artifact)
	if err != nil {
		return err
	}
	return verifyDeploymentDistribution(home, artifact, distribution, meta)
}

func verifyDeploymentDistribution(home, artifact, distribution string, meta Manifest) error {
	raw, err := hostpath.SafeFile(filepath.Join(home, "shared", "releases", artifact, "distribution", "distribution.json"))
	if err != nil {
		return err
	}
	var manifest struct{ Schema, ID, Version string }
	expected := map[string]string{"nelvi": "nelvi", "nelvi-minimal": "nelvi.minimal"}[distribution]
	if expected == "" || json.Unmarshal(raw, &manifest) != nil || manifest.Schema != "nelvi.distribution/v1" || manifest.ID != expected || manifest.Version != meta.Version || hashBytes(raw) != meta.Files["distribution/distribution.json"] {
		return errors.New("RELEASE_DISTRIBUTION_MISMATCH")
	}
	return nil
}
