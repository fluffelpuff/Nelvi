package update

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/instances"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var dockerImageDigest = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

func validControllerProof(imageID, sourceRoot, target string) bool {
	if !dockerImageDigest.MatchString(imageID) || !filepath.IsAbs(sourceRoot) || !releaseRe.MatchString(target) {
		return false
	}
	if hostpath.NoSymlinkPath(sourceRoot) != nil {
		return false
	}
	version, err := hostpath.SafeFile(filepath.Join(sourceRoot, "VERSION"))
	return err == nil && strings.TrimSpace(string(version)) == hostpath.ProductVersion(target)
}

// Exact target image identity, never a mutable tag alone, is saved in the
// canonical update journal before any writer is stopped.
func inspectControllerImage(ctx context.Context, cli engine.Client, _ string) (string, error) {
	return inspectRuntimeLauncher(ctx, cli.Run, ControllerRuntimeTag, false, runtimeLauncherV2)
}

// Build release-owned runtime images in the instance's verified DinD engine.
// The immutable deployment copy is the build context, not a mutable checkout.
func buildManagedReleaseImage(ctx context.Context, root, home, target, architecture string, cli engine.Client, repository, dockerfile, component string) error {
	if cli.InnerContainer == "" {
		return errors.New("DIND_REQUIRES_INNER_ENGINE")
	}
	if !releaseRe.MatchString(target) || (architecture != "amd64" && architecture != "arm64") || root != filepath.Join(home, "shared", "releases", target, deploymentDir) {
		return errors.New("MANAGED_IMAGE_SOURCE_NOT_VERIFIED")
	}
	daemon, err := dinDReleaseAuthority(ctx, cli)
	if err != nil {
		return err
	}
	if err = VerifyDinDRelease(ctx, instances.Registry{Home: home}, cli, target); err != nil {
		return err
	}
	// Reuse a verified immutable release tag, including a previous interrupted
	// preparation. Never replace a canonical tag pinned by another receipt.
	var existing string
	var inspectErr error
	switch repository {
	case "nelvi-terminal-runtime":
		existing, inspectErr = inspectTerminalImage(ctx, cli, target)
	case "nelvi-native-runtime":
		existing, inspectErr = inspectNativeRuntimeImageForArch(ctx, cli, target, architecture)
	default:
		return errors.New("UNKNOWN_MANAGED_RELEASE_IMAGE")
	}
	if inspectErr == nil {
		platform, e := cli.Run(ctx, "image", "inspect", "--format", "{{.Os}}/{{.Architecture}}", existing)
		if e != nil || platform != "linux/"+architecture {
			return errors.New("MANAGED_IMAGE_EXISTING_PLATFORM_MISMATCH")
		}
		if actual, e := dinDReleaseAuthority(ctx, cli); e != nil || actual != daemon {
			return errors.New("MANAGED_IMAGE_BUILD_DAEMON_CHANGED")
		}
		return nil
	}
	var nonce [32]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return err
	}
	proof, err := recordPreparationImage(ctx, instances.Registry{Home: home}, cli, preparationImage{Instance: strings.TrimPrefix(cli.InnerContainer, "nelvi-dind-"), Scope: "inner", Daemon: daemon, Repo: repository, Release: target})
	if err != nil {
		return err
	}
	remote := dinDReleaseBase + "/" + target + "/" + deploymentDir
	args := []string{"exec", "-e", "NELVI_BUILD_AUTHORIZATION", cli.InnerContainer, "docker", "build", "--progress=plain", "--platform", "linux/" + architecture, "--tag", proof.buildTag(), "--build-arg", "NELVI_VERSION=" + target, "--secret", "id=nelvi_build_authorization,env=NELVI_BUILD_AUTHORIZATION", "--file", remote + "/" + dockerfile}
	args = append(args, proof.labels()...)
	args = append(args, remote)
	if cli.Context != "" {
		args = append([]string{"--context", cli.Context}, args...)
	}
	deadline, cancel := context.WithTimeout(ctx, 60*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(deadline, "docker", args...)
	engine.InheritLifecycleLock(deadline, cmd)
	cmd.Env = append(os.Environ(), "NELVI_BUILD_AUTHORIZATION="+hex.EncodeToString(nonce[:]))
	if err = runImageBuild(deadline, cmd, component, filepath.Join(home, "management", "logs")); err != nil {
		return err
	}
	if err = proof.publish(ctx, cli); err != nil {
		return err
	}
	if actual, e := dinDReleaseAuthority(ctx, cli); e != nil || actual != daemon {
		return errors.New("MANAGED_IMAGE_BUILD_DAEMON_CHANGED")
	}
	if platform, e := cli.Run(ctx, "image", "inspect", "--format", "{{.Os}}/{{.Architecture}}", repository+":"+target); e != nil || platform != "linux/"+architecture {
		return errors.New("MANAGED_IMAGE_BUILD_PLATFORM_MISMATCH")
	}
	return nil
}

// PrepareControllerImage prepares only the stable Docker CLI environment. The
// executable and its APK trust bundle were built and verified in StageReleaseBundle.
func PrepareControllerImage(ctx context.Context, root, home, target, architecture string, cli engine.Client) (string, error) {
	verified, meta, _, err := DeploymentRelease(home, target)
	if err != nil || verified != root || meta.Architecture != architecture || meta.Services["nelvi-service-controller"].Executable != "bin/nelvi-service-controller" {
		return "", errors.New("CONTROLLER_SOURCE_NOT_VERIFIED")
	}
	return PrepareRuntimeLauncher(ctx, instances.Registry{Home: home}, cli, strings.TrimPrefix(cli.InnerContainer, "nelvi-dind-"), target, meta, "nelvi-service-controller", "")
}

// Verify the actual running executable, not just its image tag or readiness port.
func verifyControllerArtifact(ctx context.Context, cli engine.Client, c engine.ContainerEvidence, meta Manifest) error {
	artifact := meta.Services["nelvi-service-controller"].Executable
	digest := meta.Files[artifact]
	if c.Image != ControllerRuntimeTag || !c.Running || artifact != "bin/nelvi-service-controller" || !releaseFileDigest.MatchString(digest) {
		return errors.New("CONTROLLER_ARTIFACT_PROOF_MISSING")
	}
	if _, err := cli.Run(ctx, "exec", c.ID, "/usr/local/bin/nelvi-controller-start", "healthcheck", meta.artifactRef(), digest); err != nil {
		return err
	}
	return nil
}
