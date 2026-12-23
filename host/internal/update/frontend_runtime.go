package update

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"

	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/instances"
)

const frontendRuntimeV1 = "nelvi-frontend-host-runtime:nginx-1.27-v1"

func validFrontendTag(tag string) bool {
	return tag == frontendRuntimeV1 || instances.SupportedFrontendRuntime(tag)
}

func (j DurableJournal) frontendReplacementPending() bool {
	m, ok := j.ServiceRuntimeMigrations["nelvi-frontend"]
	return ok && m.ContainerID == "" && j.PendingStep == FilesActivated && !phaseAtLeast(j.Phase, FilesActivated)
}

// A v3 launcher is immutable; check the actual nginx inputs, not merely the tag.
func VerifyFrontendLauncherFiles(ctx context.Context, cli engine.Client, id, root string) error {
	for _, item := range []struct {
		source, destination string
		template            bool
	}{
		{"nginx.conf", "/etc/nginx/templates/default.conf.template", true},
		{"security-headers.conf", "/etc/nginx/nelvi/security-headers.conf", false},
	} {
		raw, err := hostpath.SafeFile(filepath.Join(root, "docker/frontend", item.source))
		if err != nil {
			return err
		}
		want := string(raw)
		if item.template {
			want = strings.ReplaceAll(want, "/etc/nginx/nelvi/nexa-location.conf", "/nelvi/instance/runtime/nexa-location.conf")
		}
		// Read only immutable image files, with no network or instance mounts.
		got, err := cli.Run(ctx, "run", "--rm", "--network", "none", "--read-only", "--entrypoint", "cat", id, item.destination)
		if err != nil || strings.TrimSpace(got) != strings.TrimSpace(want) {
			return errors.New("FRONTEND_RUNTIME_TEMPLATE_MISMATCH")
		}
	}
	return nil
}

func FrontendRuntimeImage(ctx context.Context, cli engine.Client, arch string) (string, error) {
	return runtimeLauncherImage(ctx, cli, arch, instances.FrontendRuntimeV3, false, "")
}

// VerifyFrontendRelease verifies the actual mounted release and HTTP identity,
// rather than trusting a container's running state or tag alone.
func VerifyFrontendRelease(ctx context.Context, cli engine.Client, containerID, target string, meta Manifest) error {
	if meta.artifactRef() != target {
		return errors.New("FRONTEND_RELEASE_MANIFEST_MISMATCH")
	}
	active, err := cli.Run(ctx, "exec", containerID, "cat", "/nelvi/instance/runtime/active-release")
	if err != nil || active != target {
		return errors.New("FRONTEND_ACTIVE_RELEASE_MISMATCH")
	}
	link, err := cli.Run(ctx, "exec", containerID, "readlink", "/nelvi/instance/runtime/live-frontend")
	if err != nil || link != "/nelvi/releases/"+target+"/frontend" {
		return errors.New("FRONTEND_RELEASE_LINK_MISMATCH")
	}
	out, err := cli.Run(ctx, "exec", containerID, "wget", "-q", "-O", "-", "http://127.0.0.1:8080/nelvi-frontend-version.json")
	if err != nil {
		return err
	}
	return meta.VerifyServedBuild([]byte(out))
}

func (x LiveUpdate) planFrontendIngress(ctx context.Context, j *DurableJournal, s engine.Snapshot, meta Manifest, proof serviceLaunchProof) error {
	if j.ReleaseManifestSHA256 == "" || proof.FrontendRuntimeImage != instances.FrontendRuntimeV3 || !dockerImageDigest.MatchString(proof.FrontendRuntimeImageID) {
		return errors.New("FRONTEND_RUNTIME_LAUNCH_IDENTITY_INVALID")
	}
	root := j.deploymentRoot(x.Registry.Home)
	cfg, err := hostpath.SafeFile(filepath.Join(root, "docker/frontend/nginx.conf"))
	if err != nil {
		return err
	}
	if !strings.Contains(string(cfg), "X-Nelvi-File-Ingress") {
		return errors.New("FRONTEND_RUNTIME_DOWNGRADE_UNSUPPORTED")
	}
	if x.Docker.InnerContainer != "nelvi-dind-"+j.InstanceID || s.DaemonID != j.EngineID {
		return errors.New("FRONTEND_RUNTIME_ENGINE_MISMATCH")
	}
	front, err := service(s, "nelvi-frontend")
	if err != nil {
		return err
	}
	original := proof.FrontendRuntimeImage
	if front.Image != original || proof.FrontendRuntimeImageID != front.ImageID {
		return errors.New("FRONTEND_RUNTIME_ORIGINAL_CHANGED")
	}
	if err = verifyReplacementRuntimeMounts(*j, front); err != nil {
		return err
	}
	id, err := prepareRuntimeLauncher(ctx, x, *j, meta, "nelvi-frontend", front.ImageID)
	if err != nil {
		return err
	}
	if err = VerifyFrontendLauncherFiles(ctx, x.Docker, id, root); err != nil {
		return err
	}
	if front.ImageID != id {
		return errors.New("FRONTEND_RUNTIME_IMMUTABLE_IMAGE_CHANGED")
	}
	base, err := x.Registry.Dir(j.InstanceID)
	if err != nil {
		return err
	}
	digest, err := deploymentFileIngressDigest(base)
	if err != nil {
		return err
	}
	if j.ConfigurationCutover != nil {
		raw, e := j.targetEnvironment(x.Registry)
		if e != nil {
			return e
		}
		values, e := deploymentIngressValues(string(raw))
		if e != nil {
			return e
		}
		digest = fileIngressDigest(values)
	}
	j.FileServiceConfigSHA256 = digest
	j.FrontendRuntimeImageID, j.FrontendOriginalTag = id, original
	return nil
}

var fileIngressFields = []string{"NELVI_INGRESS_PROXY_SECRET", "NELVI_EDITION", "NELVI_WORKSPACE_ADMIN_ADDR", "NELVI_PRIMARY_ORGANIZATION_NAME"}

func deploymentFileIngressDigest(base string) (string, error) {
	raw, err := hostpath.SafeFile(filepath.Join(base, "config", "deployment.env"))
	if err != nil {
		return "", err
	}
	values, err := deploymentIngressValues(string(raw))
	if err != nil {
		return "", err
	}
	return fileIngressDigest(values), nil
}

func deploymentIngressValues(raw string) (map[string]string, error) {
	values := map[string]string{}
	for _, line := range strings.Split(raw, "\n") {
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		for _, wanted := range fileIngressFields {
			if key == wanted {
				if _, exists := values[key]; exists {
					return nil, errors.New("DUPLICATE_FILE_INGRESS_CONFIGURATION")
				}
				if len(val) >= 2 && val[0] == '\'' && val[len(val)-1] == '\'' {
					val = val[1 : len(val)-1]
				}
				values[key] = val
			}
		}
	}
	if values["NELVI_INGRESS_PROXY_SECRET"] == "" || values["NELVI_PRIMARY_ORGANIZATION_NAME"] == "" {
		return nil, errors.New("FILE_INGRESS_CONFIGURATION_MISSING")
	}
	for _, key := range fileIngressFields {
		if _, ok := values[key]; !ok {
			values[key] = ""
		}
	}
	return values, nil
}

func fileIngressDigest(values map[string]string) string {
	// Digest the effective selected values; never emit the ingress secret.
	ordered := make([]string, 0, len(fileIngressFields))
	for _, key := range fileIngressFields {
		ordered = append(ordered, values[key])
	}
	raw, _ := json.Marshal(ordered)
	return hashBytes(raw)
}

func fileIngressConfigDigest(ctx context.Context, cli engine.Client, id string) (string, error) {
	row, err := cli.Inspect(ctx, id)
	if err != nil || row.ID != id {
		return "", errors.New("FILE_INGRESS_CONTAINER_UNVERIFIED")
	}
	values := map[string]string{}
	for _, entry := range row.Config.Env {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		for _, wanted := range fileIngressFields {
			if key == wanted {
				if _, exists := values[key]; exists {
					return "", errors.New("DUPLICATE_FILE_INGRESS_CONTAINER_CONFIGURATION")
				}
				values[key] = value
			}
		}
	}
	// Distinguish missing ingress configuration from a correct empty default.
	if values["NELVI_INGRESS_PROXY_SECRET"] == "" {
		return "", nil
	}
	return fileIngressDigest(values), nil
}

func verifyPinnedFileServiceConfig(ctx context.Context, cli engine.Client, j DurableJournal, s engine.Snapshot) error {
	if j.FileServiceConfigSHA256 == "" {
		return nil
	}
	m, planned := j.ServiceRuntimeMigrations["nelvi-file-service"]
	if planned && m.ContainerID == "" && !phaseAtLeast(j.Phase, FilesActivated) {
		return nil
	}
	c, err := service(s, "nelvi-file-service")
	if err != nil {
		return err
	}
	digest, err := fileIngressConfigDigest(ctx, cli, c.ID)
	if err != nil || digest != j.FileServiceConfigSHA256 {
		return errors.New("FILE_SERVICE_CONFIG_MISMATCH")
	}
	return nil
}

// VerifyFileIngressConfiguration is shared by install and already-current
// recovery. The journal path uses the same effective configuration digest.
func VerifyFileIngressConfiguration(ctx context.Context, reg instances.Registry, cli engine.Client, s engine.Snapshot) error {
	base, err := reg.Dir(s.Instance)
	if err != nil {
		return err
	}
	digest, err := deploymentFileIngressDigest(base)
	if err != nil {
		return err
	}
	return verifyPinnedFileServiceConfig(ctx, cli, DurableJournal{FileServiceConfigSHA256: digest}, s)
}

// Only the one nonsecret launcher selection is changed. All existing
// deployment credentials, ports and values are retained byte-for-byte.
func persistFrontendRuntimeConfig(base string, j DurableJournal) error {
	path := filepath.Join(base, "config", "deployment.env")
	raw, err := hostpath.SafeFile(path)
	if err != nil {
		return err
	}
	values, err := deploymentIngressValues(string(raw))
	if err != nil || fileIngressDigest(values) != j.FileServiceConfigSHA256 {
		return errors.New("FILE_INGRESS_CONFIGURATION_CHANGED")
	}
	const prefix = "NELVI_FRONTEND_RUNTIME_IMAGE="
	lines := strings.Split(string(raw), "\n")
	seen := false
	for i, line := range lines {
		if strings.HasPrefix(line, prefix) {
			old := strings.TrimPrefix(line, prefix)
			if seen || old != instances.FrontendRuntimeV3 || j.FrontendOriginalTag != instances.FrontendRuntimeV3 {
				return errors.New("FRONTEND_RUNTIME_CONFIGURATION_CHANGED")
			}
			seen = true
			lines[i] = prefix + instances.FrontendRuntimeV3
		}
	}
	if !seen {
		return errors.New("FRONTEND_RUNTIME_CONFIGURATION_MISSING")
	}
	out := strings.Join(lines, "\n")
	if out == string(raw) {
		return nil
	}
	return atomicRuntimeFile(path, []byte(out), 0600)
}
