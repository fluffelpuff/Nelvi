package update

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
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
	"nelvi.host/internal/instances"
)

// The ordinary installer/updater and Native Lab share the exact same base
// image build and cache. Ownership belongs to deployed containers, not images.
// A release journal may bind an additional tag to the verified cached ID.
func canonicalNativeImageTag(component, release, arch, source string) string {
	key := sha256.Sum256([]byte(release + "\x00" + arch + "\x00" + source))
	return fmt.Sprintf("nelvi-%s:source-%s-%x", component, arch, key)
}

func prepareNativeGatewayContext(ctx context.Context, root string) (string, string, error) {
	return prepareNativeGatewayContextIn(ctx, root, "", "nelvi-native-gateway-build-")
}

func prepareNativeGatewayContextIn(ctx context.Context, root, parent, prefix string, artifact ...bool) (string, string, error) {
	stage, e := os.MkdirTemp(parent, prefix)
	if e != nil {
		return "", "", e
	}
	fail := func(err error) (string, string, error) { os.RemoveAll(stage); return "", "", err }
	if len(artifact) != 0 && artifact[0] {
		for _, file := range []string{"Dockerfile.runtime", "nelvi-native-gateway-start.sh"} {
			b, err := hostpath.SafeFile(filepath.Join(root, "docker/native-gateway", file))
			if err != nil {
				return fail(err)
			}
			target := file
			if file == "Dockerfile.runtime" {
				target = "Dockerfile"
			}
			if err = os.WriteFile(filepath.Join(stage, target), b, 0600); err != nil {
				return fail(err)
			}
		}
		hash, err := nativeV2TreeSHA(ctx, stage)
		if err != nil {
			return fail(err)
		}
		return stage, hash, nil
	}
	if e = hostpath.NoSymlinkPath(filepath.Join(root, "src/backend")); e != nil {
		return fail(e)
	}
	if e = os.Mkdir(filepath.Join(stage, "src"), 0700); e != nil {
		return fail(e)
	}
	if e = copyCompilerSource(ctx, filepath.Join(root, "src/backend"), filepath.Join(stage, "src/backend")); e != nil {
		return fail(e)
	}
	df, e := hostpath.SafeFile(filepath.Join(root, "docker/native-gateway/Dockerfile"))
	if e != nil {
		return fail(e)
	}
	if e = os.WriteFile(filepath.Join(stage, "Dockerfile"), df, 0600); e != nil {
		return fail(e)
	}
	hash, e := nativeV2TreeSHA(ctx, stage)
	if e != nil {
		return fail(e)
	}
	return stage, hash, nil
}

// Build only in the caller's verified instance engine. The context is streamed
// as a tar archive, so neither the outer image store nor a carrier bind mount
// participates in the build. Pin the carrier ID as well as the inner daemon.
func buildNativeInner(ctx context.Context, cli engine.Client, expected, component, logDir string, input io.Reader, args ...string) error {
	if !strings.HasPrefix(cli.InnerContainer, "nelvi-dind-") || hostpath.ValidateID(strings.TrimPrefix(cli.InnerContainer, "nelvi-dind-")) != nil || expected == "" || input == nil {
		return errors.New("NATIVE_INNER_BUILD_AUTHORITY_REQUIRED")
	}
	outer, err := getDinDOuter(ctx, cli, cli.InnerContainer)
	if err != nil || !outer.State.Running || verifyDinDOuterIdentity(outer, cli.InnerContainer[len("nelvi-dind-"):]) != nil {
		return errors.New("NATIVE_INNER_BUILD_CARRIER_INVALID")
	}
	check := func() error {
		current, e := getDinDOuter(ctx, cli, cli.InnerContainer)
		if e != nil || current.ID != outer.ID || !current.State.Running {
			return errors.New("NATIVE_INNER_BUILD_CARRIER_CHANGED")
		}
		if daemon, e := cli.Daemon(ctx); e != nil || daemon != expected {
			return errors.New("NATIVE_INNER_BUILD_DAEMON_CHANGED")
		}
		return nil
	}
	if err = check(); err != nil {
		return err
	}
	// Existing installations may reach candidate preparation before their
	// first image-coordination mount is provisioned. Use its canonical creator.
	if err = PrepareNativeImageMount(ctx, cli, strings.TrimPrefix(cli.InnerContainer, "nelvi-dind-"), expected); err != nil {
		return err
	}
	var nonce [32]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return err
	}
	// Share the existing image-coordination lock with recovery and retention.
	// Fixed script, explicit argument vector, and unchanged binary tar stdin.
	const innerBuild = `
set -eu
p=/opt/nelvi/native-image-coordination
test ! -L "$p" && test -d "$p" && test "$(stat -c %u:%a "$p")" = 0:750
exec 9<"$p"
flock -w 120 9
test ! -L "$p" && test "$(stat -Lc %d:%i "$p")" = "$(stat -Lc %d:%i /proc/self/fd/9)"
expected="$1"; shift
test "$(docker info --format '{{.ID}}')" = "$expected"
docker build "$@"
test "$(docker info --format '{{.ID}}')" = "$expected"
`
	argv := append([]string{"exec", "-i", "-e", "NELVI_BUILD_AUTHORIZATION", outer.ID, "sh", "-ec", innerBuild, "nelvi-native-build", expected}, args...)
	if cli.Context != "" {
		argv = append([]string{"--context", cli.Context}, argv...)
	}
	deadline, cancel := context.WithTimeout(ctx, 60*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(deadline, "docker", argv...)
	engine.InheritLifecycleLock(deadline, cmd)
	cmd.Env = append(os.Environ(), "NELVI_BUILD_AUTHORIZATION="+hex.EncodeToString(nonce[:]))
	cmd.Stdin = input
	if err = runImageBuild(deadline, cmd, component, logDir); err != nil {
		return err
	}
	return check()
}

// A private, bounded regular-file context. It is generated from the same
// staged sources used for the source digest; no host filesystem is mounted.
func nativeContextArchive(ctx context.Context, stage string) (*os.File, error) {
	f, err := os.CreateTemp("", "nelvi-native-context-*.tar")
	if err != nil {
		return nil, err
	}
	// The archive is consumed through its open descriptor, never by pathname.
	// Unlink immediately so an interrupted host process cannot orphan it.
	if err = os.Remove(f.Name()); err != nil {
		f.Close()
		return nil, err
	}
	fail := func(e error) (*os.File, error) { f.Close(); return nil, e }
	tw := tar.NewWriter(f)
	var total int64
	count := 0
	err = filepath.WalkDir(stage, func(path string, d os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if e = ctx.Err(); e != nil {
			return e
		}
		if path == stage {
			return nil
		}
		rel, e := filepath.Rel(stage, path)
		if e != nil {
			return e
		}
		if !d.IsDir() && !d.Type().IsRegular() {
			return errors.New("NATIVE_BUILD_CONTEXT_INVALID")
		}
		st, e := d.Info()
		if e != nil {
			return e
		}
		count++
		total += st.Size()
		if count > 100000 || total > 4<<30 {
			return errors.New("NATIVE_BUILD_CONTEXT_TOO_LARGE")
		}
		h, e := tar.FileInfoHeader(st, "")
		if e != nil {
			return e
		}
		h.Name = filepath.ToSlash(rel)
		if e = tw.WriteHeader(h); e != nil {
			return e
		}
		if d.IsDir() {
			return nil
		}
		in, e := os.Open(path)
		if e != nil {
			return e
		}
		defer in.Close()
		n, e := io.Copy(tw, io.LimitReader(in, st.Size()+1))
		if e != nil {
			return e
		}
		if n != st.Size() {
			return errors.New("NATIVE_BUILD_CONTEXT_CHANGED")
		}
		return nil
	})
	if err != nil {
		return fail(err)
	}
	if err = tw.Close(); err != nil {
		return fail(err)
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return fail(err)
	}
	return f, nil
}

func ensureCanonicalNativeImage(ctx context.Context, cli engine.Client, expected, release, arch string, p NativeV2Candidate, stage string, archive []byte, logDir string, preparation *instances.Registry) (string, string, error) {
	tag := p.canonicalTag(release, arch)
	inspect := func() (string, error) {
		if actual, e := cli.Daemon(ctx); e != nil || actual != expected {
			return "", errors.New("NATIVE_INNER_BUILD_DAEMON_CHANGED")
		}
		raw, e := cli.Run(ctx, "image", "inspect", tag)
		if e != nil {
			return "", e
		}
		return parseNativeV2Candidate(raw, release, arch, p)
	}
	if id, e := inspect(); e == nil {
		return tag, id, nil
	}
	args := []string{"--progress=plain", "--platform", "linux/" + arch, "--label", "org.nelvi.version=" + p.imageVersion(release), "--label", "org.nelvi.native.v2-source=" + p.SourceSHA256}
	var input io.Reader
	switch p.Component {
	case "native-runtime-system":
		if len(archive) == 0 {
			return "", "", errors.New("NATIVE_RUNTIME_CONTEXT_MISSING")
		}
		args = append(args, "--build-arg", "NELVI_P2_SOURCE="+p.SourceSHA256)
		if p.ArtifactSHA256 != "" {
			args = append(args, "--target", "release-runtime")
		}
		input = bytes.NewReader(archive)
	case "native-gateway-system":
		if stage == "" {
			return "", "", errors.New("NATIVE_GATEWAY_CONTEXT_MISSING")
		}
		f, e := nativeContextArchive(ctx, stage)
		if e != nil {
			return "", "", e
		}
		defer f.Close()
		input = f
		args = append(args, "--secret", "id=nelvi_build_authorization,env=NELVI_BUILD_AUTHORIZATION")
	default:
		return "", "", errors.New("NATIVE_COMPONENT_UNKNOWN")
	}
	var proof preparationImage
	buildTag := tag
	if preparation != nil {
		var e error
		proof, e = recordPreparationImage(ctx, *preparation, cli, preparationImage{Instance: strings.TrimPrefix(cli.InnerContainer, "nelvi-dind-"), Scope: "inner", Daemon: expected, Repo: "nelvi-" + p.Component, Release: release, Architecture: arch, SourceSHA256: p.SourceSHA256, Artifact: p.ArtifactSHA256 != ""})
		if e != nil {
			return "", "", e
		}
		if proof.Staged {
			buildTag = proof.buildTag()
		}
		args = append(args, proof.labels()...)
	}
	if e := buildNativeInner(ctx, cli, expected, p.Component, logDir, input, append(args, "--tag", buildTag, "-")...); e != nil {
		return "", "", e
	}
	if e := proof.publish(ctx, cli); e != nil {
		return "", "", e
	}
	id, e := inspect()
	return tag, id, e
}
