package servicecontroller

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"nelvi/internal/nar"
)

var nativeRuntimeReleasePattern = regexp.MustCompile(`^[0-9]{2}\.[0-9]{2}\.[0-9]+\.[0-9]+(-dev)?$`)

const nativeBuildLabel = "org.nelvi.native.build-ref"
const nativeBuildBaseLabel = "org.nelvi.native.build-base"

// The only Dockerfile emitted for this contract. No package-supplied shell
// instruction is executed during the build. Debian package scripts are from
// the signed, frozen Debian indexes; the launcher is copied, never run here.
func nativeBuildDockerfile(recipe nar.NativeBuildRecipe, ref, baseID, baseRelease string) (string, error) {
	_, expected, err := nar.NativeBuildResource(recipe)
	if err != nil || expected != ref || !validNativeImageID(baseID) || !nativeRuntimeReleasePattern.MatchString(baseRelease) {
		return "", errors.New("invalid native build identity")
	}
	snapshot := recipe.Snapshot
	return fmt.Sprintf(`FROM nelvi-native-runtime:%s
USER 0:0
RUN rm -f /etc/apt/sources.list /etc/apt/sources.list.d/* && printf 'deb [check-valid-until=no] https://snapshot.debian.org/archive/debian/%s/ trixie main\ndeb [check-valid-until=no] https://snapshot.debian.org/archive/debian-security/%s/ trixie-security main\n' > /etc/apt/sources.list && apt-get -o Acquire::Retries=2 update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends --no-remove %s && rm -rf /var/lib/apt/lists/*
COPY --chmod=0755 launcher.sh /usr/local/bin/nelvi-native-app
COPY files/ /etc/nelvi/native-app/
LABEL %s="%s" %s="%s"
USER 65532:65532
`, baseRelease, snapshot, snapshot, strings.Join(recipe.Packages, " "), nativeBuildLabel, ref, nativeBuildBaseLabel, baseID), nil
}

func (c *DockerController) nativeBuildInspect(ctx context.Context, id, ref string) (nar.NativeImageInspection, error) {
	var zero nar.NativeImageInspection
	if !validNativeImageID(id) || !nar.IsNativeBuildReference(ref) {
		return zero, errors.New("invalid local native build identity")
	}
	raw, err := c.runner.Run(ctx, c.cfg.TempDir, "image", "inspect", id)
	if err != nil {
		return zero, errNativeImageNotPrepared
	}
	im, err := nar.InspectNativeImageConfiguration(raw)
	if err != nil || im.ID != id || im.RootFS.Type != "layers" || len(im.RootFS.Layers) == 0 || im.Config.Labels[nativeBuildLabel] != ref || !validNativeImageID(im.Config.Labels[nativeBuildBaseLabel]) {
		return zero, errors.New("local native build identity mismatch")
	}
	return im, nil
}

// BuildNativeImage extends the existing managed image preparation and uses
// the same daemon-wide lock, pin and owned aliases. This is callable only by
// the private authenticated Core, which verifies the signed recipe first.
func (c *DockerController) BuildNativeImage(ctx context.Context, spec nar.NativeAppSpec, recipe nar.NativeBuildRecipe) (string, error) {
	_, ref, err := nar.NativeBuildResource(recipe)
	if err != nil || spec.Validate() != nil || spec.Image != ref {
		return "", errors.New("invalid native build declaration")
	}
	c.nativeImageMu.Lock()
	defer c.nativeImageMu.Unlock()
	release, err := c.nativeReferenceLock(ctx)
	if err != nil {
		if errors.Is(err, errNativeImageCoordinationBusy) {
			return "", errNativeRuntimeBaseUnavailable
		}
		return "", err
	}
	defer release()
	status, err := c.RuntimeReadiness(ctx)
	if err != nil {
		if (status.DaemonID != "" && status.DaemonID != c.cfg.ExpectedDaemonID) || (status.EngineVersion != "" && !dockerEngineAtLeast(status.EngineVersion, 28, 0, 0)) {
			return "", errNativeRuntimeBaseIdentity
		}
		return "", errNativeRuntimeBaseUnavailable
	}
	arch, err := c.nativeBuildArchitecture(ctx)
	if err != nil {
		return "", err
	}
	// If Core already knows an ID, never silently change the binding. A stale
	// record is handled by Core's unreferenced-record recovery, not here.
	if spec.ImageID != "" {
		im, e := c.nativeBuildInspect(ctx, spec.ImageID, ref)
		if e != nil {
			return "", e
		}
		if im.Architecture != arch || im.Config.Labels[nar.NativeRuntimeContractLabel] != recipe.BaseContract {
			return "", errors.New("native build architecture mismatch")
		}
		if e = c.nativeTag(ctx, im.ID, c.nativePinAlias(im.ID)); e != nil {
			return "", e
		}
		return im.ID, nil
	}
	base, err := c.ensureNativeRuntimeBase(ctx, arch)
	if err != nil {
		return "", err
	}
	aliases, before, err := c.nativeImageAliases(ctx)
	if err != nil {
		return "", err
	}
	prefix := nativeCacheOwned + nativeCacheHash(ref) + ":"
	var cached string
	for alias, id := range aliases {
		if strings.HasPrefix(alias, prefix) {
			im, inspectErr := c.nativeBuildInspect(ctx, id, ref)
			if inspectErr != nil {
				return "", inspectErr
			}
			if im.Config.Labels[nativeBuildBaseLabel] != base.ID {
				continue
			}
			if im.Architecture != arch || im.Config.Labels[nar.NativeRuntimeContractLabel] != recipe.BaseContract || len(im.RootFS.Layers) < len(base.RootFS.Layers) || !slices.Equal(im.RootFS.Layers[:len(base.RootFS.Layers)], base.RootFS.Layers) {
				return "", errors.New("native build cache does not match verified base")
			}
			if cached != "" && cached != id {
				return "", errors.New("ambiguous native build cache")
			}
			cached = id
		}
	}
	if cached != "" {
		im, e := c.nativeBuildInspect(ctx, cached, ref)
		if e != nil {
			return "", e
		}
		if im.Architecture != arch || im.Config.Labels[nar.NativeRuntimeContractLabel] != recipe.BaseContract {
			return "", errors.New("native build cache architecture mismatch")
		}
		if e = c.nativeTag(ctx, im.ID, c.nativePinAlias(im.ID)); e != nil {
			return "", e
		}
		return im.ID, nil
	}
	dockerfile, err := nativeBuildDockerfile(recipe, ref, base.ID, c.cfg.NativeRuntimeRelease)
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(c.cfg.TempDir, "native-build-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	if err = os.Mkdir(filepath.Join(dir, "files"), 0755); err != nil {
		return "", err
	}
	if err = os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte(dockerfile), 0600); err != nil {
		return "", err
	}
	if err = os.WriteFile(filepath.Join(dir, "launcher.sh"), recipe.Launcher, 0600); err != nil {
		return "", err
	}
	for name, data := range recipe.Files {
		if err = os.WriteFile(filepath.Join(dir, "files", name), data, 0644); err != nil {
			return "", err
		}
	}
	iid := filepath.Join(dir, "image-id")
	// The controller uses the selected local Docker socket; no host paths,
	// Docker sockets, build secrets, entitlements or custom network from NAPP.
	if _, err = c.runner.Run(ctx, dir, "image", "build", "--pull=false", "--network=default", "--platform", "linux/"+arch, "--iidfile", iid, "--file", filepath.Join(dir, "Dockerfile"), dir); err != nil {
		return "", fmt.Errorf("native image build failed: %w", err)
	}
	idBytes, err := os.ReadFile(iid)
	if err != nil {
		return "", errors.New("native build did not return an image ID")
	}
	id := strings.TrimSpace(string(idBytes))
	if _, err = c.RuntimeReadiness(ctx); err != nil {
		return "", err
	}
	im, err := c.nativeBuildInspect(ctx, id, ref)
	if err != nil || im.Architecture != arch || im.Config.Labels[nar.NativeRuntimeContractLabel] != recipe.BaseContract || im.Config.Labels[nativeBuildBaseLabel] != base.ID || im.RootFS.Type != "layers" || len(im.RootFS.Layers) < len(base.RootFS.Layers) || !slices.Equal(im.RootFS.Layers[:len(base.RootFS.Layers)], base.RootFS.Layers) {
		return "", errors.New("native build result does not match verified base")
	}
	if !before[id] {
		if err = c.nativeTag(ctx, id, nativeOwnedAlias(ref, id)); err != nil {
			return "", err
		}
	}
	if err = c.nativeTag(ctx, id, c.nativePinAlias(id)); err != nil {
		return "", err
	}
	return id, nil
}

// VerifyNativeBuildBase proves the immutable derived output belongs to the
// current pinned base. Used by the Core refresh before committing its approval.
func (c *DockerController) VerifyNativeBuildBase(ctx context.Context, id, ref string) (string, error) {
	if _, err := c.RuntimeReadiness(ctx); err != nil {
		return "", err
	}
	arch, err := c.nativeBuildArchitecture(ctx)
	if err != nil {
		return "", err
	}
	base, err := c.inspectNativeRuntimeBase(ctx, arch, "nelvi-native-runtime:"+c.cfg.NativeRuntimeRelease)
	if err != nil {
		return "", err
	}
	im, err := c.nativeBuildInspect(ctx, id, ref)
	if err != nil || im.Architecture != arch || im.Config.Labels[nar.NativeRuntimeContractLabel] != nar.NativeRuntimeContractV1 || im.Config.Labels[nativeBuildBaseLabel] != base.ID || len(im.RootFS.Layers) < len(base.RootFS.Layers) || !slices.Equal(im.RootFS.Layers[:len(base.RootFS.Layers)], base.RootFS.Layers) {
		return "", errNativeRuntimeBaseIdentity
	}
	return base.ID, nil
}
