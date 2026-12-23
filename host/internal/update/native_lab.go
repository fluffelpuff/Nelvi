//go:build nelvi_native_lab

package update

// DEV-only lab orchestration. The canonical image inventory, verified image
// transfer, outer/inner identity, volume and container policy remain shared.
import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/services"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
)

const labLabel = "org.nelvi.native.lab"
const labParentLabel = "org.nelvi.native.lab-parent"
const labDaemonLabel = "org.nelvi.native.lab-daemon"
const labBuildLabel = "org.nelvi.native.lab-build"
const labRuntimeRole = "native-runtime-lab"
const labPeer = "/usr/local/bin/nelvi-native-lab-peer"
const labSessions = "/_nelvi/runtime/v1/sessions"
const labInstalls = "/_nelvi/runtime/v1/installations"

var labHash = regexp.MustCompile(`^[a-f0-9]{64}$`)
var labSession = regexp.MustCompile(`^session-[a-f0-9]{24}$`)

func labDigest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

type nativeLab struct {
	ctx                                                                           context.Context
	cli                                                                           engine.Client
	outer, daemon, instance, root, release, arch, owner, name, data, control, dir string
}
type labImage struct {
	ID     string `json:"Id"`
	Config struct {
		Labels map[string]string
		Env    []string
	}
}
type labContainer struct {
	gatewayEnabled bool
	labGuard       bool
	ID             string `json:"Id"`
	Image          string
	Config         struct{ Labels map[string]string }
	State          struct {
		Running bool
		Status  string
		Health  struct{ Status string }
	}
}

func labDecodeOne[T any](raw string) (T, error) {
	var rows []T
	var zero T
	if json.Unmarshal([]byte(raw), &rows) != nil || len(rows) != 1 {
		return zero, errors.New("lab inspect response invalid")
	}
	return rows[0], nil
}
func openNativeLab(ctx context.Context, root, instance string) (*nativeLab, error) {
	if hostpath.ValidateID(instance) != nil {
		return nil, errors.New("invalid instance")
	}
	root, e := filepath.Abs(root)
	if e != nil {
		return nil, e
	}
	root, e = filepath.EvalSymlinks(root)
	if e != nil {
		return nil, e
	}
	version, e := hostpath.SafeFile(filepath.Join(root, "VERSION"))
	if e != nil {
		return nil, e
	}
	release := strings.TrimSpace(string(version))
	if !releaseRe.MatchString(release) {
		return nil, errors.New("invalid release")
	}
	cli := engine.Client{InnerContainer: "nelvi-dind-" + instance, Timeout: 2 * time.Minute}
	outer, e := getDinDOuter(ctx, cli, cli.InnerContainer)
	if e != nil || verifyDinDOuterIdentity(outer, instance) != nil || !outer.State.Running || !labHash.MatchString(outer.ID) {
		return nil, errors.New("unverified Outer Docker")
	}
	daemon, e := cli.Run(ctx, "info", "--format", "{{.ID}}")
	if e != nil || daemon == "" {
		return nil, errors.New("unverified Inner Docker")
	}
	a, e := cli.Run(ctx, "info", "--format", "{{.Architecture}}")
	if e != nil {
		return nil, e
	}
	arch := map[string]string{"aarch64": "arm64", "arm64": "arm64", "x86_64": "amd64", "amd64": "amd64"}[a]
	if arch == "" {
		return nil, errors.New("unsupported Inner Docker architecture")
	}
	owner := "native-lab-" + labDigest([]byte(instance))[:24]
	if owner == instance {
		return nil, errors.New("lab owner collides with instance")
	}
	name := "nelvi-" + owner
	cache, e := os.UserCacheDir()
	if e != nil {
		return nil, e
	}
	dir := filepath.Join(cache, "nelvi-native-lab", owner)
	if e = os.MkdirAll(dir, 0700); e != nil {
		return nil, e
	}
	if e = hostpath.NoSymlinkPath(dir); e != nil {
		return nil, e
	}
	st, e := os.Stat(dir)
	if e != nil || !st.IsDir() || st.Mode().Perm() != 0700 {
		return nil, errors.New("lab cache is not private")
	}
	l := &nativeLab{ctx: ctx, cli: cli, outer: outer.ID, daemon: daemon, instance: instance, root: root, release: release, arch: arch, owner: owner, name: name, data: name + "-data", control: name + "-control", dir: dir}
	return l, l.check()
}
func (l *nativeLab) check() error {
	o, e := getDinDOuter(l.ctx, l.cli, l.cli.InnerContainer)
	if e != nil || o.ID != l.outer || !o.State.Running || verifyDinDOuterIdentity(o, l.instance) != nil {
		return errors.New("lab Outer Docker changed")
	}
	d, e := l.cli.Run(l.ctx, "info", "--format", "{{.ID}}")
	if e != nil || d != l.daemon {
		return errors.New("lab Inner Docker changed")
	}
	return nil
}
func (l *nativeLab) run(args ...string) (string, error) {
	if e := l.check(); e != nil {
		return "", e
	}
	return l.cli.Run(l.ctx, args...)
}
func (l *nativeLab) labelsOK(labels map[string]string) bool {
	return labels[labLabel] == l.owner && labels[labParentLabel] == l.instance && labels[labDaemonLabel] == labDigest([]byte(l.daemon))
}
func (l *nativeLab) labelArgs() []string {
	return []string{"--label", labLabel + "=" + l.owner, "--label", labParentLabel + "=" + l.instance, "--label", labDaemonLabel + "=" + labDigest([]byte(l.daemon))}
}

// The lab's identity is checked before invoking the unchanged production
// policy verifier. Translate only the already verified lab component label in
// this local copy of inspect evidence; never alter actual Docker resources or
// any production inventory query. All other policy fields stay intact.
func (l *nativeLab) policyEvidence(raw, role, canonical string, volume bool) (string, error) {
	rows, e := labDecodeOne[map[string]json.RawMessage](raw)
	if e != nil {
		return "", e
	}
	obj := rows
	if !volume {
		if e = json.Unmarshal(rows["Config"], &obj); e != nil {
			return "", e
		}
	}
	var labels map[string]string
	if e = json.Unmarshal(obj["Labels"], &labels); e != nil || !l.labelsOK(labels) || labels["org.nelvi.instance"] != l.owner || labels["org.nelvi.component"] != role {
		return "", errors.New("lab component identity mismatch")
	}
	labels["org.nelvi.component"] = canonical
	obj["Labels"], e = json.Marshal(labels)
	if e != nil {
		return "", e
	}
	if !volume {
		rows["Config"], e = json.Marshal(obj)
		if e != nil {
			return "", e
		}
	}
	b, e := json.Marshal([]map[string]json.RawMessage{rows})
	return string(b), e
}
func (l *nativeLab) volume(name, component string, create bool, users []string) error {
	role := labRuntimeRole + "-data"
	if component == "native-gateway-control" {
		role = labGatewayRole + "-control"
	}
	if component == "native-runtime-control" {
		role = labRuntimeRole + "-control"
	}
	list, e := l.run("volume", "ls", "--filter", "name="+name, "--format", "{{.Name}}")
	if e != nil {
		return e
	}
	fresh := !slices.Contains(strings.Fields(list), name)
	if fresh {
		if !create || len(users) != 0 {
			return errors.New("lab volume missing")
		}
		args := []string{"volume", "create", "--driver", "local"}
		for _, k := range []string{"org.nelvi.instance", "org.nelvi.managed", "org.nelvi.component", "org.nelvi.native.runtime-contract"} {
			value := nativeV2VolumeLabels(l.owner, component)[k]
			if k == "org.nelvi.component" {
				value = role
			}
			args = append(args, "--label", k+"="+value)
		}
		args = append(args, l.labelArgs()...)
		got, e := l.run(append(args, name)...)
		if e != nil || got != name {
			return errors.New("lab volume creation failed")
		}
	}
	raw, e := l.run("volume", "inspect", name)
	if e != nil {
		return e
	}
	raw, e = l.policyEvidence(raw, role, component, true)
	if e != nil {
		return e
	}
	v, e := nativeV2StageVolumeProof(raw, l.owner, name, component)
	if e != nil || !l.labelsOK(v.Labels) {
		return errors.New("lab volume ownership mismatch")
	}
	actual, e := l.run("ps", "-a", "--no-trunc", "--filter", "volume="+name, "--format", "{{.ID}}")
	if e != nil {
		return e
	}
	have := strings.Fields(actual)
	slices.Sort(have)
	want := slices.Clone(users)
	slices.Sort(want)
	if !slices.Equal(have, want) {
		return errors.New("lab volume has foreign consumers")
	}
	// Canonical mountpoint/owner verification, and mode initialization only for
	// new empty lab volumes. Persistent test data is never reinitialized.
	return nativeV2VolumeDirectory(l.ctx, l.cli, l.check, v.Mountpoint, fresh, false, false)
}
func (l *nativeLab) image(id string) (labImage, error) {
	raw, e := l.run("image", "inspect", id)
	if e != nil {
		return labImage{}, e
	}
	im, e := labDecodeOne[labImage](raw)
	if e != nil {
		return im, e
	}
	labels := im.Config.Labels
	source := labels["org.nelvi.native.p2-source"]
	p := NativeV2Candidate{Component: "native-runtime-system", SourceSHA256: source}
	got, e := parseNativeV2Candidate(raw, labels["org.nelvi.version"], l.arch, p)
	if e != nil || got != im.ID || !l.labelsOK(labels) || !labHash.MatchString(labels[labBuildLabel]) || labels["org.nelvi.native.execution-engine"] != services.NativeExecutionEngine {
		return labImage{}, errors.New("lab image identity invalid")
	}
	return im, nil
}
func (l *nativeLab) container(retirement ...bool) (labContainer, labImage, error) {
	raw, e := l.run("ps", "-a", "--no-trunc", "--filter", "name=^/"+l.name+"$", "--format", "{{.ID}}")
	if e != nil {
		return labContainer{}, labImage{}, e
	}
	if raw == "" {
		return labContainer{}, labImage{}, nil
	}
	if !labHash.MatchString(raw) {
		return labContainer{}, labImage{}, errors.New("ambiguous lab container")
	}
	id := raw
	raw, e = l.run("inspect", id)
	if e != nil {
		return labContainer{}, labImage{}, e
	}
	c, e := labDecodeOne[labContainer](raw)
	if e != nil || c.ID != id || !l.labelsOK(c.Config.Labels) {
		return labContainer{}, labImage{}, errors.New("lab container ownership invalid")
	}
	im, e := l.image(c.Image)
	if e != nil {
		return c, im, e
	}
	source := im.Config.Labels["org.nelvi.native.p2-source"]
	raw, e = l.policyEvidence(raw, labRuntimeRole, "native-runtime-system", false)
	if e != nil {
		return c, im, e
	}
	c.gatewayEnabled = c.Config.Labels[labEgressLabel] == "true"
	var gateway []string
	if c.gatewayEnabled {
		gateway = []string{l.gatewayVolume()}
	}
	got, e := services.VerifyNativeRuntimeWriter(raw, l.owner, l.name, l.data, source, im.ID, l.control, im.Config.Env, gateway...)
	if e != nil && len(retirement) == 1 && retirement[0] && services.PreDiskQuotaNativeRuntimeRelease(im.Config.Labels["org.nelvi.version"]) {
		got, e = services.VerifyPreDiskQuotaNativeRuntimeRetirement(raw, l.owner, l.name, l.data, source, im.ID, l.control, im.Config.Env, true, gateway...)
	}
	if e != nil && len(retirement) == 1 && retirement[0] && im.Config.Labels["org.nelvi.version"] == "26.12.0.2612016" {
		got, e = services.VerifyPreLoopNativeRuntimeRetirement(raw, l.owner, l.name, l.data, source, im.ID, l.control, im.Config.Env, true, gateway...)
	}
	if e != nil && len(retirement) == 1 && retirement[0] && services.PreResourceNativeRuntimeRelease(im.Config.Labels["org.nelvi.version"]) {
		got, e = services.VerifyPreResourceNativeRuntimeRetirement(raw, l.owner, l.name, l.data, source, im.ID, l.control, im.Config.Env, true, gateway...)
	}
	if e != nil || got != id {
		return c, im, errors.New("lab container policy mismatch")
	}
	for _, v := range [][2]string{{l.data, "native-runtime-system"}, {l.control, "native-runtime-control"}} {
		if e = l.volume(v[0], v[1], false, []string{id}); e != nil {
			return c, im, e
		}
	}
	if c.gatewayEnabled {
		g, _, err := l.gatewayContainer()
		if err != nil {
			return c, im, err
		}
		users := []string{id}
		if g.ID != "" {
			users = append(users, g.ID)
		} else if len(retirement) != 1 || !retirement[0] {
			return c, im, errors.New("lab Gateway missing")
		}
		if err = l.volume(l.gatewayVolume(), "native-gateway-control", false, users); err != nil {
			return c, im, err
		}
	}
	return c, im, nil
}
func (l *nativeLab) require() (labContainer, labImage, error) {
	c, im, e := l.container()
	if e == nil && (c.ID == "" || !c.State.Running || c.State.Health.Status != "healthy") {
		e = errors.New("lab not healthy; use setup or inspect logs")
	}
	if e == nil {
		var archive []byte
		var source string
		archive, source, e = services.NativeBuildContext()
		if e == nil {
			e = matchEmbeddedNativeSource(l.root, archive)
		}
		if e == nil && im.Config.Labels["org.nelvi.native.p2-source"] != source {
			e = errors.New("lab runtime source changed; use rebuild")
		}
	}
	return c, im, e
}
func (l *nativeLab) build() (string, error) {
	archive, source, e := services.NativeBuildContext()
	if e != nil {
		return "", e
	}
	if e = matchEmbeddedNativeSource(l.root, archive); e != nil {
		return "", e
	}
	peerSource, e := hostpath.SafeFile(filepath.Join(l.root, "host/cmd/nelvi-native-lab-peer/main.go"))
	if e != nil {
		return "", e
	}
	// Use precisely the same digest-pinned public-key source as the Controller.
	df, e := hostpath.SafeFile(filepath.Join(l.root, "docker/service-controller/Dockerfile"))
	if e != nil {
		return "", e
	}
	re := regexp.MustCompile(`(?m)^FROM (alpine:3\.22\.0@sha256:[a-f0-9]{64}) AS apk-trust$`)
	m := re.FindStringSubmatch(string(df))
	if len(m) != 2 {
		return "", errors.New("canonical Alpine key source missing")
	}
	gatewayDF, e := hostpath.SafeFile(filepath.Join(l.root, "docker/native-gateway/Dockerfile"))
	if e != nil {
		return "", e
	}
	toolchain := regexp.MustCompile(`(?m)^FROM (golang:[0-9.]+-alpine) AS build$`).FindStringSubmatch(string(gatewayDF))
	if len(toolchain) != 2 {
		return "", errors.New("canonical Gateway Go toolchain missing")
	}
	tmp, e := os.MkdirTemp("", "nelvi-lab-build-")
	if e != nil {
		return "", e
	}
	defer os.RemoveAll(tmp)
	if e = hostpath.NoSymlinkPath(filepath.Join(l.root, "src/backend")); e != nil {
		return "", e
	}
	if e = copyCompilerSource(l.ctx, filepath.Join(l.root, "src/backend"), filepath.Join(tmp, "backend")); e != nil {
		return "", e
	}
	if e = os.WriteFile(filepath.Join(tmp, "peer.go"), peerSource, 0600); e != nil {
		return "", e
	}
	baseTag := canonicalNativeImageTag("native-runtime-system", l.release, l.arch, source)
	dockerfile := "FROM " + toolchain[1] + " AS build\n" +
		"RUN --mount=type=secret,id=nelvi_build_authorization,required=true sh -ec 'test \"$(wc -c </run/secrets/nelvi_build_authorization)\" -ge 32'\n" +
		"WORKDIR /src/backend\nCOPY backend/ ./\nCOPY peer.go /src/peer.go\n" +
		"RUN CGO_ENABLED=0 GOOS=linux go build -tags nelvi_native_lab -trimpath -buildvcs=false -o /out/peer /src/peer.go && CGO_ENABLED=0 GOOS=linux go build -tags nelvi_native_lab -trimpath -buildvcs=false -o /out/gateway-peer ./cmd/nelvi-native-lab-gateway-peer\n" +
		"FROM " + m[1] + " AS trust\nRUN mkdir -p /trust && cp -L /etc/apk/keys/*.rsa.pub /trust/\nFROM " + baseTag + "\nCOPY --from=trust /trust/ /opt/nelvi-lab-keys/\nCOPY --from=build /out/peer " + labPeer + "\nCOPY --from=build /out/gateway-peer " + labGatewayPeer + "\n"
	if e = os.WriteFile(filepath.Join(tmp, "Dockerfile"), []byte("# syntax=docker/dockerfile:1.7\n"+dockerfile), 0600); e != nil {
		return "", e
	}
	stageHash, e := nativeV2TreeSHA(l.ctx, tmp)
	if e != nil {
		return "", e
	}
	buildKey := labDigest([]byte(source + "\x00" + stageHash + "\x00" + l.arch + "\x00" + l.release + "\x00" + l.owner))
	tag := "nelvi-native-lab:" + l.arch + "-" + buildKey
	inspect := func(ctx context.Context, run func(context.Context, ...string) (string, error), target string) (string, error) {
		raw, e := run(ctx, "image", "inspect", tag)
		if e != nil {
			return "", e
		}
		p := NativeV2Candidate{Component: "native-runtime-system", SourceSHA256: source}
		id, e := parseNativeV2Candidate(raw, target, l.arch, p)
		im, ie := labDecodeOne[labImage](raw)
		if e != nil || ie != nil || !l.labelsOK(im.Config.Labels) || im.Config.Labels[labBuildLabel] != buildKey || im.Config.Labels["org.nelvi.native.execution-engine"] != services.NativeExecutionEngine {
			return "", errors.New("lab build identity invalid")
		}
		return id, nil
	}
	if e = l.check(); e != nil {
		return "", e
	}
	if _, e = inspect(l.ctx, l.cli.Run, l.release); e != nil {
		// Both the canonical base and the Lab-only peer layer are compiled
		// in the same instance engine; no host Go compiler or image transfer.
		_, _, e = ensureCanonicalNativeImage(l.ctx, l.cli, l.daemon, l.release, l.arch, NativeV2Candidate{Component: "native-runtime-system", SourceSHA256: source}, "", archive, l.dir, nil)
		if e != nil {
			return "", e
		}
		if e = l.check(); e != nil {
			return "", e
		}
		f, e := nativeContextArchive(l.ctx, tmp)
		if e != nil {
			return "", e
		}
		defer f.Close()
		args := []string{"--progress=plain", "--platform", "linux/" + l.arch, "--tag", tag, "--label", labBuildLabel + "=" + buildKey, "--secret", "id=nelvi_build_authorization,env=NELVI_BUILD_AUTHORIZATION"}
		args = append(args, l.labelArgs()...)
		args = append(args, "-")
		if e = buildNativeInner(l.ctx, l.cli, l.daemon, "NATIVE_LAB_PEER", l.dir, f, args...); e != nil {
			return "", e
		}
	}
	if e = l.check(); e != nil {
		return "", e
	}
	id, e := inspect(l.ctx, l.cli.Run, l.release)
	if e != nil {
		return "", e
	}
	if e = l.check(); e != nil {
		return "", e
	}

	return id, nil
}
func (l *nativeLab) removeContainer(c labContainer) error {
	if c.ID == "" {
		return nil
	}
	cur, _, e := l.container(true)
	if e != nil || cur.ID != c.ID {
		return errors.New("lab container changed")
	}
	if cur.State.Running {
		if _, e = l.run("stop", "--time", "25", c.ID); e != nil {
			return e
		}
	}
	cur, _, e = l.container(true)
	if e != nil || cur.ID != c.ID || cur.State.Running {
		return errors.New("lab stop unverified")
	}
	_, e = l.run("rm", c.ID)
	return e
}
func (l *nativeLab) setup() error {
	c, im, e := l.container(true)
	if e != nil {
		return e
	}
	id, e := l.build()
	if e != nil {
		return e
	}
	guardErr := l.guardAvailable()
	online := guardErr == nil
	if online {
		if e = l.setupGuard(); e != nil {
			return e
		}
	}
	if !online {
		fmt.Fprintf(os.Stderr, "NATIVE_LAB_EGRESS_OFFLINE: %v\n", guardErr)
	}
	if c.ID != "" && (im.ID != id || c.gatewayEnabled != online) {
		if e = l.removeContainer(c); e != nil {
			return e
		}
		c = labContainer{}
	}
	if online {
		if e = l.setupGateway(c); e != nil {
			return e
		}
	} else {
		g, _, err := l.gatewayContainer()
		if err != nil {
			return err
		}
		if e = l.removeGateway(g, nil); e != nil {
			return e
		}
		if e = l.stopGuard(); e != nil {
			return e
		}
	}
	if c.ID == "" {
		for _, v := range [][2]string{{l.data, "native-runtime-system"}, {l.control, "native-runtime-control"}} {
			if e = l.volume(v[0], v[1], true, nil); e != nil {
				return e
			}
		}
		im, e = l.image(id)
		if e != nil {
			return e
		}
		var gateway []string
		if online {
			gateway = []string{l.gatewayVolume()}
		}
		args := services.NativeRuntimeCandidateArgs(l.owner, l.name, l.data, im.Config.Labels["org.nelvi.native.p2-source"], id, l.control, gateway...)
		for i := range args {
			if args[i] == "org.nelvi.component=native-runtime-system" {
				args[i] = "org.nelvi.component=" + labRuntimeRole
			}
		}
		args = append(args[:len(args)-1], l.labelArgs()...)
		if online {
			args = append(args, "--label", labEgressLabel+"=true")
		}
		args = append(args, id)
		got, e := l.run(args...)
		if e != nil || !labHash.MatchString(got) {
			return errors.New("lab create failed")
		}
		c, _, e = l.container()
		if e != nil || c.ID != got || c.State.Running {
			return errors.New("lab create verification failed")
		}
	}
	if !c.State.Running {
		if _, e = l.run("start", c.ID); e != nil {
			return e
		}
	}
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		now, _, e := l.container()
		if e != nil || now.ID != c.ID {
			return errors.New("lab readiness identity changed")
		}
		if now.State.Health.Status == "healthy" && now.State.Running {
			fmt.Printf("NATIVE_LAB_READY %s image=%s\n", l.name, id)
			return nil
		}
		if !now.State.Running {
			break
		}
		select {
		case <-l.ctx.Done():
			return l.ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return errors.New("lab readiness failed; run logs (test data retained)")
}
func (l *nativeLab) peerCmd(c labContainer, args ...string) (*exec.Cmd, error) {
	if !labHash.MatchString(c.ID) {
		return nil, errors.New("invalid lab container")
	}
	if e := l.check(); e != nil {
		return nil, e
	}
	a := []string{"exec", "-i", l.outer, "docker", "exec", "-i", c.ID, labPeer}
	return exec.CommandContext(l.ctx, "docker", append(a, args...)...), nil
}
func (l *nativeLab) peer(c labContainer, input io.Reader, args ...string) ([]byte, error) {
	cmd, e := l.peerCmd(c, args...)
	if e != nil {
		return nil, e
	}
	cmd.Stdin = input
	var out bytes.Buffer
	cmd.Stdout = &labBoundWriter{w: &out, max: 1 << 20}
	cmd.Stderr = os.Stderr
	e = cmd.Run()
	if e != nil {
		return nil, fmt.Errorf("lab manager operation failed: %w: %q", e, out.String())
	}
	return out.Bytes(), nil
}

type labBoundWriter struct {
	w   io.Writer
	max int
}

func (w *labBoundWriter) Write(p []byte) (int, error) {
	if len(p) > w.max {
		return 0, errors.New("lab output bound exceeded")
	}
	n, e := w.w.Write(p)
	w.max -= n
	return n, e
}
func (l *nativeLab) post(c labContainer, path string, in, out any) error {
	b, e := json.Marshal(in)
	if e != nil {
		return e
	}
	raw, e := l.peer(c, bytes.NewReader(b), "post", path, "application/json")
	if e != nil {
		return e
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	fmt.Println(string(raw))
	return nil
}
func (l *nativeLab) logs() error {
	c, _, e := l.container()
	if e != nil {
		return e
	}
	if c.ID == "" {
		return errors.New("lab not created")
	}
	log, e := l.run("logs", "--tail", "200", c.ID)
	if e != nil {
		return e
	}
	fmt.Println(log)
	if c.State.Running {
		cmd, e := l.peerCmd(c, "diagnostics")
		if e != nil {
			return e
		}
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		return cmd.Run()
	}
	return nil
}
func (l *nativeLab) reset() error {
	c, _, e := l.container(true)
	if e != nil {
		return e
	}
	if e = l.removeContainer(c); e != nil {
		return e
	}
	g, _, e := l.gatewayContainer()
	if e != nil {
		return e
	}
	if e = l.removeGateway(g, nil); e != nil {
		return e
	}
	if e = l.stopGuard(); e != nil {
		return e
	}
	// An interrupted quota-bearing stage must be recovered by the manager
	// before Docker deletes the directory. Otherwise the filesystem-wide
	// project ID could retain a stale hard limit after its inode is freed.
	list, e := l.run("volume", "ls", "--filter", "name="+l.data, "--format", "{{.Name}}")
	if e != nil {
		return e
	}
	if slices.Contains(strings.Fields(list), l.data) {
		if e = l.volume(l.data, "native-runtime-system", false, nil); e != nil {
			return e
		}
		raw, e := l.run("volume", "inspect", l.data)
		if e != nil {
			return e
		}
		raw, e = l.policyEvidence(raw, labRuntimeRole+"-data", "native-runtime-system", true)
		if e != nil {
			return e
		}
		v, e := nativeV2StageVolumeProof(raw, l.owner, l.data, "native-runtime-system")
		if e != nil || !l.labelsOK(v.Labels) {
			return errors.New("lab volume ownership mismatch")
		}
		_, e = l.cli.RunHost(l.ctx, "exec", l.outer, "sh", "-ec", `p=$1/cache/apk-staging
test ! -L "$p"
if test -e "$p"; then
  test -d "$p" && test "$(readlink -f "$p")" = "$p"
  found=$(find "$p" -mindepth 2 -maxdepth 2 \( -name .workspace-quota.json -o -name .workspace-loop.json \) -print)
  test -z "$found"
fi`, "sh", v.Mountpoint)
		if e != nil {
			return errors.New("lab reset refused: unresolved installation workspace intent; rebuild to recover first")
		}
		if e = l.check(); e != nil {
			return e
		}
	}
	for _, v := range [][2]string{{l.control, "native-runtime-control"}, {l.data, "native-runtime-system"}, {l.gatewayVolume(), "native-gateway-control"}} {
		list, e := l.run("volume", "ls", "--filter", "name="+v[0], "--format", "{{.Name}}")
		if e != nil {
			return e
		}
		if !slices.Contains(strings.Fields(list), v[0]) {
			continue
		}
		if e = l.volume(v[0], v[1], false, nil); e != nil {
			return e
		}
		if _, e = l.run("volume", "rm", v[0]); e != nil {
			return e
		}
	}
	// An explicit reset is the destructive lab-only operation. Rebuild retains
	// verified inputs; reset also clears the bounded private blob cache.
	for _, name := range []string{"firefox-snapshot.json", "firefox-resolve.json", "firefox-download.json", "firefox-install.json", "firefox-session.json"} {
		if e = os.Remove(filepath.Join(l.dir, name)); e != nil && !os.IsNotExist(e) {
			return e
		}
	}
	dir, e := l.blobDir()
	if e != nil {
		return e
	}
	entries, e := os.ReadDir(dir)
	if e != nil {
		return e
	}
	for _, entry := range entries {
		st, e := entry.Info()
		if e != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || (!labHash.MatchString(entry.Name()) && !strings.HasPrefix(entry.Name(), ".download-")) {
			return errors.New("unexpected lab cache entry")
		}
	}
	for _, entry := range entries {
		if e = os.Remove(filepath.Join(dir, entry.Name())); e != nil {
			return e
		}
	}
	fmt.Println("NATIVE_LAB_RESET (Docker build-layer cache retained)")
	return nil
}
func (l *nativeLab) engineTest() error {
	_, im, e := l.require()
	if e != nil {
		return e
	}
	return services.ProbeNativeDirect(l.ctx, l.cli, l.daemon, im.ID, im.Config.Labels["org.nelvi.native.p2-source"])
}
func labFirefoxStopTarget(arg string) bool {
	return arg == "firefox" || arg == "firefox-ngs"
}

func RunNativeLab(ctx context.Context, args []string) error {
	if len(args) < 3 || len(args) > 4 {
		return errors.New("usage: native-lab.sh INSTANCE OPERATION [firefox|phase|session]")
	}
	l, e := openNativeLab(ctx, args[0], args[1])
	if e != nil {
		return e
	}
	op := args[2]
	arg := ""
	if len(args) == 4 {
		arg = args[3]
	}
	// All mutations from the CLI or browser are serialized per local lab. A
	// stream is read-only at the orchestration layer and must not hold the lock.
	if op != "stream" && op != "stream-ngs" && op != "stream-nms" && op != "current" {
		path := filepath.Join(l.dir, "lock")
		f, e := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
		if e != nil {
			return e
		}
		defer f.Close()
		if e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
			return errors.New("lab operation already running")
		}
		defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	}
	switch op {
	case "setup", "rebuild":
		if arg == "" {
			return l.setup()
		}
	case "reset":
		if arg == "" {
			return l.reset()
		}
	case "logs":
		if arg == "" {
			return l.logs()
		}
	case "current":
		if arg == "" {
			return l.currentFirefoxStatus()
		}
	case "resize":
		return l.resizeFirefox(arg)
	case "status":
		if arg == "" {
			c, im, e := l.container()
			if e != nil {
				return e
			}
			if c.ID == "" {
				fmt.Println("NATIVE_LAB_ABSENT")
				return nil
			}
			fmt.Printf("NATIVE_LAB_STATUS %s %s image=%s\n", c.State.Status, c.State.Health.Status, im.ID)
			if c.State.Running {
				if err := l.post(c, labSessions+"/inventory", struct{}{}, nil); err != nil {
					return err
				}
				if id, ready, err := l.currentFirefox(c); err == nil && ready {
					l.reportGateway(c, id)
				}
				return nil
			}
			return nil
		}
	case "install":
		if arg == "firefox" {
			return l.installFirefox("install")
		}
	case "start":
		if arg == "firefox-ngs" {
			return l.startFirefoxProtocol("nelvi-ngs-v1")
		}
		if arg == "firefox" {
			return l.startFirefox()
		}
	case "stop":
		if labFirefoxStopTarget(arg) {
			return l.stopFirefox()
		}
	case "stream", "stream-ngs", "stream-nms":
		if labSession.MatchString(arg) {
			c, _, e := l.require()
			if e != nil {
				return e
			}
			id, ready, e := l.currentFirefox(c)
			if e != nil {
				return e
			}
			if !ready || id.SessionID != arg {
				return errors.New("lab stream identity mismatch")
			}
			obs, e := l.observe(c, id)
			if e != nil {
				return e
			}
			if (op == "stream-ngs" || op == "stream-nms") != (obs.Status.GraphicsProtocol == "nelvi-ngs-v1") {
				return errors.New("lab stream protocol mismatch")
			}
			cmd, e := l.peerCmd(c, op, labSessions+"/"+arg+"/stream")
			if e != nil {
				return e
			}
			cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
			return cmd.Run()
		}
	case "test":
		switch arg {
		case "engine":
			if e = l.engineTest(); e != nil {
				return e
			}
			fmt.Println("NATIVE_LAB_ENGINE_PASS")
			return nil
		case "apk-index", "apk-resolve", "apk-install":
			return l.installFirefox(arg)
		case "graphics", "limits":
			return l.testFirefox(arg)
		case "recovery":
			return l.testRecovery()
		case "all":
			if e = l.engineTest(); e != nil {
				return e
			}
			if e = l.installFirefox("install"); e != nil {
				return e
			}
			if e = l.startFirefox(); e != nil {
				return e
			}
			if e = l.testFirefox("graphics"); e != nil {
				return e
			}
			return l.testFirefox("limits")
		}
	}
	return errors.New("unknown lab operation or argument")
}
