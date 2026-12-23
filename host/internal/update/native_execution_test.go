package update

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/services"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Explicit platform acceptance, never part of ordinary offline go test.
// Builds the canonical direct runtime image and
// transfers them via the existing verified Inner Docker import path.
func TestNativeExecutionPlatform(t *testing.T) {
	instance := os.Getenv("NELVI_NATIVE_TEST_INSTANCE")
	if instance == "" {
		t.Skip("explicit platform test required")
	}
	if hostpath.ValidateID(instance) != nil {
		t.Fatal("invalid instance")
	}
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	version, err := hostpath.SafeFile(filepath.Join(root, "VERSION"))
	if err != nil {
		t.Fatal(err)
	}
	release := strings.TrimSpace(string(version))
	if !releaseRe.MatchString(release) {
		t.Fatal("invalid release")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Minute)
	defer cancel()
	cli := engine.Client{InnerContainer: "nelvi-dind-" + instance, Timeout: 2 * time.Minute}
	outer, err := getDinDOuter(ctx, cli, cli.InnerContainer)
	if err != nil || verifyDinDOuterIdentity(outer, instance) != nil || !outer.State.Running {
		t.Fatal("unverified Outer Docker")
	}
	daemon, err := cli.Run(ctx, "info", "--format", "{{.ID}}")
	if err != nil || daemon == "" {
		t.Fatal("unverified Inner Docker")
	}
	check := func() error {
		got, e := getDinDOuter(ctx, cli, cli.InnerContainer)
		if e != nil || got.ID != outer.ID || !got.State.Running || verifyDinDOuterIdentity(got, instance) != nil {
			return fmt.Errorf("Outer Docker changed")
		}
		id, e := cli.Run(ctx, "info", "--format", "{{.ID}}")
		if e != nil || id != daemon {
			return fmt.Errorf("Inner Docker changed")
		}
		return nil
	}
	architecture, err := cli.Run(ctx, "info", "--format", "{{.Architecture}}")
	if err != nil {
		t.Fatal(err)
	}
	arch := map[string]string{"aarch64": "arm64", "arm64": "arm64", "x86_64": "amd64", "amd64": "amd64"}[architecture]
	if arch == "" {
		t.Fatal("unsupported architecture")
	}
	archive, source, err := services.NativeBuildContext()
	if err != nil {
		t.Fatal(err)
	}
	if err = matchEmbeddedNativeSource(root, archive); err != nil {
		t.Fatal(err)
	}
	var nonce [12]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		t.Fatal(err)
	}
	if err = check(); err != nil {
		t.Fatal(err)
	}
	tag := fmt.Sprintf("nelvi-native-runtime-direct-test:%s-%x", arch, nonce)
	p := NativeV2Candidate{Component: "native-runtime-system", SourceSHA256: source, Tag: tag}
	build := exec.CommandContext(ctx, "docker", "build", "--progress=plain", "--platform", "linux/"+arch, "--tag", tag, "--label", "org.nelvi.version="+release, "--label", "org.nelvi.native.v2-source="+source, "--build-arg", "NELVI_P2_SOURCE="+source, "-")
	build.Stdin = bytes.NewReader(archive)
	if err = runImageBuild(ctx, build, "NATIVE_RUNTIME"); err != nil {
		t.Fatal(err)
	}
	if err = check(); err != nil {
		t.Fatal(err)
	}
	image, err := transferVerifiedImage(ctx, root, release, tag, cli, func(c context.Context, run func(context.Context, ...string) (string, error), target string) (string, error) {
		raw, e := run(c, "image", "inspect", tag)
		if e != nil {
			return "", e
		}
		return parseNativeV2Candidate(raw, target, arch, p)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = check(); err != nil {
		t.Fatal(err)
	}
	if err = services.ProbeNativeDirect(ctx, cli, daemon, image, source); err != nil {
		t.Fatal(err)
	}
	if err = check(); err != nil {
		t.Fatal(err)
	}
	t.Logf("NATIVE_EXECUTION_PLATFORM_PASS image=%s source=%s; full application acceptance remains separate", image, source)
}
