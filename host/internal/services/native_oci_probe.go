package services

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const NativeExecutionEngine = "nelvi-direct-v1"
const probeMode = "apk-oci-self-test"
const probePass = "P4_APK_OCI_SELF_TEST_PASS"
const directProbeMode = "native-direct-self-test"
const directProbePass = "NATIVE_DIRECT_SELF_TEST_PASS"

func probeNativeOCI(ctx context.Context, run func(context.Context, ...string) (string, error), daemon, image, source, engineVersion string) (result error) {
	return probeNativeExecution(ctx, run, daemon, image, source, engineVersion, probeMode)
}

// ProbeNativeDirect is the mandatory production activation gate. Both probes
// use the identical direct engine and exact production container policy.
func ProbeNativeDirect(ctx context.Context, cli engine.Client, daemon, image, source string) error {
	cli.Timeout = 2 * time.Minute
	if err := probeNativeExecution(ctx, cli.Run, daemon, image, source, NativeExecutionEngine, directProbeMode); err != nil {
		return err
	}
	return probeNativeOCI(ctx, cli.Run, daemon, image, source, NativeExecutionEngine)
}

// Use the same execution probes and policy with the immutable target release
// mounted directly. Probing must not change the live instance's release pointer.
func ProbeNativeDirectRelease(ctx context.Context, cli engine.Client, daemon, image, source, release string) error {
	if !hostpath.ProductReleasePattern.MatchString(strings.TrimSuffix(release, "-dev")) {
		return errors.New("NATIVE_OCI_PROBE_RELEASE_INVALID")
	}
	cli.Timeout = 2 * time.Minute
	if err := probeNativeExecution(ctx, cli.Run, daemon, image, source, NativeExecutionEngine, directProbeMode, release); err != nil {
		return err
	}
	return probeNativeExecution(ctx, cli.Run, daemon, image, source, NativeExecutionEngine, probeMode, release)
}

func probeNativeExecution(ctx context.Context, run func(context.Context, ...string) (string, error), daemon, image, source, engineVersion, mode string, release ...string) (result error) {
	if mode != probeMode && (mode != directProbeMode || engineVersion != NativeExecutionEngine) {
		return errors.New("NATIVE_OCI_PROBE_MODE_INVALID")
	}
	if daemon == "" || !fullNativeImage.MatchString(image) || !fullNativeImage.MatchString("sha256:"+source) || engineVersion != NativeExecutionEngine {
		return errors.New("NATIVE_OCI_PROBE_ARGUMENTS_INVALID")
	}
	checkDaemon := func(c context.Context) error {
		got, e := run(c, "info", "--format", "{{.ID}}")
		if e != nil || got != daemon {
			return errors.New("NATIVE_OCI_PROBE_DAEMON_CHANGED")
		}
		return nil
	}
	if e := checkDaemon(ctx); e != nil {
		return e
	}
	var images []struct {
		ID     string `json:"Id"`
		Config struct {
			Labels          map[string]string
			Env             []string
			Entrypoint, Cmd []string
		}
	}
	raw, e := run(ctx, "image", "inspect", image)
	if e != nil || json.Unmarshal([]byte(raw), &images) != nil || len(images) != 1 {
		return errors.New("NATIVE_OCI_PROBE_IMAGE_INVALID")
	}
	im := images[0]
	var artifactMounts []engine.Mount
	artifactLabel := ""
	if len(release) == 1 {
		artifactLabel = "v1"
		artifactMounts = nativeRuntimeArtifactMounts("", release[0])
	}
	if im.Config.Labels["org.nelvi.artifact-reference"] != artifactLabel {
		return errors.New("NATIVE_OCI_PROBE_IMAGE_INVALID")
	}
	if im.ID != image || im.Config.Labels["org.nelvi.native.execution-engine"] != engineVersion || im.Config.Labels["org.nelvi.native.p2-source"] != source || im.Config.Labels["org.nelvi.component"] != nativeComponent || im.Config.Labels["org.nelvi.native.runtime-contract"] != nativeContract || len(im.Config.Cmd) != 0 || !slices.Equal(im.Config.Entrypoint, []string{"/bin/bash", "/usr/local/bin/nelvi-native-system-start"}) {
		return errors.New("NATIVE_OCI_PROBE_IMAGE_INVALID")
	}
	var nonce [12]byte
	if _, e = rand.Read(nonce[:]); e != nil {
		return e
	}
	owner := fmt.Sprintf("oci-probe-%x", nonce)
	name := "nelvi-" + owner
	volume := name
	labels := nativeLabels(owner)
	volArgs := []string{"volume", "create", "--driver", "local", "--name", volume}
	for _, k := range []string{"org.nelvi.instance", "org.nelvi.managed", "org.nelvi.component", "org.nelvi.native.runtime-contract"} {
		volArgs = append(volArgs, "--label", k+"="+labels[k])
	}
	volArgs = append(volArgs, "--label", "org.nelvi.native.oci-probe="+owner)
	verifyVolume := func(c context.Context) error {
		raw, e := run(c, "volume", "inspect", volume)
		var rows []nativeVolume
		if e != nil || json.Unmarshal([]byte(raw), &rows) != nil || len(rows) != 1 || verifyNativeVolume(rows[0], volume, owner) != nil || rows[0].Labels["org.nelvi.native.oci-probe"] != owner {
			return errors.New("NATIVE_OCI_PROBE_VOLUME_INVALID")
		}
		return nil
	}
	if e = checkDaemon(ctx); e != nil {
		return e
	}
	got, e := run(ctx, volArgs...)
	if e != nil || got != volume {
		return errors.New("NATIVE_OCI_PROBE_VOLUME_CREATE_FAILED")
	}
	if e = verifyVolume(ctx); e != nil {
		return e
	}
	var container string
	storageReleased := true // no APK worker could have started yet
	inspect := func(c context.Context) (nativeInspect, error) {
		var rows []nativeInspect
		raw, e := run(c, "inspect", container)
		if e != nil || json.Unmarshal([]byte(raw), &rows) != nil || len(rows) != 1 {
			return nativeInspect{}, errors.New("NATIVE_OCI_PROBE_CONTAINER_INSPECT_FAILED")
		}
		v := rows[0]
		if v.ID != container || v.Image != image || !slices.Equal(v.Config.Cmd, []string{mode}) || !slices.Equal(v.Config.Env, im.Config.Env) || v.Config.Labels["org.nelvi.native.oci-probe"] != owner {
			return nativeInspect{}, errors.New("NATIVE_OCI_PROBE_CONTAINER_IDENTITY_INVALID")
		}
		// The only departure from the production storage-candidate contract is
		// the fixed probe command and synthetic owner. Reuse its policy verifier.
		v.Config.Cmd = nil
		h := v.HostConfig
		if verifyNativeContainerArtifactPolicy(v, owner, name, volume, source, false, artifactMounts) != nil || h.RestartPolicy.Name != "no" || h.AutoRemove || h.PublishAllPorts || h.CgroupParent != "" || h.UTSMode != "" || len(h.GroupAdd)+len(h.VolumesFrom)+len(h.Links)+len(h.ExtraHosts) != 0 {
			return nativeInspect{}, errors.New("NATIVE_OCI_PROBE_POLICY_INVALID")
		}
		return v, nil
	}
	defer func() {
		clean, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		cleanup := func() error {
			if e := checkDaemon(clean); e != nil {
				return e
			}
			if container != "" {
				v, e := inspect(clean)
				if e != nil {
					return e
				}
				if v.State.Running {
					if _, e = run(clean, "stop", "--time", "15", container); e != nil {
						return e
					}
					v, e = inspect(clean)
					if e != nil {
						return e
					}
				}
				if v.State.Running || (v.State.Status != "created" && v.State.Status != "exited") {
					return errors.New("NATIVE_OCI_PROBE_CLEANUP_UNVERIFIED")
				}
				if !storageReleased {
					return errors.New("P4_WORKSPACE_RECOVERY_REQUIRED: probe container and volume retained")
				}
				if e := checkDaemon(clean); e != nil {
					return e
				}
				if _, e = run(clean, "rm", container); e != nil {
					return e
				}
			}
			if e := verifyVolume(clean); e != nil {
				return e
			}
			if e := checkDaemon(clean); e != nil {
				return e
			}
			if _, e := run(clean, "volume", "rm", volume); e != nil {
				return e
			}
			return checkDaemon(clean)
		}
		if e := cleanup(); e != nil {
			result = errors.Join(result, fmt.Errorf("NATIVE_OCI_PROBE_CLEANUP_FAILED: %w", e))
		}
	}()
	if e = checkDaemon(ctx); e != nil {
		return e
	}
	args := NativeRuntimeCandidateArgs(owner, name, volume, source, image, "")
	args = nativeRuntimeAddArtifactArgs(args, artifactMounts)
	args = append(args[:len(args)-1], "--label", "org.nelvi.native.oci-probe="+owner, image, mode)
	got, e = run(ctx, args...)
	if e != nil || !fullNativeID.MatchString(got) {
		return errors.New("NATIVE_OCI_PROBE_CREATE_FAILED")
	}
	container = got
	v, e := inspect(ctx)
	if e != nil {
		return e
	}
	if v.State.Running || v.State.Status != "created" {
		return errors.New("NATIVE_OCI_PROBE_NOT_FRESH")
	}
	if e = checkDaemon(ctx); e != nil {
		return e
	}
	if mode == probeMode {
		storageReleased = false
	}
	if _, e = run(ctx, "start", container); e != nil {
		return errors.New("NATIVE_OCI_PROBE_START_FAILED")
	}
	exit, e := run(ctx, "wait", container)
	if e != nil {
		return errors.New("NATIVE_OCI_PROBE_WAIT_FAILED")
	}
	v, e = inspect(ctx)
	if e != nil {
		return e
	}
	if v.State.Running || v.State.Status != "exited" || v.State.Restarting || v.State.OOMKilled || (exit == "0" && v.State.ExitCode != 0) {
		return errors.New("NATIVE_OCI_PROBE_EXIT_UNVERIFIED")
	}
	log, e := run(ctx, "logs", container)
	if e != nil {
		return errors.New("NATIVE_OCI_PROBE_LOG_UNAVAILABLE")
	}
	if mode == probeMode {
		releases := 0
		for _, line := range strings.Split(log, "\n") {
			if strings.TrimSpace(line) == "P4_APK_DISK_WORKSPACE_RELEASED" {
				releases++
			}
		}
		storageReleased = releases == 1
		if !storageReleased {
			return errors.New("P4_WORKSPACE_RECOVERY_REQUIRED: probe release not verified")
		}
	}
	if e = verifyNativeProbeResult(mode, exit, log); e != nil {
		return e
	}
	return checkDaemon(ctx)
}

var probeFailureCode = regexp.MustCompile(`\b(?:P[0-9]+|NATIVE_DIRECT)_[A-Z0-9_]{2,100}\b`)

func verifyOCIProbeResult(exit, output string) error {
	return verifyNativeProbeResult(probeMode, exit, output)
}

func verifyNativeProbeResult(mode, exit, output string) error {
	pass, fail := probePass, "P4_APK_OCI_SELF_TEST_FAILED:"
	if mode == directProbeMode {
		pass, fail = directProbePass, "NATIVE_DIRECT_SELF_TEST_FAILED:"
	} else if mode != probeMode {
		return errors.New("NATIVE_OCI_PROBE_MODE_INVALID")
	}
	passed := 0
	failed := false
	var codes []string
	for _, line := range strings.Split(output, "\n") {
		if strings.TrimSpace(line) == pass {
			passed++
		}
		if strings.Contains(line, fail) {
			failed = true
			_, detail, _ := strings.Cut(line, fail)
			codes = append(codes, probeFailureCode.FindAllString(detail, 16)...)
		}
	}
	if exit != "0" || passed != 1 || failed {
		return fmt.Errorf("NATIVE_OCI_PROBE_FAILED: %s", strings.Join(codes, ","))
	}
	return nil
}
