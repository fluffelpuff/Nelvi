package update

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
)

// A source release can be prepared before the first installation exists.
// Use the same DinD carrier image as the managed instances, but without an
// instance registration, published ports, host socket, or persistent data.
// The lifetime is bounded even if the invoking host process is killed.
func buildSourceWithCompilerCarrier(ctx context.Context, root, home, version, architecture, dockerContext, distribution, buildMode string) (result Manifest, retErr error) {
	if !filepath.IsAbs(root) || !filepath.IsAbs(home) || hostpath.NoSymlinkPath(root) != nil || hostpath.NoSymlinkPath(home) != nil {
		return result, errors.New("SOURCE_BUILD_PATHS_INVALID")
	}
	mode, err := ResolveBuildMode(buildMode)
	if err != nil {
		return result, err
	}
	if _, err = ValidateSourceBuildSelection(root, version, mode); err != nil {
		return result, err
	}
	artifact, err := ReleaseArtifact(version, mode)
	if err != nil {
		return result, err
	}
	if architecture != "amd64" && architecture != "arm64" {
		return result, errors.New("INVALID_SOURCE_BUILD_TARGET")
	}
	if distribution != "nelvi" && distribution != "nelvi-minimal" {
		return result, errors.New("INVALID_DISTRIBUTION")
	}
	for _, rel := range []string{"VERSION", "src/VERSION"} {
		raw, e := hostpath.SafeFile(filepath.Join(root, rel))
		if e != nil || strings.TrimSpace(string(raw)) != version {
			return result, errors.New("SOURCE_RELEASE_VERSION_MISMATCH")
		}
	}
	return withCompilerCarrier(ctx, root, home, artifact, dockerContext, func() error {
		if _, e := os.Lstat(filepath.Join(home, "shared", "releases", artifact)); e == nil {
			return errors.New("IMMUTABLE_RELEASE_EXISTS")
		} else if !os.IsNotExist(e) {
			return e
		}
		return nil
	}, func(cli engine.Client, daemon string, session compilerSession, lock *os.File) (Manifest, error) {
		return buildSourceDistribution(ctx, root, home, version, architecture, cli, daemon, distribution, mode, session, lock)
	})
}

// A single carrier lifecycle is shared by source staging and the existing
// registry-image build. Each callback uses only the attested inner daemon.
func withCompilerCarrier[T any](ctx context.Context, root, home, artifact, dockerContext string, before func() error, build func(engine.Client, string, compilerSession, *os.File) (T, error)) (result T, retErr error) {
	if !filepath.IsAbs(root) || !filepath.IsAbs(home) || hostpath.NoSymlinkPath(root) != nil || hostpath.NoSymlinkPath(home) != nil {
		return result, errors.New("SOURCE_BUILD_PATHS_INVALID")
	}
	outer := engine.Client{Context: dockerContext, Timeout: 2 * time.Minute}
	outerDaemon, err := outer.DaemonHost(ctx)
	if err != nil {
		return result, err
	}
	lock, err := lockCompiler(home)
	if err != nil {
		return result, err
	}
	defer lock.Close()
	if actual, e := outer.DaemonHost(ctx); e != nil || actual != outerDaemon {
		return result, errors.New("COMPILER_CARRIER_DAEMON_CHANGED")
	}
	if err = recoverCompilerSessions(ctx, home, outer, outerDaemon, ""); err != nil {
		return result, err
	}
	if before != nil {
		if err = before(); err != nil {
			return result, err
		}
	}
	session, err := beginCompilerSession(home, outerDaemon, "", "")
	if err != nil {
		return result, err
	}
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		retErr = errors.Join(retErr, session.retire(c, home, outer))
	}()
	name, tag, label, suffix := session.carrierName(), session.carrierTag(), compilerSessionLabel, session.ID
	stage := filepath.Join(session.dir(home), "carrier")
	if err = os.Mkdir(stage, 0700); err != nil {
		return result, err
	}
	for _, rel := range []string{"docker/dind/Dockerfile", "docker/dind/egress-entrypoint.sh", "host/tools/native-host-egress-dev.sh", "bin/nelvi-native-egress.sha256", "bin/nelvi-native-egress-linux-amd64", "bin/nelvi-native-egress-linux-arm64"} {
		if err = hostpath.NoSymlinkPath(filepath.Dir(filepath.Join(root, rel))); err != nil {
			return result, err
		}

		src := filepath.Join(root, rel)
		st, e := os.Lstat(src)
		if e != nil {
			return result, fmt.Errorf("COMPILER_CARRIER_INPUT_%s: %w", rel, e)
		}
		if !st.Mode().IsRegular() || st.Size() > 64<<20 {
			return result, errors.New("COMPILER_CARRIER_INPUT_INVALID")
		}
		dst := filepath.Join(stage, rel)
		if err = os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
			return result, err
		}
		in, e := os.Open(src)
		if e != nil {
			return result, e
		}
		out, e := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			in.Close()
			return result, e
		}
		n, e := io.Copy(out, io.LimitReader(in, st.Size()+1))
		closeErr := out.Close()
		in.Close()
		if e != nil || closeErr != nil {
			return result, errors.Join(e, closeErr)
		}
		if n != st.Size() {
			return result, errors.New("COMPILER_CARRIER_INPUT_CHANGED")
		}

	}
	logDir := filepath.Join(home, "management", "logs")
	if err = hostpath.NoSymlinkPath(logDir); err != nil {
		return result, err
	}
	if err = os.MkdirAll(logDir, 0700); err != nil {
		return result, err
	}
	args := []string{"build", "--progress=plain", "--tag", tag, "--label", label + "=" + suffix, "--build-arg", "NELVI_VERSION=" + artifact, "-f", filepath.Join(stage, "docker/dind/Dockerfile"), stage}
	if dockerContext != "" {
		args = append([]string{"--context", dockerContext}, args...)
	}
	if actual, e := outer.DaemonHost(ctx); e != nil || actual != outerDaemon {
		return result, errors.New("COMPILER_CARRIER_DAEMON_CHANGED")
	}
	buildCtx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	cmd := exec.CommandContext(buildCtx, "docker", args...)
	cmd.ExtraFiles = []*os.File{lock}
	engine.InheritLifecycleLock(buildCtx, cmd)
	err = runImageBuild(buildCtx, cmd, "COMPILER_CARRIER", logDir)
	cancel()
	if err != nil {
		return result, err
	}
	if d, e := outer.DaemonHost(ctx); e != nil || d != outerDaemon {
		return result, errors.New("COMPILER_CARRIER_DAEMON_CHANGED")
	}
	// --rm removes the temporary container and its anonymous engine volume.
	// The existing managed carrier entrypoint is invoked under a hard expiry.
	if _, err = outer.RunHost(ctx, "run", "-d", "--rm", "--privileged", "--cgroupns=private", "--name", name, "--label", label+"="+suffix, "--entrypoint", "/usr/bin/timeout", tag, "--kill-after=30s", "6h", "/usr/local/bin/nelvi-dind-entrypoint.sh", "dockerd", "--host=unix:///var/run/docker.sock"); err != nil {
		return result, err
	}
	cli := engine.Client{Context: dockerContext, InnerContainer: name, Timeout: 10 * time.Second}
	ready, cancelReady := context.WithTimeout(ctx, 2*time.Minute)
	defer cancelReady()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		daemon, e := cli.Daemon(ready)
		if e == nil {
			return build(cli, daemon, session, lock)
		}
		select {
		case <-ready.Done():
			return result, fmt.Errorf("COMPILER_CARRIER_NOT_READY: %w", ready.Err())
		case <-ticker.C:
		}
	}
}
