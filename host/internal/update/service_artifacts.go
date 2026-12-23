package update

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"nelvi.host/internal/hostpath"
)

// v2 extends the existing immutable release inventory. v1 remains verifiable
// for already installed releases and pinned recovery journals, not as evidence
// of a complete service-artifact bundle.
const serviceReleaseSchema = "nelvi.host-release/v2"

// ServiceArtifact paths are relative to the same immutable release as Core.
// All digests are recorded in Manifest.Files; there is no second store.
// File Service runs the same executable as Core with its own existing role.
type ServiceArtifact struct {
	Executable string `json:"executable"`
	PublicDir  string `json:"publicDir,omitempty"`
}

var nativeRuntimeArtifactNames = []string{"nelvi-native-manager", "nelvi-native-relay", "nelvi-nwc"}

func serviceArtifacts(controller ...bool) map[string]ServiceArtifact {
	result := map[string]ServiceArtifact{
		"nelvi-core":              {Executable: "bin/nelvi-core"},
		"nelvi-file-service":      {Executable: "bin/nelvi-core"},
		"nelvi-compose":           {Executable: "bin/nelvi-compose", PublicDir: "compose-frontend"},
		"nelvi-metrics-agent":     {Executable: "bin/nelvi-metrics-agent"},
		"nelvi-docker-read-proxy": {Executable: "bin/nelvi-docker-read-proxy"},
	}
	if len(controller) != 0 && controller[0] {
		result["nelvi-service-controller"] = ServiceArtifact{Executable: "bin/nelvi-service-controller"}
	}
	if len(controller) > 1 && controller[1] {
		result["nelvi-native-gateway"] = ServiceArtifact{Executable: "bin/nelvi-native-gateway"}
	}
	if len(controller) > 2 && controller[2] {
		for _, name := range nativeRuntimeArtifactNames {
			result[name] = ServiceArtifact{Executable: "bin/" + name}
		}
	}
	return result
}

// The runtime Dockerfile marks a release with a managed gateway artifact.
// A historical release without that file has only the image-backed gateway.
func nativeGatewayArtifactEnabled(root string) (bool, error) {
	_, err := hostpath.SafeFile(filepath.Join(root, "docker/native-gateway/Dockerfile.runtime"))
	if os.IsNotExist(err) {
		return false, nil
	}
	return err == nil, err
}

// Only deployment sources with the release-backed runtime stage require the
// three Native Runtime executables. Historical inventories remain readable.
func nativeRuntimeArtifactEnabled(root string) (bool, error) {
	raw, err := hostpath.SafeFile(filepath.Join(root, "host/internal/services/native-runtime/Dockerfile"))
	if err != nil {
		return false, err
	}
	return strings.Contains(string(raw), "FROM runtime-common AS release-runtime\n"), nil
}

// One digest binds all three executables, in the same fixed order as the
// runtime launcher's verification mode. No second manifest/store is needed.
func nativeRuntimeArtifactDigest(meta Manifest) (string, error) {
	count := 0
	h := sha256.New()
	for _, name := range nativeRuntimeArtifactNames {
		a, ok := meta.Services[name]
		if !ok {
			continue
		}
		if a.Executable != "bin/"+name || !releaseFileDigest.MatchString(meta.Files[a.Executable]) {
			return "", errors.New("NATIVE_V2_RUNTIME_ARTIFACT_INVALID")
		}
		count++
		fmt.Fprintln(h, meta.Files[a.Executable])
	}
	if count == 0 {
		return "", nil
	}
	if count != len(nativeRuntimeArtifactNames) {
		return "", errors.New("NATIVE_V2_RUNTIME_ARTIFACT_INCOMPLETE")
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// The managed Compose graph determines the release inventory, not caller input.
func controllerArtifactEnabled(root string) (bool, error) {
	raw, err := hostpath.SafeFile(filepath.Join(root, "compose.host-runtime.yml"))
	if err != nil {
		return false, err
	}
	return strings.Contains(string(raw), "image: "+ControllerRuntimeTag+"\n"), nil
}

func stageServiceArtifacts(ctx context.Context, binaryDir, composeFrontend string, artifacts map[string]ServiceArtifact, copyChecked func(string, string, os.FileMode) error) error {
	// Core has already been copied and is also the File Service artifact.
	names := []string{"nelvi-compose", "nelvi-metrics-agent", "nelvi-docker-read-proxy"}
	if _, ok := artifacts["nelvi-service-controller"]; ok {
		names = append(names, "nelvi-service-controller")
	}
	if _, ok := artifacts["nelvi-native-gateway"]; ok {
		names = append(names, "nelvi-native-gateway")
	}
	for _, name := range nativeRuntimeArtifactNames {
		if _, ok := artifacts[name]; ok {
			names = append(names, name)
		}
	}
	for _, name := range names {
		if err := copyChecked(filepath.Join(binaryDir, name), artifacts[name].Executable, 0555); err != nil {
			return fmt.Errorf("RELEASE_SERVICE_ARTIFACT_%s: %w", name, err)
		}
	}
	if !filepath.IsAbs(composeFrontend) {
		return errors.New("RELEASE_COMPOSE_FRONTEND_SOURCE_REQUIRED")
	}
	if err := hostpath.NoSymlinkPath(composeFrontend); err != nil {
		return err
	}
	st, err := os.Lstat(composeFrontend)
	if err != nil || !st.IsDir() {
		return errors.New("RELEASE_COMPOSE_FRONTEND_SOURCE_INVALID")
	}
	return filepath.WalkDir(composeFrontend, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() {
			return errors.New("RELEASE_COMPOSE_FRONTEND_UNSAFE_ENTRY")
		}
		rel, err := filepath.Rel(composeFrontend, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if !safeReleaseRelativePath(rel) {
			return errors.New("RELEASE_COMPOSE_FRONTEND_UNSAFE_PATH")
		}
		return copyChecked(path, artifacts["nelvi-compose"].PublicDir+"/"+rel, 0444)
	})
}

func verifyServiceArtifacts(base string, meta Manifest) error {
	for _, rel := range []string{"src/backend/cmd/nelvi/main.go", "src/backend/cmd/nelvi-metrics-agent/main.go", "src/backend/cmd/nelvi-docker-read-proxy/main.go", "src/compose/src/index.html"} {
		if !releaseFileDigest.MatchString(meta.Files[deploymentDir+"/"+rel]) {
			return fmt.Errorf("RELEASE_SERVICE_SOURCE_MISSING: %s", rel)
		}
	}
	controller, err := controllerArtifactEnabled(filepath.Join(base, deploymentDir))
	if err != nil {
		return err
	}
	gateway, err := nativeGatewayArtifactEnabled(filepath.Join(base, deploymentDir))
	if err != nil {
		return err
	}
	runtime, err := nativeRuntimeArtifactEnabled(filepath.Join(base, deploymentDir))
	if err != nil {
		return err
	}
	expected := serviceArtifacts(controller, gateway, runtime)
	if gateway {
		for _, rel := range []string{"docker/native-gateway/Dockerfile.runtime", "docker/native-gateway/nelvi-native-gateway-start.sh"} {
			if !releaseFileDigest.MatchString(meta.Files[deploymentDir+"/"+rel]) {
				return fmt.Errorf("RELEASE_NATIVE_GATEWAY_INPUT_MISSING: %s", rel)
			}
		}
	}
	if controller {
		for _, rel := range []string{"docker/host-runtime/Dockerfile.controller", "docker/host-runtime/nelvi-controller-start.sh"} {
			if !releaseFileDigest.MatchString(meta.Files[deploymentDir+"/"+rel]) {
				return fmt.Errorf("RELEASE_CONTROLLER_INPUT_MISSING: %s", rel)
			}
		}
	}
	if len(meta.Services) != len(expected) {
		return errors.New("RELEASE_SERVICE_INVENTORY_INCOMPLETE")
	}
	for name, artifact := range expected {
		if meta.Services[name] != artifact {
			return fmt.Errorf("RELEASE_SERVICE_PATH_INVALID: %s", name)
		}
		if !releaseFileDigest.MatchString(meta.Files[artifact.Executable]) {
			return fmt.Errorf("RELEASE_SERVICE_BINARY_MISSING: %s", name)
		}
		path := filepath.Join(base, filepath.FromSlash(artifact.Executable))
		st, err := os.Lstat(path)
		if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0555 {
			return fmt.Errorf("RELEASE_SERVICE_BINARY_MODE_INVALID: %s", name)
		}
		arch, err := coreArchitecture(path)
		if err != nil || arch != meta.Architecture {
			return fmt.Errorf("RELEASE_SERVICE_BINARY_ARCHITECTURE_MISMATCH: %s", name)
		}
		if artifact.PublicDir == "" {
			continue
		}
		if !releaseFileDigest.MatchString(meta.Files[artifact.PublicDir+"/index.html"]) {
			return errors.New("RELEASE_COMPOSE_FRONTEND_ENTRYPOINT_MISSING")
		}
		hasJS := false
		for path := range meta.Files {
			if strings.HasPrefix(path, artifact.PublicDir+"/") && strings.HasSuffix(path, ".js") {
				hasJS = true
				break
			}
		}
		if !hasJS {
			return errors.New("RELEASE_COMPOSE_FRONTEND_CODE_MISSING")
		}
	}
	return nil
}

// The runtime launcher and the Angular service-worker hash table are part of
// the immutable target proof, not data reconstructed from a live container.
func verifyServiceRuntimeRelease(base string, meta Manifest) error {
	launcher, err := releaseRuntimeLauncher(filepath.Join(base, deploymentDir))
	if err != nil || launcher != meta.RuntimeLauncher {
		return errors.New("MANAGED_RELEASE_LAUNCHER_MISMATCH")
	}
	for _, path := range []string{"deployment/docker/host-runtime/Dockerfile.services", "deployment/docker/host-runtime/nelvi-service-start.sh", "frontend/ngsw.json", "frontend/ngsw-worker.js"} {
		if !releaseFileDigest.MatchString(meta.Files[path]) {
			return fmt.Errorf("MANAGED_RELEASE_INPUT_MISSING: %s", path)
		}
	}
	raw, e := hostpath.SafeFile(filepath.Join(base, "frontend", "ngsw.json"))
	if e != nil {
		return e
	}
	return verifyFrontendSW(raw, meta, func(rel string) ([]byte, error) {
		return os.ReadFile(filepath.Join(base, "frontend", filepath.FromSlash(rel)))
	})
}
