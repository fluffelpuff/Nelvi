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
	"nelvi.host/internal/services"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// BuildSource compiles the canonical frontend/Core and app distribution in a
// temporary Linux Docker compiler. This is only build/stage: it does not touch
// running service containers, instance records or update journals.
func BuildSource(ctx context.Context, root, home, version, architecture, dockerContext string) (Manifest, error) {
	return BuildSourceDistribution(ctx, root, home, version, architecture, dockerContext, "nelvi", "MAIN")
}

func BuildSourceDistribution(ctx context.Context, root, home, version, architecture, dockerContext, distribution, buildMode string) (Manifest, error) {
	return buildSourceWithCompilerCarrier(ctx, root, home, version, architecture, dockerContext, distribution, buildMode)
}

// BuildSourceForInstance uses the same compiler and staging implementation,
// but runs compiler containers and builds in the registered inner daemon.
func BuildSourceForInstance(ctx context.Context, root, home, version, architecture string, outer engine.Client, inst instances.Instance, distribution, buildMode string) (Manifest, error) {
	cli, err := outer.ForInstance(ctx, home, inst)
	if err != nil {
		return Manifest{}, err
	}
	daemon, err := cli.Daemon(ctx)
	if err != nil {
		return Manifest{}, err
	}
	lock, err := lockCompiler(home)
	if err != nil {
		return Manifest{}, err
	}
	defer lock.Close()
	outerDaemon, err := outer.DaemonHost(ctx)
	if err != nil {
		return Manifest{}, err
	}
	if err = recoverCompilerSessions(ctx, home, cli, outerDaemon, daemon); err != nil {
		return Manifest{}, err
	}
	session, err := beginCompilerSession(home, outerDaemon, cli.InnerContainer, daemon)
	if err != nil {
		return Manifest{}, err
	}
	result, buildErr := buildSourceDistribution(ctx, root, home, version, architecture, cli, daemon, distribution, buildMode, session, lock)
	cleanupCtx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cleanupErr := session.retire(cleanupCtx, home, outer)
	// The temporary image is removed first, then its now-unreferenced cache.
	if cleanupErr == nil {
		cleanupErr = retireSourceCompilerCache(cleanupCtx, home, cli, daemon)
	}
	return result, errors.Join(buildErr, cleanupErr)
}

func buildSourceDistribution(ctx context.Context, root, home, version, architecture string, cli engine.Client, daemon, distribution, buildMode string, session compilerSession, lock *os.File) (Manifest, error) {
	dockerContext := cli.Context
	var empty Manifest
	if cli.InnerContainer == "" || daemon == "" {
		return empty, errors.New("DIND_REQUIRES_INNER_ENGINE")
	}
	buildMode, err := ResolveBuildMode(buildMode)
	if err != nil {
		return empty, err
	}
	if !hostpath.ProductReleasePattern.MatchString(version) || (architecture != "amd64" && architecture != "arm64") {
		return empty, errors.New("INVALID_SOURCE_BUILD_TARGET")
	}
	if distribution != "nelvi" && distribution != "nelvi-minimal" {
		return empty, errors.New("INVALID_DISTRIBUTION")
	}
	if !filepath.IsAbs(root) || !filepath.IsAbs(home) {
		return empty, errors.New("SOURCE_BUILD_PATHS_MUST_BE_ABSOLUTE")
	}
	if err := hostpath.NoSymlinkPath(root); err != nil {
		return empty, err
	}
	if err := hostpath.NoSymlinkPath(home); err != nil {
		return empty, err
	}
	source := filepath.Join(root, "src")
	sourceVersion, err := hostpath.SafeFile(filepath.Join(root, "VERSION"))
	if err != nil || strings.TrimSpace(string(sourceVersion)) != version {
		return empty, errors.New("SOURCE_RELEASE_VERSION_MISMATCH")
	}
	if v, e := hostpath.SafeFile(filepath.Join(source, "VERSION")); e != nil || strings.TrimSpace(string(v)) != version {
		return empty, errors.New("SOURCE_SUBTREE_VERSION_MISMATCH")
	}
	sourceRelease, err := sourceContract(root, version)
	if err != nil {
		return empty, err
	}
	if !validBuildSelection(sourceRelease.ReleaseType, buildMode) {
		return empty, errors.New("INVALID_RELEASE_BUILD_SELECTION")
	}
	for _, p := range []string{filepath.Join(root, "docker", "host-build", "Dockerfile"), filepath.Join(source, "package-lock.json"), filepath.Join(source, "backend", "go.mod")} {
		if _, e := hostpath.SafeFile(p); e != nil {
			return empty, fmt.Errorf("MISSING_SOURCE_COMPILER_INPUT: %s: %w", filepath.Base(p), e)
		}
	}
	if dockerContext != "" {
		for _, c := range dockerContext {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == '-') {
				return empty, errors.New("INVALID_DOCKER_CONTEXT")
			}
		}
		if len(dockerContext) > 100 {
			return empty, errors.New("INVALID_DOCKER_CONTEXT")
		}
	}
	artifact, err := ReleaseArtifact(version, buildMode)
	if err != nil {
		return empty, err
	}
	target := filepath.Join(home, "shared", "releases", artifact)
	if _, e := os.Lstat(target); e == nil {
		return empty, errors.New("IMMUTABLE_RELEASE_EXISTS")
	} else if !os.IsNotExist(e) {
		return empty, e
	}
	tag := session.buildTag()
	name := session.buildName()
	var e error
	buildToken := make([]byte, 32)
	if _, e := rand.Read(buildToken); e != nil {
		return empty, e
	}
	temp := filepath.Join(session.dir(home), "workspace")
	if e := os.Mkdir(temp, 0700); e != nil {
		return empty, e
	}
	workspace := filepath.Join(temp, "src")
	if e := copyCompilerSource(ctx, source, workspace); e != nil {
		return empty, e
	}
	logDir := filepath.Join(home, "management", "logs")
	if e := hostpath.NoSymlinkPath(logDir); e != nil {
		return empty, e
	}
	if e := os.MkdirAll(logDir, 0700); e != nil {
		return empty, e
	}
	logPath := filepath.Join(logDir, "source-build-"+session.ID+".log")
	logFile, e := os.OpenFile(logPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return empty, e
	}
	defer logFile.Close()
	// Running only the fixed compiler commands from the existing builder.
	job := carrierJob{ctx: ctx, root: root, cli: cli, daemon: daemon, lock: lock, remote: session.remote(), log: logFile, logPath: logPath}
	remote := job.remote
	// Transfer through the outer API, never mount host source into the
	// inner compiler. The carrier writable layer avoids private /tmp mounts.
	if err := job.checkDaemon(ctx); err != nil {
		return empty, err
	}
	if err := job.outer(time.Minute, nil, "exec", cli.InnerContainer, "mkdir", "-m", "700", remote); err != nil {
		return empty, err
	}
	if err := job.outer(15*time.Minute, nil, "cp", "-a", workspace, cli.InnerContainer+":"+remote+"/"); err != nil {
		return empty, err
	}
	compilerContext := filepath.Join(temp, "host-build")
	if err := prepareReleaseCompilerContext(ctx, root, compilerContext); err != nil {
		return empty, err
	}
	if err := job.outer(time.Minute, nil, "cp", compilerContext, cli.InnerContainer+":"+remote+"/"); err != nil {
		return empty, err
	}
	buildContext := remote + "/host-build"
	compilerWorkspace := remote + "/src"

	platform := "linux/" + architecture
	distro := "dist-distribution/host-build-" + session.ID[:14]
	if e := job.inner(65*time.Minute, []string{"NELVI_BUILD_AUTHORIZATION=" + hex.EncodeToString(buildToken)},
		"build", "--platform", platform, "--progress=plain", "--tag", tag, "--label", compilerSessionLabel+"="+session.ID,
		"--secret", "id=nelvi_build_authorization,env=NELVI_BUILD_AUTHORIZATION",
		"--file", buildContext+"/Dockerfile", buildContext); e != nil {
		return empty, e
	}
	script := strings.Join([]string{
		"npm ci --no-audit --no-fund",
		// The system apps are compiled with the Nexa compiler pinned in nexa-release.json.
		"CGO_ENABLED=0 go run -C backend ./cmd/nelvi-nexa-fetch -release \"$PWD/nexa-release.json\" -out /tmp/nexa",
		"export NELVI_NEXAC=/tmp/nexa/nexac",
		"npm run build:frontend",
		"npm run build:compose",
		"npm run generate:system-app-catalog",
		"npm run build:core-app-artifacts",
		"node tools/build-image-distribution.mjs --distribution \"$NELVI_DISTRIBUTION\" --output \"$NELVI_DISTRO_RELATIVE\"",
		"mkdir -p dist-server",
		"cp /nelvi-native-artifacts/* dist-server/",
		"node tools/build-core.mjs",
		"go build -C backend -trimpath -o ../dist-server/nelvi-compose ./cmd/nelvi-compose",
		"CGO_ENABLED=0 go build -C backend -trimpath -o ../dist-server/nelvi-metrics-agent ./cmd/nelvi-metrics-agent",
		"CGO_ENABLED=0 go build -C backend -trimpath -o ../dist-server/nelvi-docker-read-proxy ./cmd/nelvi-docker-read-proxy",
		"cp /nelvi-apk-trust/* backend/internal/servicecontroller/native_apk_trust/",
		"CGO_ENABLED=0 NELVI_VERIFY_EMBEDDED_APK_TRUST=1 go test -C backend -run '^TestNativeV2ReleaseTrustBundle$' ./internal/servicecontroller",
		"CGO_ENABLED=0 go build -C backend -trimpath -ldflags='-s -w' -o ../dist-server/nelvi-service-controller ./cmd/nelvi-service-controller",
		"CGO_ENABLED=0 go build -C backend -trimpath -ldflags='-s -w' -o ../dist-server/nelvi-native-gateway ./cmd/nelvi-native-gateway",
	}, "\n")
	// Docker Desktop may not expose a host-created temporary source directory
	// through bind mounts. Transfer the source through the Docker API instead;
	// this also works when the selected Docker daemon is not local.
	args := []string{"create", "--init", "--name", name, "--platform", platform, "--label", compilerSessionLabel + "=" + session.ID,
		"--security-opt", "no-new-privileges", "--cap-drop=ALL",
		"--workdir", "/work/src",
		"--env", "HOME=/tmp", "--env", "npm_config_cache=/tmp/npm",
		"--env", "GOCACHE=/tmp/go-build", "--env", "GOMODCACHE=/tmp/go-mod",
		"--env", "CGO_ENABLED=1", "--env", "GOOS=linux", "--env", "GOARCH=" + architecture,
		"--env", "NELVI_BUILD_MODE=" + buildMode, "--env", "NELVI_DISTRIBUTION=" + distribution, "--env", "NELVI_DISTRO_RELATIVE=" + distro}
	if runtime.GOOS != "windows" {
		args = append(args, "--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()))
	}
	args = append(args, tag, "sh", "-euc", script)
	if e := job.inner(65*time.Minute, nil, args...); e != nil {
		return empty, e
	}
	// -a keeps the source UID/GID: the compiler runs as the invoking host user.
	if e := job.inner(15*time.Minute, nil, "cp", "-a", compilerWorkspace, name+":/work/"); e != nil {
		return empty, e
	}
	if e := job.inner(65*time.Minute, nil, "start", "-a", name); e != nil {
		return empty, e
	}
	if e := job.exitStatus(name); e != nil {
		return empty, e
	}
	for _, dir := range []string{"dist", "dist-server", "dist-distribution", "dist-compose"} {
		if e := job.inner(15*time.Minute, nil, "cp", name+":/work/src/"+dir, remote+"/"); e != nil {
			return empty, e
		}
		if e := job.outer(15*time.Minute, nil, "cp", cli.InnerContainer+":"+remote+"/"+dir, workspace+string(os.PathSeparator)); e != nil {
			return empty, e
		}
	}
	if err := job.checkDaemon(ctx); err != nil {
		return empty, err
	}
	if _, e := os.Stat(filepath.Join(workspace, distro, "distribution.json")); e != nil {
		return empty, errors.New("SOURCE_DISTRIBUTION_BUILD_MISSING")
	}
	core := filepath.Join(workspace, "dist-server", "nelvi")
	frontend := filepath.Join(workspace, "dist")
	// Angular may place its browser output directly in dist or under browser/.
	// Stage exactly the frontend root whose descriptor was verified.
	descriptorPath := filepath.Join(frontend, "nelvi-frontend-version.json")
	if _, err := os.Stat(descriptorPath); os.IsNotExist(err) {
		descriptorPath = filepath.Join(frontend, "browser", "nelvi-frontend-version.json")
	}
	compiled, e := readReleaseContract(descriptorPath, version, true)
	if e != nil {
		return empty, e
	}
	if compiled.ReleaseType != sourceRelease.ReleaseType || compiled.BuildMode != buildMode || compiled.Implementation != sourceRelease.Implementation {
		return empty, errors.New("SOURCE_BUILD_CONTRACT_MISMATCH")
	}
	staged, e := StageReleaseBundle(ctx, home, version, core, filepath.Dir(descriptorPath), filepath.Join(workspace, distro), root, filepath.Join(workspace, "dist-compose"))
	if e != nil {
		return empty, e
	}
	if _, e = VerifyRelease(home, artifact); e != nil {
		return empty, e
	}
	return staged, nil
}

type boundedBuildLog struct {
	to        io.Writer
	remaining int64
}

func (b *boundedBuildLog) Write(p []byte) (int, error) {
	if int64(len(p)) > b.remaining {
		return 0, errors.New("SOURCE_BUILD_LOG_SIZE_LIMIT")
	}
	n, e := b.to.Write(p)
	b.remaining -= int64(n)
	return n, e
}
func copyCompilerSource(ctx context.Context, src, dest string) error {
	count := 0
	var total int64
	return filepath.WalkDir(src, func(p string, item os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if e := ctx.Err(); e != nil {
			return e
		}
		rel, e := filepath.Rel(src, p)
		if e != nil {
			return e
		}
		if rel == "." {
			return os.Mkdir(dest, 0700)
		}
		for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
			switch part {
			case "node_modules", "dist", "dist-server", "dist-compose", "dist-distribution", ".git", ".angular":
				if item.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
		}
		if item.Type()&os.ModeSymlink != 0 {
			return errors.New("COMPILER_SOURCE_SYMLINK_REJECTED")
		}
		if !item.IsDir() {
			switch strings.ToLower(filepath.Ext(rel)) {
			case ".napp", ".nservice", ".naddon", ".nbundle", ".nxb", ".nelvi":
				return nil // generated package, always rebuilt in the compiler
			}
		}
		dst := filepath.Join(dest, rel)
		if item.IsDir() {
			return os.MkdirAll(dst, 0700)
		}
		if !item.Type().IsRegular() {
			return errors.New("UNSAFE_COMPILER_SOURCE")
		}
		stat, e := item.Info()
		if e != nil {
			return e
		}
		count++
		total += stat.Size()
		if count > 100000 || total > 4<<30 {
			return errors.New("COMPILER_SOURCE_TOO_LARGE")
		}
		in, e := os.Open(p)
		if e != nil {
			return e
		}
		defer in.Close()
		out, e := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if e != nil {
			return e
		}
		n, e := io.Copy(out, io.LimitReader(in, stat.Size()+1))
		if e == nil && n != stat.Size() {
			e = errors.New("COMPILER_SOURCE_CHANGED_DURING_COPY")
		}
		closeErr := out.Close()
		if e != nil {
			return e
		}
		return closeErr
	})
}

// Combine the existing Native Runtime build stages with the existing temporary
// release compiler. There is one compiler session, one image and one cleanup
// path. The source inventory is identical to Native Lab's embedded context.
func prepareReleaseCompilerContext(ctx context.Context, root, dest string) error {
	source := filepath.Join(root, "host/internal/services/native-runtime")
	data, _, err := services.NativeBuildContext()
	if err != nil {
		return err
	}
	if err = matchEmbeddedNativeSource(root, data); err != nil {
		return err
	}
	names, err := services.NativeBuildFiles(os.DirFS(source))
	if err != nil {
		return err
	}
	if err = os.Mkdir(dest, 0700); err != nil {
		return err
	}
	for _, name := range names {
		if err = ctx.Err(); err != nil {
			return err
		}
		raw, e := hostpath.SafeFile(filepath.Join(source, name))
		if e != nil {
			return e
		}
		path := filepath.Join(dest, name)
		if e = os.MkdirAll(filepath.Dir(path), 0700); e != nil {
			return e
		}
		if e = os.WriteFile(path, raw, 0600); e != nil {
			return e
		}
	}
	native, err := hostpath.SafeFile(filepath.Join(dest, "Dockerfile"))
	if err != nil {
		return err
	}
	compiler, err := hostpath.SafeFile(filepath.Join(root, "docker/host-build/Dockerfile"))
	if err != nil {
		return err
	}
	// The parser directive must precede all stages; the original compiler
	// remains the final stage and copies only the verified build outputs.
	raw := append([]byte("# syntax=docker/dockerfile:1.7\n"), native...)
	raw = append(raw, '\n')
	raw = append(raw, compiler...)
	return os.WriteFile(filepath.Join(dest, "Dockerfile"), raw, 0600)
}
