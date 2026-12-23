package update

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/instances"
	"nelvi.host/internal/services"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Candidate preparation is deliberately not release activation. Neither image
// is referenced by the running deployment or substituted for the v1 base.
type NativeV2Candidate struct {
	Component      string `json:"component"`
	SourceSHA256   string `json:"sourceSha256"`
	Tag            string `json:"tag"`
	ImageID        string `json:"imageId,omitempty"`
	ArtifactSHA256 string `json:"artifactSha256,omitempty"`
}
type NativeV2Candidates struct {
	Instance     string              `json:"instance"`
	DaemonID     string              `json:"daemonId"`
	Release      string              `json:"release"`
	Architecture string              `json:"architecture"`
	Images       []NativeV2Candidate `json:"images"`
	Active       bool                `json:"active"`
}

const nativeGatewayRuntimeVersion = "runtime-v1" // shared managed Native runtime image version

func (p NativeV2Candidate) imageVersion(release string) string {
	if p.ArtifactSHA256 != "" {
		return nativeGatewayRuntimeVersion
	}
	return release
}
func (p NativeV2Candidate) canonicalTag(release, arch string) string {
	return canonicalNativeImageTag(p.Component, p.imageVersion(release), arch, p.SourceSHA256)
}
func (p NativeV2Candidate) validArtifact() bool {
	return p.ArtifactSHA256 == "" || ((p.Component == "native-gateway-system" || p.Component == "native-runtime-system") && releaseFileDigest.MatchString(p.ArtifactSHA256))
}

// Verify the executable binding against the already verified release inventory.
func VerifyNativeV2ReleaseArtifacts(meta Manifest, p NativeV2Candidates) error {
	if len(p.Images) != 2 || p.Release != meta.artifactRef() {
		return errors.New("NATIVE_V2_RELEASE_ARTIFACT_MISMATCH")
	}
	runtime := p.Images[0]
	digest, err := nativeRuntimeArtifactDigest(meta)
	if err != nil {
		return err
	}
	if runtime.Component != "native-runtime-system" || !runtime.validArtifact() || runtime.ArtifactSHA256 != digest {
		return errors.New("NATIVE_V2_RUNTIME_ARTIFACT_MISMATCH")
	}
	gateway := p.Images[1]
	if gateway.Component != "native-gateway-system" || !gateway.validArtifact() {
		return errors.New("NATIVE_V2_GATEWAY_ARTIFACT_INVALID")
	}
	expected := ""
	if a, ok := meta.Services["nelvi-native-gateway"]; ok {
		if a.Executable != "bin/nelvi-native-gateway" || !releaseFileDigest.MatchString(meta.Files[a.Executable]) {
			return errors.New("NATIVE_V2_GATEWAY_ARTIFACT_INVALID")
		}
		expected = meta.Files[a.Executable]
	}
	if gateway.ArtifactSHA256 != expected {
		return errors.New("NATIVE_V2_GATEWAY_ARTIFACT_MISMATCH")
	}
	return nil
}

var nativeV2CandidateNonce = regexp.MustCompile(`^[a-f0-9]{24}$`)
var nativeV2InstallOperation = regexp.MustCompile(`^[a-f0-9]{64}$`)

// Reuse the same immutable preparation proof in the ordinary installer,
// updater and manual staging operation. It is not provider readiness.
func (p NativeV2Candidates) validateIdentity(instance, daemon, release, arch string) error {
	if p.Active || hostpath.ValidateID(instance) != nil || daemon == "" || !releaseRe.MatchString(release) || (arch != "amd64" && arch != "arm64") || p.Instance != instance || p.DaemonID != daemon || p.Release != release || p.Architecture != arch {
		return errors.New("NATIVE_V2_CANDIDATE_PROOF_INVALID")
	}
	return nil
}

func (p NativeV2Candidates) validate(instance, daemon, release, arch string) error {
	bad := errors.New("NATIVE_V2_CANDIDATE_PROOF_INVALID")
	if p.validateIdentity(instance, daemon, release, arch) != nil || len(p.Images) != 2 {
		return bad
	}
	for i, component := range []string{"native-runtime-system", "native-gateway-system"} {
		image := p.Images[i]
		prefix := "nelvi-" + component + ":dev-" + arch + "-"
		if image.Component != component || !image.validArtifact() || !dockerImageDigest.MatchString("sha256:"+image.SourceSHA256) || !dockerImageDigest.MatchString(image.ImageID) {
			return bad
		}
		if image.ArtifactSHA256 != "" {
			if image.Tag != image.canonicalTag(release, arch) {
				return bad
			}
		} else if !strings.HasPrefix(image.Tag, prefix) || !nativeV2CandidateNonce.MatchString(strings.TrimPrefix(image.Tag, prefix)) {
			return bad
		}
	}
	if p.Images[0].ImageID == p.Images[1].ImageID || (p.Images[0].ArtifactSHA256 == "" && p.Images[1].ArtifactSHA256 == "" && strings.TrimPrefix(p.Images[0].Tag, "nelvi-native-runtime-system:dev-"+arch+"-") != strings.TrimPrefix(p.Images[1].Tag, "nelvi-native-gateway-system:dev-"+arch+"-")) {
		return bad
	}
	return nil
}

func (p NativeV2Candidates) validateSelection(instance, daemon, release, arch string, disabled bool) error {
	if disabled && len(p.Images) == 0 {
		return p.validateIdentity(instance, daemon, release, arch)
	}
	return p.validate(instance, daemon, release, arch)
}

func verifyNativeV2CandidateImages(ctx context.Context, run func(context.Context, ...string) (string, error), p NativeV2Candidates, instance, daemon, release, arch string, disabled ...bool) error {
	if err := p.validateSelection(instance, daemon, release, arch, len(disabled) == 1 && disabled[0]); err != nil {
		return err
	}
	checkDaemon := func() error {
		actual, err := run(ctx, "info", "--format", "{{.ID}}")
		if err != nil || actual != daemon {
			return errors.New("NATIVE_V2_DAEMON_CHANGED")
		}
		return nil
	}
	if err := checkDaemon(); err != nil {
		return err
	}
	for _, image := range p.Images {
		for _, ref := range []string{image.ImageID, image.Tag} {
			raw, err := run(ctx, "image", "inspect", ref)
			if err != nil {
				return err
			}
			actual, err := parseNativeV2Candidate(raw, release, arch, image)
			if err != nil || actual != image.ImageID {
				return errors.New("NATIVE_V2_CANDIDATE_IMAGE_CHANGED")
			}
		}
	}
	return checkDaemon()
}

func parseNativeV2Candidate(raw, release, arch string, proof NativeV2Candidate) (string, error) {
	var images []struct {
		ID           string `json:"Id"`
		OS           string `json:"Os"`
		Architecture string `json:"Architecture"`
		Config       struct {
			Labels                   map[string]string
			User                     string
			Entrypoint, Cmd, OnBuild []string
			Volumes                  map[string]any
		}
	}
	bad := errors.New("NATIVE_V2_CANDIDATE_IDENTITY_INVALID")
	if json.Unmarshal([]byte(raw), &images) != nil || len(images) != 1 || !releaseRe.MatchString(release) || (arch != "arm64" && arch != "amd64") || !dockerImageDigest.MatchString("sha256:"+proof.SourceSHA256) {
		return "", bad
	}
	i := images[0]
	l := i.Config.Labels
	if !dockerImageDigest.MatchString(i.ID) || i.OS != "linux" || i.Architecture != arch || l["org.nelvi.component"] != proof.Component || !proof.validArtifact() || l["org.nelvi.version"] != proof.imageVersion(release) || l["org.nelvi.native.runtime-contract"] != "nelvi.native-runtime/v2" || l["org.nelvi.native.v2-source"] != proof.SourceSHA256 || len(i.Config.Cmd) != 0 || len(i.Config.OnBuild) != 0 || len(i.Config.Volumes) != 0 {
		return "", bad
	}
	switch proof.Component {
	case "native-runtime-system":
		label := ""
		if proof.ArtifactSHA256 != "" {
			label = "v1"
		}
		if l["org.nelvi.artifact-reference"] != label {
			return "", bad
		}
		if (i.Config.User != "" && i.Config.User != "0:0") || strings.Join(i.Config.Entrypoint, "\x00") != "/bin/bash\x00/usr/local/bin/nelvi-native-system-start" || l["org.nelvi.native.p2-source"] != proof.SourceSHA256 {
			return "", bad
		}
	case "native-gateway-system":
		entrypoint := "/usr/local/bin/nelvi-native-gateway"
		if proof.ArtifactSHA256 != "" {
			entrypoint = "/usr/local/bin/nelvi-native-gateway-start"
			if l["org.nelvi.artifact-reference"] != "v1" {
				return "", bad
			}
		} else if l["org.nelvi.artifact-reference"] != "" {
			return "", bad
		}
		if i.Config.User != "0:0" || strings.Join(i.Config.Entrypoint, "\x00") != entrypoint {
			return "", bad
		}
	default:
		return "", bad
	}
	return i.ID, nil
}

func matchEmbeddedNativeSource(root string, data []byte) error {
	source := filepath.Join(root, "host/internal/services/native-runtime")
	if e := hostpath.NoSymlinkPath(source); e != nil {
		return e
	}
	for _, dir := range []string{"manager", "sandbox", "relay", "graphics"} {
		if e := hostpath.NoSymlinkPath(filepath.Join(source, dir)); e != nil {
			return e
		}
	}
	names, e := services.NativeBuildFiles(os.DirFS(source))
	if e != nil {
		return e
	}
	want := make(map[string]bool, len(names))
	for _, name := range names {
		want[name] = true
	}
	r := tar.NewReader(bytes.NewReader(data))
	for {
		h, e := r.Next()
		if e == io.EOF {
			if len(want) != 0 {
				return errors.New("NATIVE_V2_CONTEXT_INCOMPLETE")
			}
			return nil
		}
		if e != nil {
			return e
		}
		if !filepath.IsLocal(h.Name) || h.Typeflag != tar.TypeReg || !want[h.Name] {
			return errors.New("NATIVE_V2_CONTEXT_INVALID")
		}
		b, e := io.ReadAll(r)
		if e != nil {
			return e
		}
		if e := hostpath.NoSymlinkPath(filepath.Dir(filepath.Join(root, "host/internal/services/native-runtime", h.Name))); e != nil {
			return e
		}
		actual, e := hostpath.SafeFile(filepath.Join(root, "host/internal/services/native-runtime", h.Name))
		if e != nil || !bytes.Equal(actual, b) {
			return fmt.Errorf("NATIVE_V2_EMBEDDED_SOURCE_MISMATCH: %s", h.Name)
		}
		delete(want, h.Name)
	}
}

// The private gateway staging tree is hashed with framed path, size and
// content digests. Only its Dockerfile and backend build inputs are copied.
func nativeV2TreeSHA(ctx context.Context, root string) (string, error) {
	h := sha256.New()
	e := filepath.WalkDir(root, func(p string, d os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if e = ctx.Err(); e != nil {
			return e
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return errors.New("NATIVE_V2_CONTEXT_INVALID")
		}
		rel, e := filepath.Rel(root, p)
		if e != nil {
			return e
		}
		f, e := os.Open(p)
		if e != nil {
			return e
		}
		defer f.Close()
		content := sha256.New()
		n, e := io.Copy(content, f)
		if e != nil {
			return e
		}
		fmt.Fprintf(h, "%d:%s:%d:%x\n", len(rel), filepath.ToSlash(rel), n, content.Sum(nil))
		return nil
	})
	if e != nil {
		return "", e
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Caller holds the host release lifecycle lock. Require explicit confirmation
// and the registered inner daemon, and never start/stop workloads here.
func PrepareNativeV2Candidates(ctx context.Context, reg instances.Registry, cli engine.Client, inst instances.Instance, root, release, arch, expected string, confirm bool) (NativeV2Candidates, error) {
	return prepareNativeV2Candidates(ctx, reg, cli, inst, root, release, arch, expected, confirm, false)
}

// Prepare candidates only while no update journal holds the instance lock.
func prepareNativeV2Candidates(ctx context.Context, reg instances.Registry, cli engine.Client, inst instances.Instance, root, release, arch, expected string, confirm bool, tracked bool, installOperation ...string) (_ NativeV2Candidates, retErr error) {
	out := NativeV2Candidates{Instance: inst.ID, Release: release, Architecture: arch, Images: []NativeV2Candidate{}}
	if len(installOperation) > 1 || (len(installOperation) == 1 && (!nativeV2InstallOperation.MatchString(installOperation[0]) || inst.Status != "prepared")) {
		return out, errors.New("NATIVE_V2_INSTALL_OPERATION_INVALID")
	}
	if len(installOperation) == 1 {
		base, err := reg.Dir(inst.ID)
		if err != nil {
			return out, err
		}
		if err := hostpath.NoSymlinkPath(filepath.Join(base, "deployment")); err != nil {
			return out, err
		}
		raw, err := hostpath.SafeFile(filepath.Join(base, "deployment", "launch.json"))
		var launch struct{ InstallOperation, Instance, Release, DaemonID, Phase, InstallStep string }
		if err != nil || json.Unmarshal(raw, &launch) != nil || launch.InstallOperation != installOperation[0] || launch.Instance != inst.ID || launch.Release != release || launch.DaemonID != expected || launch.Phase != "installing" || launch.InstallStep != "project" {
			return out, errors.New("NATIVE_V2_INSTALL_OPERATION_UNVERIFIED")
		}
	}
	// An interrupted install owns its aliases until the launch record commits.
	// Ordinary failed preparations have no durable consumer; retire only aliases
	// actually observed in this invocation (never the shared canonical image).
	var created []NativeV2Candidate
	defer func() {
		if retErr != nil && !tracked && len(installOperation) == 0 && len(created) != 0 {
			failed := out
			failed.Images = created
			retErr = errors.Join(retErr, retireUnsealedNativeCandidates(ctx, reg, cli, failed))
		}
	}()
	if !confirm || expected == "" || hostpath.ValidateID(inst.ID) != nil || cli.InnerContainer != "nelvi-dind-"+inst.ID || !validControllerProof("sha256:"+strings.Repeat("0", 64), root, release) || (arch != "amd64" && arch != "arm64") {
		return out, errors.New("NATIVE_V2_CANDIDATE_ARGUMENTS_INVALID")
	}
	if e := hostpath.NoSymlinkPath(filepath.Join(root, "src")); e != nil {
		return out, e
	}
	srcVersion, e := hostpath.SafeFile(filepath.Join(root, "src/VERSION"))
	if e != nil || strings.TrimSpace(string(srcVersion)) != hostpath.ProductVersion(release) {
		return out, errors.New("NATIVE_V2_SOURCE_VERSION_MISMATCH")
	}
	outer, e := getDinDOuter(ctx, cli, cli.InnerContainer)
	if e != nil || !outer.State.Running || verifyDinDOuterIdentity(outer, inst.ID) != nil {
		return out, errors.New("P11_OUTER_IDENTITY_INVALID")
	}
	check := func() error {
		locked, e := reg.Locked(inst.ID)
		if e != nil {
			return e
		}
		if locked {
			return errors.New("NATIVE_V2_INSTANCE_UPGRADE_LOCKED")
		}
		fresh, e := reg.Read(inst.ID)
		if e != nil {
			return e
		}
		if fresh.Engine != inst.Engine || fresh.DockerProject != inst.DockerProject {
			return errors.New("NATIVE_V2_INSTANCE_CHANGED")
		}
		o, e := cli.Audit(ctx, reg.Home, fresh, true)
		if e != nil {
			return e
		}
		if o.DaemonID != expected {
			return errors.New("NATIVE_V2_DAEMON_CHANGED")
		}
		current, e := getDinDOuter(ctx, cli, cli.InnerContainer)
		if e != nil || current.ID != outer.ID || !current.State.Running || verifyDinDOuterIdentity(current, inst.ID) != nil {
			return errors.New("P11_OUTER_IDENTITY_CHANGED")
		}
		return nil
	}
	if e = check(); e != nil {
		return out, e
	}
	out.DaemonID = expected
	// A disabled fresh installation records its verified topology without
	// building unused runtime/gateway images.
	if len(installOperation) == 1 && inst.Configuration != nil && inst.Configuration.NativeRuntimeDisabled {
		return out, nil
	}
	runtimeData, runtimeHash, e := services.NativeBuildContext()
	if e != nil {
		return out, e
	}
	if e = matchEmbeddedNativeSource(root, runtimeData); e != nil {
		return out, e
	}
	var gatewayArtifact, runtimeArtifact string
	if root == filepath.Join(reg.Home, "shared", "releases", release, deploymentDir) {
		_, meta, _, err := DeploymentRelease(reg.Home, release)
		if err != nil {
			return out, err
		}
		runtimeArtifact, err = nativeRuntimeArtifactDigest(meta)
		if err != nil {
			return out, err
		}
		if runtimeArtifact != "" {
			runtimeData, runtimeHash, err = services.NativeRuntimeImageContext()
			if err != nil {
				return out, err
			}
		}
		if a, ok := meta.Services["nelvi-native-gateway"]; ok {
			gatewayArtifact = meta.Files[a.Executable]
			if !releaseFileDigest.MatchString(gatewayArtifact) {
				return out, errors.New("NATIVE_V2_GATEWAY_ARTIFACT_INVALID")
			}
		}
		if runtimeArtifact != "" || gatewayArtifact != "" {
			if err = VerifyDinDRelease(ctx, reg, cli, release); err != nil {
				return out, err
			}
		}
	}
	var stage, gatewayHash string
	if tracked || len(installOperation) == 1 {
		dir, err := nativePreparationDir(reg, inst.ID, true)
		if err != nil {
			return out, err
		}
		if err = clearNativePreparationStages(dir); err != nil {
			return out, err
		}
		stage, gatewayHash, e = prepareNativeGatewayContextIn(ctx, root, dir, "gateway-context-", gatewayArtifact != "")
	} else {
		stage, gatewayHash, e = prepareNativeGatewayContextIn(ctx, root, "", "nelvi-native-gateway-build-", gatewayArtifact != "")
	}
	if e != nil {
		return out, e
	}
	defer os.RemoveAll(stage)
	var nonce [32]byte
	if _, e = rand.Read(nonce[:]); e != nil {
		return out, e
	}
	suffix := hex.EncodeToString(nonce[:12])
	if len(installOperation) == 1 {
		suffix = installOperation[0][:24]
	}
	for _, p := range []NativeV2Candidate{{Component: "native-runtime-system", SourceSHA256: runtimeHash, ArtifactSHA256: runtimeArtifact}, {Component: "native-gateway-system", SourceSHA256: gatewayHash, ArtifactSHA256: gatewayArtifact}} {
		if e = check(); e != nil {
			return out, e
		}
		// Stable release-backed launchers need no per-release alias. Their source and
		// image identity are pinned independently of the executable digest.
		if p.ArtifactSHA256 != "" {
			p.Tag = p.canonicalTag(release, arch)
			var preparation *instances.Registry
			if tracked || len(installOperation) == 1 {
				preparation = &reg
			}
			_, p.ImageID, e = ensureCanonicalNativeImage(ctx, cli, expected, release, arch, p, stage, runtimeData, filepath.Join(reg.Home, "management", "logs"), preparation)
			if e != nil {
				return out, e
			}
			if e = check(); e != nil {
				return out, e
			}
			if p.Component == "native-runtime-system" {
				if e = services.ProbeNativeDirectRelease(ctx, cli, expected, p.ImageID, p.SourceSHA256, release); e != nil {
					return out, e
				}
			}
			out.Images = append(out.Images, p)
			continue
		}
		p.Tag = "nelvi-" + p.Component + ":dev-" + arch + "-" + suffix
		// An operation-specific alias already present after interruption pins the
		// exact image. Do not silently overwrite it with a rebuilt image.
		inventory, e := cli.Run(ctx, "image", "ls", "--all", "--no-trunc", "--format", "{{.Repository}}:{{.Tag}}|{{.ID}}")
		if e != nil {
			return out, e
		}
		var existing string
		for _, line := range strings.Split(inventory, "\n") {
			if strings.HasPrefix(line, p.Tag+"|") {
				if existing != "" {
					return out, errors.New("NATIVE_V2_CANDIDATE_ALIAS_AMBIGUOUS")
				}
				existing = strings.TrimPrefix(line, p.Tag+"|")
				if !dockerImageDigest.MatchString(existing) {
					return out, errors.New("NATIVE_V2_CANDIDATE_ALIAS_INVALID")
				}
			}
		}
		if existing != "" && len(installOperation) == 0 {
			return out, errors.New("NATIVE_V2_CANDIDATE_ALIAS_COLLISION")
		}
		baseID := existing
		if baseID == "" {
			var preparation *instances.Registry
			if tracked || len(installOperation) == 1 {
				preparation = &reg
			}
			_, baseID, e = ensureCanonicalNativeImage(ctx, cli, expected, release, arch, p, stage, runtimeData, filepath.Join(reg.Home, "management", "logs"), preparation)
			if e != nil {
				return out, e
			}
			if e = check(); e != nil {
				return out, e
			}
			p.ImageID = baseID
			created = append(created, p)
			if len(installOperation) == 1 {
				if e = ensureInstallNativePreparation(reg, out, p, false); e != nil {
					return out, e
				}
			} else if tracked {
				if e = recordNativePreparation(reg, out, p); e != nil {
					return out, e
				}
			}
			if _, e = cli.Run(ctx, "tag", baseID, p.Tag); e != nil {
				return out, e
			}
		}
		if e = check(); e != nil {
			return out, e
		}
		raw, e := cli.Run(ctx, "image", "inspect", p.Tag)
		if e != nil {
			return out, e
		}
		p.ImageID, e = parseNativeV2Candidate(raw, release, arch, p)
		if e != nil || p.ImageID != baseID {
			return out, errors.New("NATIVE_V2_CANDIDATE_IMAGE_CHANGED")
		}

		if len(installOperation) == 1 && existing != "" {
			if e = ensureInstallNativePreparation(reg, out, p, true); e != nil {
				return out, e
			}
		}

		if p.Component == "native-runtime-system" {
			if e = services.ProbeNativeDirect(ctx, cli, expected, p.ImageID, p.SourceSHA256); e != nil {
				return out, e
			}
		}
		out.Images = append(out.Images, p)
		if e = check(); e != nil {
			return out, e
		}
	}
	return out, verifyNativeV2CandidateImages(ctx, cli.Run, out, inst.ID, expected, release, arch)
}
