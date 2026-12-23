package update

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/instances"
)

const serviceRuntimeTag = "nelvi-managed-service-runtime:bookworm-v1"
const serviceRuntimeTagV2 = "nelvi-managed-service-runtime:bookworm-v2"
const coreRuntimeTagV1 = "nelvi-core-host-runtime:bookworm-v1"
const coreRuntimeTagV2 = "nelvi-core-host-runtime:bookworm-v2"
const runtimeLauncherV2 = "artifact-reference/v1"
const ControllerRuntimeTag = "nelvi-service-controller-runtime:docker28-v1"

func serviceTag(launcher string) string {
	if launcher == runtimeLauncherV2 {
		return serviceRuntimeTagV2
	}
	return serviceRuntimeTag
}
func coreTag(launcher string) string {
	if launcher == runtimeLauncherV2 {
		return coreRuntimeTagV2
	}
	return coreRuntimeTagV1
}
func releaseRuntimeLauncher(root string) (string, error) {
	raw, err := hostpath.SafeFile(filepath.Join(root, "compose.host-runtime.yml"))
	if err != nil {
		return "", err
	}
	text := string(raw)
	coreV2 := strings.Contains(text, "image: "+coreRuntimeTagV2+"\n")
	servicesV2 := strings.Count(text, "image: "+serviceRuntimeTagV2+"\n")
	if coreV2 && servicesV2 == len(managedRuntimeServices) && !strings.Contains(text, "image: "+coreRuntimeTagV1+"\n") && !strings.Contains(text, "image: "+serviceRuntimeTag+"\n") {
		return runtimeLauncherV2, nil
	}
	if coreV2 || servicesV2 != 0 {
		return "", errors.New("MIXED_RUNTIME_LAUNCHER_GENERATION")
	}
	return "", nil
}
func (j DurableJournal) migrationServices() []string {
	names := append([]string(nil), managedRuntimeServices...)
	if j.RuntimeLauncher == runtimeLauncherV2 {
		names = append(names, "nelvi-core")
	}
	if j.FrontendRuntimeImageID != "" {
		names = append(names, "nelvi-frontend")
	}
	return names
}
func (j DurableJournal) runtimeImage(name string) (string, string) {
	if name == "nelvi-frontend" {
		return instances.FrontendRuntimeV3, j.FrontendRuntimeImageID
	}
	if name == "nelvi-core" {
		return coreTag(j.RuntimeLauncher), j.CoreRuntimeImageID
	}
	return serviceTag(j.RuntimeLauncher), j.ServiceRuntimeImageID
}
func (j DurableJournal) coreReplacementPending() bool {
	m, ok := j.ServiceRuntimeMigrations["nelvi-core"]
	return ok && m.ContainerID == "" && j.PendingStep == FilesActivated && !phaseAtLeast(j.Phase, FilesActivated)
}

const serviceRuntimeContract = "nelvi.managed-services/v1"

var managedRuntimeServices = []string{"nelvi-docker-read-proxy", "nelvi-file-service", "nelvi-metrics-agent", "nelvi-compose"}
var fullServiceID = regexp.MustCompile(`^[a-f0-9]{64}$`)

func isManagedRuntimeService(name string) bool {
	for _, s := range managedRuntimeServices {
		if s == name {
			return true
		}
	}
	return false
}

func inspectServiceRuntimeWith(ctx context.Context, run func(context.Context, ...string) (string, error), launcher string) (string, error) {
	return inspectRuntimeLauncher(ctx, run, serviceTag(launcher), true, launcher)
}
func inspectRuntimeLauncher(ctx context.Context, run func(context.Context, ...string) (string, error), tag string, managed bool, launcher string) (string, error) {
	raw, e := run(ctx, "image", "inspect", tag)
	if e != nil {
		return "", e
	}
	var rows []struct {
		ID           string `json:"Id"`
		OS           string `json:"Os"`
		Architecture string
		Config       struct{ Labels map[string]string }
	}
	if json.Unmarshal([]byte(raw), &rows) != nil || len(rows) != 1 || !dockerImageDigest.MatchString(rows[0].ID) || rows[0].OS != "linux" || (rows[0].Architecture != "amd64" && rows[0].Architecture != "arm64") || (managed && rows[0].Config.Labels["org.nelvi.runtime-contract"] != serviceRuntimeContract) || (launcher == runtimeLauncherV2 && rows[0].Config.Labels["org.nelvi.artifact-reference"] != "v1") {
		return "", errors.New("MANAGED_SERVICE_RUNTIME_IMAGE_INVALID")
	}
	if tag == ControllerRuntimeTag && rows[0].Config.Labels["org.nelvi.component"] != "service-controller" {
		return "", errors.New("CONTROLLER_RUNTIME_IMAGE_INVALID")
	}
	return rows[0].ID, nil
}
func ServiceRuntimeImage(ctx context.Context, cli engine.Client, arch string, launcher ...string) (string, error) {
	generation := ""
	if len(launcher) != 0 {
		generation = launcher[0]
	}
	return runtimeLauncherImage(ctx, cli, arch, serviceTag(generation), true, generation)
}
func CoreRuntimeImage(ctx context.Context, cli engine.Client, arch, launcher string) (string, error) {
	return runtimeLauncherImage(ctx, cli, arch, coreTag(launcher), false, launcher)
}
func runtimeLauncherImage(ctx context.Context, cli engine.Client, arch, tag string, managed bool, launcher string) (string, error) {
	var id string
	var e error
	if managed {
		id, e = inspectServiceRuntimeWith(ctx, cli.Run, launcher)
	} else {
		id, e = inspectRuntimeLauncher(ctx, cli.Run, tag, false, launcher)
	}
	if e != nil {
		return "", e
	}
	got, e := cli.Run(ctx, "image", "inspect", "--format", "{{.Architecture}}", id)
	if e != nil || got != arch {
		return "", errors.New("MANAGED_SERVICE_RUNTIME_ARCHITECTURE_CHANGED")
	}
	return id, nil
}
func prepareRuntimeLauncher(ctx context.Context, x LiveUpdate, j DurableJournal, meta Manifest, name, pinned string) (string, error) {
	if meta.RuntimeLauncher != j.RuntimeLauncher {
		return "", errors.New("MANAGED_SERVICE_RUNTIME_RELEASE_REQUIRED")
	}
	return PrepareRuntimeLauncher(ctx, x.Registry, x.Docker, j.InstanceID, j.TargetRelease, meta, name, pinned)
}

// PrepareRuntimeLauncher is shared by initial deployment and journaled updates.
// A canonical tag is never overwritten when its existing image fails verification.
func PrepareRuntimeLauncher(ctx context.Context, reg instances.Registry, cli engine.Client, instance, release string, meta Manifest, name, pinned string) (string, error) {
	if cli.InnerContainer != "nelvi-dind-"+instance || meta.RuntimeContract != serviceRuntimeContract || meta.RuntimeLauncher != runtimeLauncherV2 || meta.artifactRef() != release {
		return "", errors.New("MANAGED_SERVICE_RUNTIME_RELEASE_REQUIRED")
	}
	managed := name != "nelvi-core" && name != "nelvi-frontend"
	tag, file, generation := serviceTag(meta.RuntimeLauncher), "Dockerfile.services", meta.RuntimeLauncher
	switch name {
	case "nelvi-core":
		tag, file = coreTag(generation), "Dockerfile.core"
	case "nelvi-frontend":
		tag, file, generation = instances.FrontendRuntimeV3, "Dockerfile.frontend", ""
	case "nelvi-service-controller":
		if meta.Services[name].Executable != "bin/nelvi-service-controller" {
			return "", errors.New("RELEASE_CONTROLLER_ARTIFACT_MISSING")
		}
		tag, file, generation = ControllerRuntimeTag, "Dockerfile.controller", runtimeLauncherV2
		managed = false
	case "services":
	default:
		return "", errors.New("UNKNOWN_RUNTIME_LAUNCHER")
	}
	verify := func() (string, error) {
		return runtimeLauncherImage(ctx, cli, meta.Architecture, tag, managed, generation)
	}
	if pinned != "" {
		id, e := verify()
		if e != nil || id != pinned {
			return "", errors.New("MANAGED_SERVICE_PINNED_IMAGE_CHANGED")
		}
		return id, nil
	}
	// An already prepared generation is reusable, but never overwrite an image
	// which exists under the canonical tag and fails the launcher contract.
	if _, e := cli.Run(ctx, "image", "inspect", tag); e == nil {
		return verify()
	}
	if e := VerifyDinDRelease(ctx, reg, cli, release); e != nil {
		return "", e
	}
	deployment := dinDReleaseBase + "/" + release + "/deployment"
	daemon, e := dinDReleaseAuthority(ctx, cli)
	if e != nil {
		return "", e
	}
	proof, e := recordPreparationImage(ctx, reg, cli, preparationImage{Instance: instance, Scope: "inner", Daemon: daemon, Release: release, LauncherTag: tag})
	if e != nil {
		return "", e
	}
	args := []string{"exec", cli.InnerContainer, "docker", "build", "--progress=plain", "--platform", "linux/" + meta.Architecture, "--tag", proof.buildTag(), "--file", deployment + "/docker/host-runtime/" + file}
	args = append(args, proof.labels()...)
	args = append(args, deployment)
	if cli.Context != "" {
		args = append([]string{"--context", cli.Context}, args...)
	}
	c, cancel := context.WithTimeout(ctx, 60*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(c, "docker", args...)
	engine.InheritLifecycleLock(c, cmd)
	if e := runImageBuild(c, cmd, "MANAGED_RUNTIME_LAUNCHER"); e != nil {
		return "", e
	}
	if e = proof.publish(ctx, cli); e != nil {
		return "", e
	}
	if actual, e := dinDReleaseAuthority(ctx, cli); e != nil || actual != daemon {
		return "", errors.New("MANAGED_RUNTIME_LAUNCHER_DAEMON_CHANGED")
	}
	return verify()
}

func runtimeMounts(j DurableJournal, name string) map[string]string {
	return map[string]string{
		name + ":/nelvi/releases":         "bind||/opt/nelvi/host/shared/releases|false",
		name + ":/nelvi/instance/runtime": "bind||/opt/nelvi/host/instances/" + j.InstanceID + "/runtime|false",
	}
}
func legacyServiceMounts(j DurableJournal, name string) error {
	if name == "nelvi-docker-read-proxy" {
		v := j.VolumeIDs[name+":/var/run/docker.sock"]
		if v != "bind||/var/run/docker.sock|false" && v != "bind||/run/docker.sock|false" {
			return errors.New("MANAGED_SERVICE_PROXY_SOCKET_MISSING_OR_WRITABLE")
		}
	}
	for k, v := range j.VolumeIDs {
		if !strings.HasPrefix(k, name+":") {
			continue
		}
		if name == "nelvi-docker-read-proxy" && k == name+":/var/run/docker.sock" && (v == "bind||/var/run/docker.sock|false" || v == "bind||/run/docker.sock|false") {
			continue
		}
		if k == name+":/tmp" && strings.HasPrefix(v, "tmpfs|") {
			continue
		}
		return fmt.Errorf("MANAGED_SERVICE_MIGRATION_UNEXPECTED_MOUNT: %s", k)
	}
	return nil
}
func (x LiveUpdate) planServiceRuntime(ctx context.Context, j *DurableJournal, s engine.Snapshot, meta Manifest) error {
	if meta.RuntimeLauncher != runtimeLauncherV2 {
		return errors.New("MANAGED_SERVICE_RUNTIME_RELEASE_REQUIRED")
	}
	proof, e := readServiceLaunch(x.Registry.Home, j.InstanceID, j.EngineID)
	if e != nil {
		return e
	}
	if proof.RuntimeLauncher != runtimeLauncherV2 {
		return errors.New("OBSOLETE_RUNTIME_LAUNCHER_UNSUPPORTED")
	}
	if e = verifyServiceProfile(s, proof.Mode); e != nil {
		return e
	}
	if j.ConfigurationCutover != nil {
		if e = VerifyComponentArtifacts(meta, j.ConfigurationCutover.Target); e != nil {
			return e
		}
	}
	j.RuntimeLauncher = meta.RuntimeLauncher
	if e = x.planFrontendIngress(ctx, j, s, meta, proof); e != nil {
		return e
	}
	id, e := prepareRuntimeLauncher(ctx, x, *j, meta, "services", proof.ServiceRuntimeImageID)
	if e != nil {
		return e
	}
	j.ServiceRuntimeImageID = id
	coreID, e := prepareRuntimeLauncher(ctx, x, *j, meta, "nelvi-core", proof.CoreRuntimeImageID)
	if e != nil {
		return e
	}
	j.CoreRuntimeImageID = coreID
	for _, name := range j.migrationServices() {
		if name == "nelvi-compose" && j.ConfigurationCutover.composeChanged() {
			continue
		}
		c, e := service(s, name)
		if e != nil {
			if name == "nelvi-compose" {
				continue
			}
			return e
		}
		tag, targetID := j.runtimeImage(name)
		// Frontend and File Service may need a container replacement even
		// when their immutable runtime image is unchanged.
		if name == "nelvi-frontend" {
			if c.Image != tag || c.ImageID != targetID {
				return errors.New("FRONTEND_RUNTIME_IMMUTABLE_IMAGE_CHANGED")
			}
			if j.ConfigurationCutover.editionChanged() {
				if e = j.addRuntimeMigration(c); e != nil {
					return e
				}
			}
			continue
		}
		if c.Image != tag {
			return fmt.Errorf("OBSOLETE_OR_FOREIGN_RUNTIME_LAUNCHER: %s", name)
		}
		if name == "nelvi-core" {
			if c.ImageID != targetID || (proof.CoreRuntimeImageID != "" && proof.CoreRuntimeImageID != targetID) {
				return errors.New("CORE_RUNTIME_IMAGE_CHANGED")
			}
			if j.ConfigurationCutover.editionChanged() || j.ConfigurationCutover.originChanged() || j.ConfigurationCutover.composeChanged() {
				if e = j.addRuntimeMigration(c); e != nil {
					return e
				}
			}
			continue
		}
		if proof.ServiceRuntimeImageID == "" {
			return errors.New("MANAGED_SERVICE_ORIGINAL_LAUNCH_PROOF_MISSING")
		}
		if c.ImageID != targetID {
			return errors.New("MANAGED_SERVICE_RUNTIME_ID_CHANGED")
		}
		if e = verifyRuntimeMounts(*j, c); e != nil {
			return e
		}
		if name == "nelvi-file-service" && j.FileServiceConfigSHA256 != "" {
			digest, err := fileIngressConfigDigest(ctx, x.Docker, c.ID)
			if err != nil {
				return err
			}
			if digest != j.FileServiceConfigSHA256 || j.ConfigurationCutover.editionChanged() {
				if e = j.addRuntimeMigration(c); e != nil {
					return e
				}
			}
		}
	}
	return nil
}

type serviceRuntimeMigration struct {
	OriginalImageID string `json:"originalImageId"`
	ContainerID     string `json:"containerId,omitempty"`
}

func (j *DurableJournal) addRuntimeMigration(c engine.ContainerEvidence) error {
	if !dockerImageDigest.MatchString(c.ImageID) {
		return errors.New("MANAGED_SERVICE_ORIGINAL_IMAGE_MISSING")
	}
	if j.ServiceRuntimeMigrations == nil {
		j.ServiceRuntimeMigrations = map[string]serviceRuntimeMigration{}
	}
	j.ServiceRuntimeMigrations[c.Service] = serviceRuntimeMigration{OriginalImageID: c.ImageID}
	return nil
}
func (j DurableJournal) validateServiceRuntimePlan() error {
	if j.FrontendRuntimeImageID != "" {
		if !dockerImageDigest.MatchString(j.FrontendRuntimeImageID) || !fullServiceID.MatchString(j.DockerContainerIDs["nelvi-frontend"]) || !validFrontendTag(j.FrontendOriginalTag) || !releaseFileDigest.MatchString(j.FileServiceConfigSHA256) || j.ServiceRuntimeImageID == "" {
			return errors.New("FRONTEND_RUNTIME_PLAN_INVALID")
		}
		_, migrating := j.ServiceRuntimeMigrations["nelvi-frontend"]
		if migrating != (j.FrontendOriginalTag != instances.FrontendRuntimeV3 || j.ConfigurationCutover.editionChanged()) {
			return errors.New("FRONTEND_RUNTIME_MIGRATION_PLAN_INVALID")
		}
	} else if j.FrontendOriginalTag != "" || j.FileServiceConfigSHA256 != "" {
		return errors.New("FRONTEND_RUNTIME_PLAN_INVALID")
	}
	if j.RuntimeLauncher != "" && j.RuntimeLauncher != runtimeLauncherV2 {
		return errors.New("MANAGED_RUNTIME_LAUNCHER_INVALID")
	}
	if j.RuntimeLauncher == runtimeLauncherV2 && (!dockerImageDigest.MatchString(j.CoreRuntimeImageID) || !fullServiceID.MatchString(j.DockerContainerIDs["nelvi-core"])) {
		return errors.New("CORE_RUNTIME_PLAN_INVALID")
	}
	if j.RuntimeLauncher == "" && j.CoreRuntimeImageID != "" {
		return errors.New("CORE_RUNTIME_PLAN_INVALID")
	}
	if j.ServiceRuntimeImageID == "" {
		if len(j.ServiceRuntimeMigrations) != 0 || j.RuntimeLauncher != "" {
			return errors.New("MANAGED_SERVICE_RUNTIME_PLAN_INVALID")
		}
		return nil
	}
	if !dockerImageDigest.MatchString(j.ServiceRuntimeImageID) || j.ReleaseManifestSHA256 == "" {
		return errors.New("MANAGED_SERVICE_RUNTIME_PLAN_INVALID")
	}
	for _, name := range managedRuntimeServices {
		if name != "nelvi-compose" && j.DockerContainerIDs[name] == "" {
			return errors.New("MANAGED_SERVICE_RUNTIME_INCOMPLETE")
		}
	}
	for name, m := range j.ServiceRuntimeMigrations {
		if (!isManagedRuntimeService(name) && !(name == "nelvi-core" && j.RuntimeLauncher == runtimeLauncherV2) && !(name == "nelvi-frontend" && j.FrontendRuntimeImageID != "")) || !fullServiceID.MatchString(j.DockerContainerIDs[name]) || !dockerImageDigest.MatchString(m.OriginalImageID) || (m.ContainerID != "" && (!fullServiceID.MatchString(m.ContainerID) || m.ContainerID == j.DockerContainerIDs[name])) {
			return errors.New("MANAGED_SERVICE_MIGRATION_PROOF_INVALID")
		}
		if name != "nelvi-core" && name != "nelvi-frontend" {
			if j.VolumeIDs[name+":/nelvi/releases"] != "" {
				for key, expected := range runtimeMounts(j, name) {
					if j.VolumeIDs[key] != expected {
						return errors.New("MANAGED_SERVICE_RELEASE_MOUNT_CHANGED")
					}
				}
			} else if e := legacyServiceMounts(j, name); e != nil {
				return e
			}
		}
		if phaseAtLeast(j.Phase, FilesActivated) && m.ContainerID == "" {
			return errors.New("MANAGED_SERVICE_MIGRATION_UNBOUND")
		}
	}
	return nil
}
func verifyRuntimeMounts(j DurableJournal, c engine.ContainerEvidence) error {
	old := map[string]string{}
	for k, v := range j.VolumeIDs {
		if strings.HasPrefix(k, c.Service+":") {
			if expected, ok := runtimeMounts(j, c.Service)[k]; ok {
				if v != expected {
					return errors.New("MANAGED_SERVICE_RELEASE_MOUNT_CHANGED")
				}
				continue
			}
			old[k] = v
		}
	}
	probe := j
	probe.VolumeIDs = old
	if e := legacyServiceMounts(probe, c.Service); e != nil {
		return e
	}
	_, actual := containerIdentity(engine.Snapshot{Containers: []engine.ContainerEvidence{c}})
	expected := runtimeMounts(j, c.Service)
	for k, v := range j.VolumeIDs {
		if strings.HasPrefix(k, c.Service+":") {
			expected[k] = v
		}
	}
	if len(actual) != len(expected) {
		return fmt.Errorf("MANAGED_SERVICE_MOUNT_SET_CHANGED: %s", c.Service)
	}
	for k, v := range expected {
		if actual[k] != v {
			return fmt.Errorf("MANAGED_SERVICE_MOUNT_CHANGED: %s", k)
		}
	}
	return nil
}

// Preserve all original inventory evidence; only journal-authorized launcher
// replacements may change container IDs. Core must retain its exact mounts.
func verifyReplacementRuntimeMounts(j DurableJournal, c engine.ContainerEvidence) error {
	if c.Service != "nelvi-core" && c.Service != "nelvi-frontend" {
		return verifyRuntimeMounts(j, c)
	}
	_, actual := containerIdentity(engine.Snapshot{Containers: []engine.ContainerEvidence{c}})
	expected := map[string]string{}
	for k, v := range j.VolumeIDs {
		if strings.HasPrefix(k, c.Service+":") {
			expected[k] = v
		}
	}
	if len(actual) != len(expected) {
		return fmt.Errorf("RUNTIME_MOUNT_SET_CHANGED: %s", c.Service)
	}
	for k, v := range expected {
		if actual[k] != v {
			return fmt.Errorf("RUNTIME_MOUNT_CHANGED: %s", k)
		}
	}
	return nil
}
func normalizeServiceRuntimeInventory(j DurableJournal, s engine.Snapshot, ids, mounts map[string]string) error {
	if j.ServiceRuntimeImageID == "" {
		return nil
	}
	if e := j.validateServiceRuntimePlan(); e != nil {
		return e
	}
	pending := j.PendingStep == FilesActivated && !phaseAtLeast(j.Phase, FilesActivated)
	if e := normalizeComposeChange(j, s, ids, mounts); e != nil {
		return e
	}
	for _, name := range j.migrationServices() {
		if name == "nelvi-compose" && j.ConfigurationCutover.composeChanged() {
			continue
		}
		if j.DockerContainerIDs[name] == "" {
			continue
		}
		m, planned := j.ServiceRuntimeMigrations[name]
		tag, targetID := j.runtimeImage(name)
		c, e := service(s, name)
		if !planned {
			if e != nil || c.ID != j.DockerContainerIDs[name] || c.Image != tag || c.ImageID != targetID {
				return fmt.Errorf("MANAGED_SERVICE_RUNTIME_CHANGED: %s", name)
			}
			if e = verifyReplacementRuntimeMounts(j, c); e != nil {
				return e
			}
			continue
		}
		if e == nil && c.ID == j.DockerContainerIDs[name] {
			if phaseAtLeast(j.Phase, FilesActivated) || m.ContainerID != "" || c.ImageID != m.OriginalImageID {
				return errors.New("MANAGED_SERVICE_ORIGINAL_CHANGED")
			}
			continue
		}
		if e != nil {
			if !pending || m.ContainerID != "" {
				return fmt.Errorf("MANAGED_SERVICE_MISSING: %s", name)
			}
		} else {
			if c.Image != tag || c.ImageID != targetID || (m.ContainerID != "" && m.ContainerID != c.ID) || (m.ContainerID == "" && (!pending || c.Running)) {
				return fmt.Errorf("MANAGED_SERVICE_REPLACEMENT_NOT_AUTHORIZED: %s", name)
			}
			if e = verifyReplacementRuntimeMounts(j, c); e != nil {
				return e
			}
		}
		ids[name] = j.DockerContainerIDs[name]
		for k := range mounts {
			if strings.HasPrefix(k, name+":") {
				delete(mounts, k)
			}
		}
		for k, v := range j.VolumeIDs {
			if strings.HasPrefix(k, name+":") {
				mounts[k] = v
			}
		}
	}
	return nil
}
func (s JournalStore) bindServiceRuntime(j DurableJournal, name, id string) (DurableJournal, error) {
	actual, e := s.Read()
	if e != nil {
		return j, e
	}
	m, ok := actual.ServiceRuntimeMigrations[name]
	if actual.Checksum != j.Checksum || actual.PendingStep != FilesActivated || !ok || m.ContainerID != "" || !fullServiceID.MatchString(id) {
		return j, errors.New("MANAGED_SERVICE_BINDING_NOT_AUTHORIZED")
	}
	m.ContainerID = id
	actual.ServiceRuntimeMigrations[name] = m
	lock, e := s.lockDir()
	if e != nil {
		return j, e
	}
	if e = writeJournal(filepath.Join(lock, "journal.json"), actual, false); e != nil {
		return j, e
	}
	actual.Checksum, _ = actual.digest()
	return actual, nil
}
func (d liveDriver) migrateServiceRuntime(ctx context.Context, j DurableJournal) (DurableJournal, error) {
	if len(j.ServiceRuntimeMigrations) == 0 {
		return j, nil
	}
	if j.PendingStep != FilesActivated {
		return j, errors.New("MANAGED_SERVICE_CUTOVER_PHASE_INVALID")
	}
	if j.FileServiceConfigSHA256 != "" {
		base, err := d.host.Registry.Dir(j.InstanceID)
		if err != nil {
			return j, err
		}
		digest, err := deploymentFileIngressDigest(base)
		if err != nil || digest != j.FileServiceConfigSHA256 {
			return j, errors.New("FILE_INGRESS_CONFIGURATION_CHANGED")
		}
	}
	for _, name := range j.migrationServices() {
		tag, targetID := j.runtimeImage(name)
		m, ok := j.ServiceRuntimeMigrations[name]
		if !ok || m.ContainerID != "" {
			continue
		}
		snap, e := d.host.pinnedSnapshot(ctx, j)
		if e != nil || !stopped(snap) {
			return j, errors.Join(errors.New("MANAGED_SERVICE_CUTOVER_REQUIRES_QUIESCENCE"), e)
		}
		c, e := service(snap, name)
		if e != nil || c.ID == j.DockerContainerIDs[name] {
			if d.host.Docker.InnerContainer != "nelvi-dind-"+j.InstanceID {
				return j, errors.New("DIND_REQUIRES_INNER_ENGINE")
			}
			generation := j.RuntimeLauncher
			if name == "nelvi-frontend" {
				generation = ""
			}
			id, e := inspectRuntimeLauncher(ctx, d.host.Docker.Run, tag, name != "nelvi-core" && name != "nelvi-frontend", generation)
			if e != nil || id != targetID {
				return j, errors.New("MANAGED_SERVICE_IMAGE_CHANGED_BEFORE_CUTOVER")
			}
			// Removing only the exact stopped container (never -v) makes the
			// replacement replayable even if Compose is interrupted before creation.
			if c.ID == j.DockerContainerIDs[name] {
				if c.Running || c.ImageID != m.OriginalImageID {
					return j, errors.New("MANAGED_SERVICE_ORIGINAL_CHANGED")
				}
				if _, e = d.host.Docker.Run(ctx, "container", "rm", c.ID); e != nil {
					return j, e
				}
			}
			if e = d.createRuntimeContainer(ctx, j, name); e != nil {
				return j, e
			}
			snap, e = d.host.pinnedSnapshot(ctx, j)
			if e != nil {
				return j, e
			}
			c, e = service(snap, name)
			if e != nil {
				return j, e
			}
		}
		if c.ID == j.DockerContainerIDs[name] || c.Running || c.ImageID != targetID || c.Image != tag {
			return j, errors.New("MANAGED_SERVICE_REPLACEMENT_UNVERIFIED")
		}
		if e = verifyReplacementRuntimeMounts(j, c); e != nil {
			return j, e
		}
		if name == "nelvi-file-service" && j.FileServiceConfigSHA256 != "" {
			digest, err := fileIngressConfigDigest(ctx, d.host.Docker, c.ID)
			if err != nil || digest != j.FileServiceConfigSHA256 {
				return j, errors.New("FILE_SERVICE_CONFIG_MISMATCH")
			}
		}
		if j.ConfigurationCutover != nil && (name == "nelvi-core" || name == "nelvi-file-service") {
			row, err := d.host.Docker.Inspect(ctx, c.ID)
			if err != nil {
				return j, err
			}
			expected := j.ConfigurationCutover.Target.WorkspaceEnvironment()
			keys := []string{"NELVI_EDITION", "NELVI_WORKSPACE_ADMIN_ADDR"}
			if name == "nelvi-core" {
				if j.ConfigurationCutover.Target.ComposeEnabled {
					expected["NELVI_INSTALL_MODE"] = "compose"
				} else {
					expected["NELVI_INSTALL_MODE"] = "workspace"
				}
				keys = append(keys, "NELVI_INSTALL_MODE")
				expected["NELVI_WS_ALLOWED_ORIGINS"] = j.ConfigurationCutover.Target.PublicOrigin
				expected["NELVI_WORKSPACE_PUBLIC_ORIGIN"] = j.ConfigurationCutover.Target.PublicOrigin
				keys = append(keys, "NELVI_WS_ALLOWED_ORIGINS", "NELVI_WORKSPACE_PUBLIC_ORIGIN")
			}
			for _, key := range keys {
				found := false
				for _, entry := range row.Config.Env {
					if strings.HasPrefix(entry, key+"=") {
						if found || entry != key+"="+expected[key] {
							return j, errors.New("TARGET_WORKSPACE_CONTAINER_ENV_MISMATCH")
						}
						found = true
					}
				}
				if !found {
					return j, errors.New("TARGET_WORKSPACE_CONTAINER_ENV_MISSING")
				}
			}
		}
		j, e = d.store.bindServiceRuntime(j, name, c.ID)
		if e != nil {
			return j, e
		}
	}
	return j, nil
}
func migrationsBound(j DurableJournal) bool {
	for _, m := range j.ServiceRuntimeMigrations {
		if m.ContainerID == "" {
			return false
		}
	}
	return true
}

// Docker Running alone includes restarting containers. Verify actual process,
// health and bytes, not just a tag or environment variable.
func verifyProjectReadiness(ctx context.Context, cli engine.Client, s engine.Snapshot, target string) error {
	for _, c := range s.Containers {
		row, e := cli.Inspect(ctx, c.ID)
		if e != nil || row.ID != c.ID {
			return fmt.Errorf("SERVICE_INSPECT_FAILED: %s", c.Service)
		}
		st := row.State
		if c.Service == "object-store-init" {
			if st.Running || st.Status != "exited" || st.ExitCode != 0 {
				return errors.New("OBJECT_STORE_INIT_NOT_COMPLETED")
			}
			continue
		}
		if !serviceStateReady(row, false) {
			return fmt.Errorf("SERVICE_NOT_READY: %s (%s/%s)", c.Service, st.Status, st.Health.Status)
		}
		if c.Service == "nelvi-core" {
			if _, e = cli.Run(ctx, "exec", c.ID, "/nelvi/releases/"+target+"/bin/nelvi-core", "healthcheck"); e != nil {
				return errors.New("CORE_READINESS_FAILED")
			}
		}
	}
	return nil
}
func verifyManagedServices(ctx context.Context, cli engine.Client, s engine.Snapshot, meta Manifest, imageID string, names []string) error {
	if meta.RuntimeContract != serviceRuntimeContract || !dockerImageDigest.MatchString(imageID) {
		return errors.New("MANAGED_SERVICE_READINESS_PROOF_REQUIRED")
	}
	for _, name := range names {
		c, e := service(s, name)
		if e != nil {
			if name == "nelvi-compose" {
				continue
			}
			return e
		}
		if c.Image != serviceTag(meta.RuntimeLauncher) || c.ImageID != imageID {
			return fmt.Errorf("MANAGED_SERVICE_IMAGE_MISMATCH: %s", name)
		}
		row, e := cli.Inspect(ctx, c.ID)
		if e != nil || row.ID != c.ID || !serviceStateReady(row, true) {
			return fmt.Errorf("MANAGED_SERVICE_NOT_READY: %s", name)
		}
		// The actual running ELF must equal the pinned release inventory.
		digest := meta.Files[meta.Services[name].Executable]
		if !releaseFileDigest.MatchString(digest) {
			return errors.New("MANAGED_SERVICE_DIGEST_REQUIRED")
		}
		if _, e = cli.Run(ctx, "exec", c.ID, "/usr/local/bin/nelvi-service-start", name, "healthcheck", meta.artifactRef(), digest); e != nil {
			return fmt.Errorf("MANAGED_SERVICE_TARGET_NOT_READY: %s", name)
		}
	}
	return nil
}

func VerifyManagedServiceReadiness(ctx context.Context, cli engine.Client, s engine.Snapshot, meta Manifest, imageID string) error {
	_, allMounts := containerIdentity(s)
	j := DurableJournal{InstanceID: s.Instance, VolumeIDs: allMounts}
	for _, c := range s.Containers {
		if isManagedRuntimeService(c.Service) {
			if e := verifyRuntimeMounts(j, c); e != nil {
				return e
			}
		}
	}
	if meta.RuntimeLauncher == runtimeLauncherV2 {
		c, e := service(s, "nelvi-core")
		if e != nil {
			return e
		}
		id, e := CoreRuntimeImage(ctx, cli, meta.Architecture, meta.RuntimeLauncher)
		if e != nil || c.Image != coreTag(meta.RuntimeLauncher) || c.ImageID != id {
			return errors.New("CORE_RUNTIME_IMAGE_MISMATCH")
		}
	}
	if e := verifyManagedServices(ctx, cli, s, meta, imageID, managedRuntimeServices); e != nil {
		return e
	}
	if meta.Services["nelvi-service-controller"].Executable != "" {
		c, err := service(s, "nelvi-service-controller")
		if err != nil {
			return err
		}
		for k, v := range runtimeMounts(j, c.Service) {
			if allMounts[k] != v {
				return errors.New("CONTROLLER_RUNTIME_MOUNT_MISMATCH")
			}
		}
		if err = verifyControllerArtifact(ctx, cli, c, meta); err != nil {
			return err
		}
	}
	front, e := service(s, "nelvi-frontend")
	if e != nil {
		return e
	}
	raw, e := cli.Run(ctx, "exec", front.ID, "sh", "-ec", "wget -q -O - http://127.0.0.1:8080/ngsw.json | sha256sum")
	if e != nil || len(strings.Fields(raw)) != 2 || strings.Fields(raw)[0] != meta.Files["frontend/ngsw.json"] {
		return errors.New("FRONTEND_WORKER_HTTP_MANIFEST_MISMATCH")
	}
	return verifyProjectReadiness(ctx, cli, s, meta.artifactRef())
}
func WaitManagedServiceReadiness(ctx context.Context, cli engine.Client, s engine.Snapshot, meta Manifest, imageID string) error {
	end := time.NewTimer(3 * time.Minute)
	defer end.Stop()
	for {
		e := VerifyManagedServiceReadiness(ctx, cli, s, meta, imageID)
		if e == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-end.C:
			return e
		case <-time.After(2 * time.Second):
		}
	}
}

// Extend the existing launch identity, never introduce a second registry.
type serviceLaunchProof struct {
	Schema, Instance, Engine, DaemonID, Mode, ServiceRuntimeImageID, RuntimeLauncher, CoreRuntimeImageID, FrontendRuntimeImage, FrontendRuntimeImageID string
}

func readServiceLaunch(home, id, daemon string) (serviceLaunchProof, error) {
	var p serviceLaunchProof
	raw, e := hostpath.SafeFile(filepath.Join(home, "instances", id, "deployment", "launch.json"))
	if e != nil {
		return p, e
	}
	if json.Unmarshal(raw, &p) != nil || p.Schema != "nelvi.host-launch/v1" || p.Instance != id || p.Engine != "dind" || p.DaemonID != daemon || (p.Mode != "workspace" && p.Mode != "compose") || (p.ServiceRuntimeImageID != "" && !dockerImageDigest.MatchString(p.ServiceRuntimeImageID)) {
		return p, errors.New("MANAGED_SERVICE_LAUNCH_IDENTITY_INVALID")
	}
	if p.FrontendRuntimeImageID != "" && (p.FrontendRuntimeImage != instances.FrontendRuntimeV3 || !dockerImageDigest.MatchString(p.FrontendRuntimeImageID)) {
		return p, errors.New("FRONTEND_RUNTIME_LAUNCH_IDENTITY_INVALID")
	}
	if (p.RuntimeLauncher != "" && p.RuntimeLauncher != runtimeLauncherV2) || (p.RuntimeLauncher == runtimeLauncherV2 && (!dockerImageDigest.MatchString(p.CoreRuntimeImageID) || !dockerImageDigest.MatchString(p.ServiceRuntimeImageID))) || (p.RuntimeLauncher == "" && p.CoreRuntimeImageID != "") {
		return p, errors.New("MANAGED_SERVICE_LAUNCH_GENERATION_INVALID")
	}
	return p, nil
}

// The Compose deployment graph always supplies the shared infrastructure.
// Optional Native/Terminal sessions are not Compose project services and their
// separately owned runtime proofs remain in their existing lifecycle paths.
func VerifyComponentServiceProfile(s engine.Snapshot, compose bool) error {
	for _, name := range []string{"postgres", "redis", "object-store", "object-store-init", "nelvi-core", "nelvi-frontend", "nelvi-service-controller", "nelvi-file-service", "nelvi-docker-read-proxy", "nelvi-metrics-agent"} {
		if _, err := service(s, name); err != nil {
			return err
		}
	}
	_, err := service(s, "nelvi-compose")
	if compose != (err == nil) {
		return errors.New("MANAGED_SERVICE_COMPOSE_PROFILE_CHANGED")
	}
	return nil
}

func verifyServiceProfile(s engine.Snapshot, mode string) error {
	if mode != "workspace" && mode != "compose" {
		return errors.New("INVALID_INSTALL_MODE")
	}
	return VerifyComponentServiceProfile(s, mode == "compose")
}

// The release is shared across configurations, so optional artifacts remain
// available for reactivation. Verify the selected distribution before any
// service is stopped, not only when transitioning from disabled to enabled.
func VerifyComponentArtifacts(meta Manifest, config instances.SystemConfiguration) error {
	if err := config.Validate(); err != nil {
		return err
	}
	if meta.RuntimeContract != serviceRuntimeContract {
		return errors.New("MANAGED_SERVICE_RUNTIME_RELEASE_REQUIRED")
	}
	if config.ComposeEnabled && !releaseFileDigest.MatchString(meta.Files["distribution/artifacts/nelvi.compose.napp"]) {
		return errors.New("COMPOSE_DEPLOYMENT_ARTIFACT_MISSING")
	}
	return nil
}

func (x LiveUpdate) pinServiceLaunch(j DurableJournal) error {
	if j.ServiceRuntimeImageID == "" {
		return nil
	}
	p, e := readServiceLaunch(x.Registry.Home, j.InstanceID, j.EngineID)
	if e != nil {
		return e
	}
	if p.RuntimeLauncher != runtimeLauncherV2 || j.RuntimeLauncher != runtimeLauncherV2 || p.ServiceRuntimeImageID != j.ServiceRuntimeImageID {
		return errors.New("MANAGED_SERVICE_LAUNCH_IMAGE_CHANGED")
	}
	if p.CoreRuntimeImageID != j.CoreRuntimeImageID {
		return errors.New("CORE_RUNTIME_LAUNCH_IMAGE_CHANGED")
	}
	base, e := x.Registry.Dir(j.InstanceID)
	if e != nil {
		return e
	}
	if j.FrontendRuntimeImageID != "" {
		if e = persistFrontendRuntimeConfig(base, j); e != nil {
			return e
		}
	}
	return updatedJSON(filepath.Join(base, "deployment", "launch.json"), func(doc map[string]any) error {
		if doc["instance"] != j.InstanceID || doc["daemonId"] != j.EngineID || doc["schema"] != "nelvi.host-launch/v1" {
			return errors.New("MANAGED_SERVICE_LAUNCH_CHANGED")
		}
		doc["serviceRuntimeImageId"] = j.ServiceRuntimeImageID
		if j.FrontendRuntimeImageID != "" {
			old, _ := doc["frontendRuntimeImage"].(string)
			if old != instances.FrontendRuntimeV3 || j.FrontendOriginalTag != instances.FrontendRuntimeV3 {
				return errors.New("FRONTEND_RUNTIME_LAUNCH_CHANGED")
			}
			doc["frontendRuntimeImage"] = instances.FrontendRuntimeV3
			doc["frontendRuntimeImageId"] = j.FrontendRuntimeImageID
		}
		if j.RuntimeLauncher != "" {
			doc["runtimeLauncher"] = j.RuntimeLauncher
			doc["coreRuntimeImageId"] = j.CoreRuntimeImageID
		}
		return nil
	})
}
func waitDeploymentCoreServices(ctx context.Context, cli engine.Client, observe DeploymentSnapshot, meta Manifest, imageID string) error {
	bounded, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	for {
		s, err := observe(bounded)
		if err != nil {
			return err
		}
		err = verifyManagedServices(bounded, cli, s, meta, imageID, []string{"nelvi-docker-read-proxy", "nelvi-file-service"})
		if err == nil {
			return nil
		}
		select {
		case <-bounded.Done():
			return errors.Join(err, bounded.Err())
		case <-time.After(2 * time.Second):
		}
	}
}

func serviceStateReady(row engine.Container, requireHealth bool) bool {
	st := row.State
	return st.Running && !st.Restarting && !st.OOMKilled && st.Status == "running" && (st.Health.Status == "healthy" || (!requireHealth && st.Health.Status == ""))
}

// Both replacements and optional component additions use the same immutable deployment inputs.
func (d liveDriver) createRuntimeContainer(ctx context.Context, j DurableJournal, name string) error {
	if d.host.Docker.InnerContainer != "nelvi-dind-"+j.InstanceID {
		return errors.New("DIND_REQUIRES_INNER_ENGINE")
	}
	var nonce [32]byte
	if _, e := rand.Read(nonce[:]); e != nil {
		return e
	}
	options := DeploymentComposeOptions{
		Instance: j.InstanceID, Project: j.Project, Release: j.TargetRelease,
		Authorization: hex.EncodeToString(nonce[:]),
	}
	if j.FrontendRuntimeImageID != "" {
		options.FrontendImage = instances.FrontendRuntimeV3
	}
	cc, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	client := d.host.Docker
	client.WorkDir = "" // retain the replacement operation's existing host working directory
	cmd, e := DeploymentComposeCommand(cc, client, options, "up", "--no-start", "--no-deps", "--no-build", "--pull", "never", name)
	if e == nil {
		e = cmd.Run()
	}
	if e != nil {
		return fmt.Errorf("MANAGED_SERVICE_REPLACEMENT_FAILED: %s: %w", name, e)
	}
	return nil
}

// VerifyInstallPreparedImages validates the mandatory install proofs before
// delegating to the same read-only verification as update and reconfiguration.
func VerifyInstallPreparedImages(ctx context.Context, cli engine.Client, daemon, release string, meta Manifest, config instances.SystemConfiguration, core, frontend, services, controller, native, terminal string) error {
	if meta.RuntimeContract != serviceRuntimeContract || meta.RuntimeLauncher != runtimeLauncherV2 || meta.artifactRef() != release {
		return errors.New("MANAGED_SERVICE_RUNTIME_RELEASE_REQUIRED")
	}
	if meta.Services["nelvi-service-controller"].Executable != "bin/nelvi-service-controller" {
		return errors.New("RELEASE_CONTROLLER_ARTIFACT_MISSING")
	}
	for _, id := range []string{core, frontend, services, controller} {
		if !dockerImageDigest.MatchString(id) {
			return errors.New("INSTALL_RUNTIME_IMAGE_PROOF_MISSING")
		}
	}
	if (!config.NativeRuntimeDisabled || native != "") && !dockerImageDigest.MatchString(native) {
		return errors.New("INSTALL_NATIVE_IMAGE_PROOF_CHANGED")
	}
	if config.TerminalRuntimeDisabled {
		if terminal != "" {
			return errors.New("INSTALL_TERMINAL_IMAGE_UNEXPECTED")
		}
	} else if !dockerImageDigest.MatchString(terminal) {
		return errors.New("INSTALL_TERMINAL_IMAGE_PROOF_CHANGED")
	}
	return verifyDeploymentImages(ctx, cli, daemon, release, meta.Architecture, meta.RuntimeLauncher, deploymentImageProofs{
		core: core, frontend: frontend, services: services, controller: controller, native: native, terminal: terminal,
	})
}
