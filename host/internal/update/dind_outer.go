package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/instances"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// DinD's privileged outer daemon is NOT a Nelvi application container. Its
// historical direct dockerd entrypoint bypasses upstream cgroup-v2 delegation.
// The one-time replacement below belongs to the SAME journaled maintenance
// cutover as the inner runtime. A separate untracked restart is forbidden.
type dindOuter struct {
	ID      string `json:"Id"`
	Name    string `json:"Name"`
	ImageID string `json:"Image"`
	Config  struct {
		Image      string            `json:"Image"`
		Entrypoint []string          `json:"Entrypoint"`
		Labels     map[string]string `json:"Labels"`
		Env        []string          `json:"Env"`
	} `json:"Config"`
	HostConfig struct {
		Privileged   bool   `json:"Privileged"`
		CgroupnsMode string `json:"CgroupnsMode"`
		NetworkMode  string `json:"NetworkMode"`
		PortBindings map[string][]struct {
			HostIP   string `json:"HostIp"`
			HostPort string `json:"HostPort"`
		} `json:"PortBindings"`
		RestartPolicy struct {
			Name string `json:"Name"`
		} `json:"RestartPolicy"`
	} `json:"HostConfig"`
	State struct {
		Running bool `json:"Running"`
	} `json:"State"`
	Mounts []engine.Mount `json:"Mounts"`
}

func getDinDOuter(ctx context.Context, cli engine.Client, name string) (dindOuter, error) {
	var outer dindOuter
	data, err := cli.RunHost(ctx, "inspect", name)
	if err != nil {
		return outer, err
	}
	var rows []dindOuter
	if json.Unmarshal([]byte(data), &rows) != nil || len(rows) != 1 || rows[0].ID == "" {
		return outer, errors.New("DIND_OUTER_INSPECT_INVALID")
	}
	return rows[0], nil
}

func verifyDinDOuterIdentity(outer dindOuter, instance string) error {
	if outer.Name != "/nelvi-dind-"+instance || !outer.HostConfig.Privileged || outer.HostConfig.CgroupnsMode != "private" ||
		(outer.HostConfig.NetworkMode != "default" && outer.HostConfig.NetworkMode != "bridge") ||
		outer.Config.Labels["org.nelvi.dind"] != "true" || outer.Config.Labels["org.nelvi.managed"] != "true" ||
		outer.Config.Labels["org.nelvi.instance"] != instance ||
		outer.HostConfig.RestartPolicy.Name != "unless-stopped" {
		return errors.New("DIND_OUTER_UNEXPECTED_SECURITY_OR_OWNERSHIP")
	}
	// Compose has its own canonical lifecycle. Do not attempt to impersonate it
	// with docker run or copy Compose ownership labels into a new container.
	for label := range outer.Config.Labels {
		if strings.HasPrefix(label, "com.docker.compose.") {
			return errors.New("DIND_COMPOSE_MANAGED_OUTER_REQUIRES_COMPOSE_MIGRATION")
		}
	}
	required := map[string]bool{"/var/lib/docker": false, "/opt/nelvi": false}
	for _, mount := range outer.Mounts {
		if mount.Destination == "/var/run/docker.sock" || mount.Destination == "/run/docker.sock" {
			return errors.New("DIND_HOST_DOCKER_SOCKET_MOUNT_FORBIDDEN")
		}
		if mount.Destination == nativeEgressDir {
			if !expectedEgressMount(mount) {
				return errors.New("DIND_NATIVE_EGRESS_MOUNT_CHANGED")
			}
			continue
		}
		if mount.Destination != "/var/lib/docker" && mount.Destination != "/opt/nelvi" && mount.Destination != "/opt/nelvi/host/instances/"+instance+"/config" {
			return errors.New("DIND_UNEXPECTED_MOUNT_DURING_RECREATION")
		}
		if mount.Destination == "/opt/nelvi/host/instances/"+instance+"/config" && (mount.Type != "bind" || mount.RW) {
			return errors.New("DIND_INSTANCE_CONFIG_MOUNT_UNTRUSTED")
		}
		if _, ok := required[mount.Destination]; ok {
			expected := "nelvi-dind-" + instance + "-engine-data"
			if mount.Destination == "/opt/nelvi" {
				expected = "nelvi-dind-" + instance + "-installation-data"
			}
			if mount.Name != expected {
				return errors.New("DIND_VOLUME_IDENTITY_CHANGED")
			}
			if mount.Type != "volume" || mount.Name == "" || !mount.RW {
				return errors.New("DIND_ENGINE_DATA_VOLUME_UNTRUSTED")
			}
			required[mount.Destination] = true
		}
	}
	if !required["/var/lib/docker"] || !required["/opt/nelvi"] {
		return errors.New("DIND_ENGINE_DATA_VOLUME_MISSING")
	}
	return nil
}

func dinDHasManagedGuard(outer dindOuter) bool {
	return reflect.DeepEqual(outer.Config.Entrypoint, []string{"/usr/local/bin/nelvi-dind-entrypoint.sh"}) && outer.Config.Labels["org.nelvi.egress.contract"] == "dind-v1"
}

const dinDUnmeteredEgressLabel = "org.nelvi.egress.transport"
const dinDUnmeteredEgressValue = "unmetered-v1"
const dinDRecoveryLabel = "org.nelvi.egress.recovery"
const dinDRecoveryValue = "generation-v1"

func dinDGuardMatchesRelease(outer dindOuter) bool {
	return dinDHasManagedGuard(outer) && outer.Config.Labels[dinDUnmeteredEgressLabel] == dinDUnmeteredEgressValue && outer.Config.Labels[dinDRecoveryLabel] == dinDRecoveryValue
}

func prepareDinDOuterImageForCutover(ctx context.Context, cli engine.Client, sourceRoot, instance, source, target string, reconfigure bool) (string, string, error) {
	if cli.InnerContainer == "" {
		return "", "", errors.New("DIND_REQUIRES_INNER_ENGINE")
	}
	if cli.InnerContainer != "nelvi-dind-"+instance || !releaseRe.MatchString(target) {
		return "", "", errors.New("DIND_OUTER_TARGET_INVALID")
	}
	// A journaled image cutover installs or updates the per-instance supervisor.
	// A carrier already providing the required transport is retained.
	old, err := getDinDOuter(ctx, cli, cli.InnerContainer)
	if err != nil {
		return "", "", err
	}
	if err = verifyDinDOuterIdentity(old, instance); err != nil {
		return "", "", err
	}
	if hasOuterEgressMount(old) {
		return "", "", errors.New("NATIVE_EGRESS_EXTERNAL_BIND_UNSUPPORTED")
	}
	if dinDGuardMatchesRelease(old) && !reconfigure {
		return "", "", nil
	}
	// Batch members share one outer tag; reusing the verified image avoids
	// replacing another member's already pinned candidate ID.
	if id, e := inspectPreparedDinDImage(ctx, cli, target); e == nil {
		return id, old.ID, nil
	}
	dockerfile := filepath.Join(sourceRoot, "docker", "dind", "Dockerfile")
	if _, err := os.Stat(dockerfile); err != nil {
		return "", "", err
	}
	home := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(sourceRoot))))
	if sourceRoot != filepath.Join(home, "shared", "releases", target, deploymentDir) {
		return "", "", errors.New("DIND_OUTER_SOURCE_NOT_VERIFIED")
	}
	outerDaemon, err := cli.DaemonHost(ctx)
	if err != nil {
		return "", "", err
	}
	proof, err := recordPreparationImage(ctx, instances.Registry{Home: home}, cli, preparationImage{Instance: instance, Scope: "outer", Daemon: outerDaemon, Repo: "nelvi-dind-engine", Release: target})
	if err != nil {
		return "", "", err
	}
	args := []string{"build", "--tag", proof.buildTag(), "--build-arg", "NELVI_VERSION=" + target, "--file", dockerfile}
	args = append(args, proof.labels()...)
	args = append(args, sourceRoot)
	if cli.Context != "" {
		args = append([]string{"--context", cli.Context}, args...)
	}
	timeout, cancel := context.WithTimeout(ctx, 25*time.Minute)
	defer cancel()
	command := exec.CommandContext(timeout, "docker", args...)
	engine.InheritLifecycleLock(timeout, command)
	command.Dir = sourceRoot
	if err := command.Run(); err != nil {
		return "", "", fmt.Errorf("DIND_OUTER_IMAGE_BUILD_FAILED: %w", err)
	}
	if err = proof.publish(ctx, cli); err != nil {
		return "", "", err
	}
	if actual, e := cli.DaemonHost(ctx); e != nil || actual != outerDaemon {
		return "", "", errors.New("DIND_OUTER_IMAGE_BUILD_DAEMON_CHANGED")
	}
	imageID, err := inspectPreparedDinDImage(ctx, cli, target)
	if err != nil {
		return "", "", err
	}
	return imageID, old.ID, nil
}

func inspectPreparedDinDImage(ctx context.Context, cli engine.Client, target string) (string, error) {
	return inspectPreparedDinDImageRef(ctx, cli, target, "nelvi-dind-engine:"+target)
}

func inspectPreparedDinDImageRef(ctx context.Context, cli engine.Client, target, ref string) (string, error) {
	buildCLI := cli
	buildCLI.Timeout = time.Minute
	data, err := buildCLI.RunHost(ctx, "image", "inspect", ref)
	if err != nil {
		return "", err
	}
	var images []struct {
		ID     string `json:"Id"`
		Config struct {
			Labels     map[string]string `json:"Labels"`
			Entrypoint []string          `json:"Entrypoint"`
			Cmd        []string          `json:"Cmd"`
		} `json:"Config"`
	}
	if json.Unmarshal([]byte(data), &images) != nil || len(images) != 1 || !dockerImageDigest.MatchString(images[0].ID) ||
		images[0].Config.Labels["org.nelvi.component"] != "dind-engine" || images[0].Config.Labels["org.nelvi.version"] != target || images[0].Config.Labels["org.nelvi.egress.contract"] != "dind-v1" ||
		images[0].Config.Labels[dinDUnmeteredEgressLabel] != dinDUnmeteredEgressValue ||
		images[0].Config.Labels[dinDRecoveryLabel] != dinDRecoveryValue ||
		!reflect.DeepEqual(images[0].Config.Entrypoint, []string{"/usr/local/bin/nelvi-dind-entrypoint.sh"}) ||
		!reflect.DeepEqual(images[0].Config.Cmd, []string{"dockerd", "--host=unix:///var/run/docker.sock"}) {
		return "", errors.New("DIND_OUTER_RELEASE_IMAGE_IDENTITY_INVALID")
	}
	return images[0].ID, nil
}

func outerBackupName(j DurableJournal) string {
	return "nelvi-dind-" + j.InstanceID + "-before-" + j.OperationID[:8]
}

func portArgs(outer dindOuter) ([]string, error) {
	if len(outer.HostConfig.PortBindings) == 0 || len(outer.HostConfig.PortBindings) > 3 || len(outer.HostConfig.PortBindings["8080/tcp"]) != 1 {
		return nil, errors.New("DIND_PORT_SET_INVALID")
	}
	var keys []string
	for k := range outer.HostConfig.PortBindings {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	args := []string{}
	for _, containerPort := range keys {
		if containerPort != "8080/tcp" && containerPort != "4300/tcp" && containerPort != "8081/tcp" {
			return nil, errors.New("DIND_UNEXPECTED_PUBLISHED_PORT")
		}
		ports := outer.HostConfig.PortBindings[containerPort]
		if len(ports) != 1 || !regexp.MustCompile(`^[1-9][0-9]{0,4}$`).MatchString(ports[0].HostPort) ||
			(ports[0].HostIP != "127.0.0.1" && ports[0].HostIP != "0.0.0.0") {
			return nil, errors.New("DIND_PUBLISHED_PORT_INVALID")
		}
		port, err := strconv.Atoi(ports[0].HostPort)
		if err != nil || port > 65535 || (containerPort == "8081/tcp" && ports[0].HostIP != "127.0.0.1") {
			return nil, errors.New("DIND_PUBLISHED_PORT_INVALID")
		}
		args = append(args, "--publish", ports[0].HostIP+":"+ports[0].HostPort+":"+containerPort)
	}
	return args, nil
}

// VerifyWorkspacePortTopology checks the applied configuration against the
// actual outer publications and inner listeners. Consumer and Compose must
// remain loopback upstreams; a Basic/Admin listener uses its selected policy.
func VerifyWorkspacePortTopology(ctx context.Context, cli engine.Client, config instances.SystemConfiguration, snap engine.Snapshot) error {
	if cli.InnerContainer != "nelvi-dind-"+snap.Instance {
		return errors.New("WORKSPACE_PORT_ENGINE_MISMATCH")
	}
	if err := config.Validate(); err != nil {
		return err
	}
	outer, err := getDinDOuter(ctx, cli, cli.InnerContainer)
	if err != nil {
		return err
	}
	if _, err = portArgs(outer); err != nil {
		return err
	}
	if err = verifyOuterPublications(outer, config); err != nil {
		return err
	}
	verifyInner := func(name string, expected map[string]string) error {
		c, err := service(snap, name)
		if err != nil {
			return err
		}
		raw, err := cli.Run(ctx, "inspect", "--format", "{{json .HostConfig.PortBindings}}", c.ID)
		if err != nil {
			return err
		}
		var ports map[string][]struct {
			HostIP   string `json:"HostIp"`
			HostPort string `json:"HostPort"`
		}
		if json.Unmarshal([]byte(raw), &ports) != nil || len(ports) != len(expected) {
			return fmt.Errorf("WORKSPACE_INNER_PORT_SET_MISMATCH: %s", name)
		}
		for target, published := range expected {
			rows := ports[target]
			if len(rows) != 1 || rows[0].HostIP != "0.0.0.0" || rows[0].HostPort != published {
				return fmt.Errorf("WORKSPACE_INNER_PORT_MISMATCH: %s %s", name, target)
			}
		}
		return nil
	}
	frontend := map[string]string{}
	for _, p := range config.FrontendPublications() {
		frontend[strconv.Itoa(p.ContainerPort)+"/tcp"] = strconv.Itoa(p.HostPort)
	}
	if err = verifyInner("nelvi-frontend", frontend); err != nil {
		return err
	}
	if err = VerifyComponentServiceProfile(snap, config.ComposeEnabled); err != nil {
		return err
	}
	if config.ComposeEnabled {
		return verifyInner("nelvi-compose", map[string]string{"4300/tcp": "4300"})
	}
	return nil
}

func verifyOuterPublications(outer dindOuter, config instances.SystemConfiguration) error {
	if err := config.Validate(); err != nil {
		return err
	}
	expected := config.OuterPublications()
	if len(outer.HostConfig.PortBindings) != len(expected) {
		return errors.New("WORKSPACE_OUTER_PORT_SET_MISMATCH")
	}
	for _, p := range expected {
		target := strconv.Itoa(p.ContainerPort) + "/tcp"
		rows := outer.HostConfig.PortBindings[target]
		if len(rows) != 1 || rows[0].HostIP != p.Bind || rows[0].HostPort != strconv.Itoa(p.HostPort) {
			return fmt.Errorf("WORKSPACE_OUTER_PORT_MISMATCH: %s", target)
		}
	}
	return nil
}

func outerRunArgs(j DurableJournal, old dindOuter) ([]string, error) {
	if err := verifyDinDOuterIdentity(old, j.InstanceID); err != nil {
		return nil, err
	}
	ports, err := portArgs(old)
	if err != nil {
		return nil, err
	}
	args := []string{"run", "-d", "--privileged", "--cgroupns=private", "--restart=unless-stopped", "--name", "nelvi-dind-" + j.InstanceID,
		"--volumes-from", outerBackupName(j)}
	// Only exact ownership labels are retained. Image labels are release-owned.
	for _, key := range []string{"org.nelvi.dind", "org.nelvi.instance", "org.nelvi.managed"} {
		args = append(args, "--label", key+"="+old.Config.Labels[key])
	}
	for _, item := range old.Config.Env {
		if strings.HasPrefix(item, "NELVI_DIND_") || strings.HasPrefix(item, "DOCKER_TLS_CERTDIR=") || strings.HasPrefix(item, "DOCKER_HOST=") {
			args = append(args, "--env", item)
		}
	}
	if p := j.ConfigurationCutover; p != nil {
		if err = verifyOuterPublications(old, p.Source); err != nil {
			return nil, err
		}
		ports = nil
		for _, publication := range p.Target.OuterPublications() {
			ports = append(ports, "--publish", publication.DockerArgument())
		}
	}
	args = append(args, ports...)
	if hasOuterEgressMount(old) {
		return nil, errors.New("NATIVE_EGRESS_EXTERNAL_BIND_UNSUPPORTED")
	}
	if j.ConfigurationCutover != nil {
		args = append(args, j.DinDImageID)
	} else {
		args = append(args, "nelvi-dind-engine:"+j.TargetRelease)
	}
	return args, nil
}

func hasOuterEgressMount(outer dindOuter) bool {
	for _, m := range outer.Mounts {
		if expectedEgressMount(m) {
			return true
		}
	}
	return false
}

func sameOuterConfigForJournal(j DurableJournal, before, after dindOuter) bool {
	if hasOuterEgressMount(before) || hasOuterEgressMount(after) {
		return false
	}
	if p := j.ConfigurationCutover; p != nil {
		if verifyOuterPublications(before, p.Source) != nil || verifyOuterPublications(after, p.Target) != nil {
			return false
		}
		// Only the journaled publications may differ. All original mounts and
		// container security invariants must still match exactly.
		before.HostConfig.PortBindings = after.HostConfig.PortBindings
	}
	return sameOuterConfig(before, after)
}

func sameOuterConfig(before, after dindOuter) bool {
	// --volumes-from may reorder mounts. Docker Desktop also reports the same
	// macOS bind source as /Users/... on the original container and as
	// /host_mnt/Users/... on the replacement. Only this exact mapping is
	// accepted; all volume identities and other bind sources remain pinned.
	if len(before.Mounts) != len(after.Mounts) {
		return false
	}
	actual := make(map[string]engine.Mount, len(after.Mounts))
	for _, mount := range after.Mounts {
		if _, duplicate := actual[mount.Destination]; duplicate {
			return false
		}
		actual[mount.Destination] = mount
	}
	seen := make(map[string]bool, len(before.Mounts))
	for _, mount := range before.Mounts {
		if seen[mount.Destination] {
			return false
		}
		seen[mount.Destination] = true
		current, exists := actual[mount.Destination]
		if !exists || mount.Type != current.Type || mount.Name != current.Name || mount.RW != current.RW ||
			!sameOuterMountSource(mount, current) {
			return false
		}
	}
	return reflect.DeepEqual(before.HostConfig.PortBindings, after.HostConfig.PortBindings) &&
		after.HostConfig.Privileged && after.HostConfig.CgroupnsMode == "private"
}

func sameOuterMountSource(before, after engine.Mount) bool {
	if before.Source == after.Source {
		return true
	}
	if before.Type != "bind" || after.Type != "bind" {
		return false
	}
	// Only Docker Desktop's explicit macOS /Users bind translation is
	// equivalent; arbitrary /host_mnt paths, symlinks and changed volumes are
	// not silently accepted as a valid recovery identity.
	if strings.HasPrefix(before.Source, "/Users/") &&
		filepath.Clean(before.Source) == before.Source &&
		after.Source == "/host_mnt"+before.Source {
		return true
	}
	if strings.HasPrefix(after.Source, "/Users/") &&
		filepath.Clean(after.Source) == after.Source &&
		before.Source == "/host_mnt"+after.Source {
		return true
	}
	return false
}

// Inspection for crash recovery never mutates the daemon. An old stopped outer
// backup remains available until the full update transaction is concluded.
func (x LiveUpdate) inspectDinDOuter(ctx context.Context, j DurableJournal) (bool, error) {
	if j.DinDImageID == "" {
		return true, nil
	}
	if x.Docker.InnerContainer != "nelvi-dind-"+j.InstanceID {
		return false, errors.New("DIND_INSTANCE_CHANGED")
	}
	old, err := getDinDOuter(ctx, x.Docker, outerBackupName(j))
	if err != nil {
		return false, nil
	}
	if old.ID != j.DinDOriginalID || old.State.Running || old.Name != "/"+outerBackupName(j) {
		return false, errors.New("DIND_ORIGINAL_CONTAINER_UNEXPECTED")
	}
	old.Name = "/" + x.Docker.InnerContainer
	if err = verifyDinDOuterIdentity(old, j.InstanceID); err != nil {
		return false, err
	}
	newer, err := getDinDOuter(ctx, x.Docker, x.Docker.InnerContainer)
	if err != nil {
		return false, nil
	}
	if newer.ID == old.ID || !newer.State.Running || newer.ImageID != j.DinDImageID || !sameOuterConfigForJournal(j, old, newer) {
		return false, nil
	}
	if err = verifyDinDOuterIdentity(newer, j.InstanceID); err != nil {
		return false, err
	}
	d, err := x.Docker.Daemon(ctx)
	if err != nil || d != j.EngineID {
		return false, errors.New("DIND_PERSISTENT_DAEMON_IDENTITY_CHANGED")
	}
	mode, err := x.Docker.RunHost(ctx, "exec", x.Docker.InnerContainer, "cat", "/sys/fs/cgroup/cgroup.type")
	if err != nil || strings.TrimSpace(mode) != "domain" {
		return false, errors.New("DIND_CGROUP_V2_DELEGATION_FAILED")
	}
	return true, nil
}

// Look up an exact name without treating a failed Docker command as absence.
func lookupOuter(ctx context.Context, cli engine.Client, name string) (dindOuter, bool, error) {
	var empty dindOuter
	raw, err := cli.RunHost(ctx, "ps", "-aq", "--no-trunc", "--filter", "name=^/"+name+"$")
	if err != nil {
		return empty, false, err
	}
	ids := strings.Fields(raw)
	if len(ids) == 0 {
		return empty, false, nil
	}
	if len(ids) != 1 {
		return empty, false, errors.New("DIND_OUTER_NAME_AMBIGUOUS")
	}
	out, err := getDinDOuter(ctx, cli, ids[0])
	if err != nil {
		return empty, false, err
	}
	if out.ID != ids[0] || out.Name != "/"+name {
		return empty, false, errors.New("DIND_OUTER_NAME_CHANGED")
	}
	return out, true, nil
}

// One idempotent replacement path, using only the two exact journal-owned
// names. A stopped carrier is never removed, and its volumes never deleted.
func (x LiveUpdate) migrateDinDOuter(ctx context.Context, j DurableJournal, snap engine.Snapshot) error {
	if j.DinDImageID == "" {
		return nil
	}
	name, backup := "nelvi-dind-"+j.InstanceID, outerBackupName(j)
	if x.Docker.InnerContainer != name || j.Phase != AppStopped || j.PendingStep != DinDOuterActivated {
		return errors.New("DIND_OUTER_CUTOVER_NOT_AUTHORIZED")
	}
	image, err := inspectPreparedDinDImage(ctx, x.Docker, j.TargetRelease)
	if err != nil || image != j.DinDImageID {
		return errors.New("DIND_OUTER_PINNED_IMAGE_CHANGED")
	}
	current, exists, err := lookupOuter(ctx, x.Docker, name)
	if err != nil {
		return err
	}
	old, backExists, err := lookupOuter(ctx, x.Docker, backup)
	if err != nil {
		return err
	}
	if !backExists {
		if !exists || current.ID != j.DinDOriginalID {
			return errors.New("DIND_ORIGINAL_CONTAINER_UNEXPECTED")
		}
		if _, err = outerRunArgs(j, current); err != nil {
			return err
		}
		if current.State.Running {
			if snap.DaemonID != j.EngineID || !stopped(snap) {
				return errors.New("DIND_OUTER_MIGRATION_REQUIRES_STOPPED_INNER_CONTAINERS")
			}
			stopCLI := x.Docker
			stopCLI.Timeout = 150 * time.Second
			if _, err = stopCLI.RunHost(ctx, "stop", "--time", "120", current.ID); err != nil {
				return err
			}
		}
		if _, err = x.Docker.RunHost(ctx, "rename", current.ID, backup); err != nil {
			return err
		}
		old, err = getDinDOuter(ctx, x.Docker, backup)
		if err != nil {
			return err
		}
		exists = false
	}
	if old.ID != j.DinDOriginalID || old.Name != "/"+backup || old.State.Running {
		return errors.New("DIND_ORIGINAL_CONTAINER_UNEXPECTED")
	}
	old.Name = "/" + name // validate all original security and mount invariants
	args, err := outerRunArgs(j, old)
	if err != nil {
		return err
	}
	outerCLI := x.Docker
	outerCLI.Timeout = 3 * time.Minute
	if !exists {
		if _, err = outerCLI.RunHost(ctx, args...); err != nil {
			return fmt.Errorf("DIND_OUTER_RECREATE_FAILED: %w", err)
		}
	} else {
		if current.ID == old.ID || current.ImageID != j.DinDImageID || verifyDinDOuterIdentity(current, j.InstanceID) != nil || !sameOuterConfigForJournal(j, old, current) {
			return errors.New("DIND_REPLACEMENT_IDENTITY_CHANGED")
		}
		if !current.State.Running {
			if _, err = outerCLI.RunHost(ctx, "start", current.ID); err != nil {
				return err
			}
		}
	}
	for attempt := 0; attempt < 60; attempt++ {
		got, e := x.Docker.Daemon(ctx)
		if e == nil && got == j.EngineID {
			valid, e := x.inspectDinDOuter(ctx, j)
			if e != nil {
				return e
			}
			if !valid {
				return errors.New("DIND_OUTER_MIGRATION_UNVERIFIED")
			}
			pinned, e := x.pinnedSnapshot(ctx, j)
			if e != nil {
				return e
			}
			if !stopped(pinned) {
				return errors.New("DIND_CUTOVER_REQUIRES_STOPPED_INNER_CONTAINERS")
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	return errors.New("DIND_DAEMON_IDENTITY_OR_READINESS_FAILED")
}

// Recover the carrier before engine selection; selection requires a running
// carrier and therefore cannot be the first step after a stopped/renamed one.
func RecoverPendingDinDOuter(ctx context.Context, reg instances.Registry, cli engine.Client, id, operation, daemon string) error {
	store := JournalStore{Registry: reg, InstanceID: id}
	j, err := store.Read()
	if err != nil {
		return err
	}
	if j.EngineID != daemon || (operation != "" && j.OperationID != operation) {
		return errors.New("RECOVERY_TRANSACTION_IDENTITY_CHANGED")
	}
	if j.PendingStep != DinDOuterActivated {
		return nil
	}
	if j.DinDImageID == "" || j.Phase != AppStopped || cli.InnerContainer != "" {
		return errors.New("DIND_OUTER_RECOVERY_PROOF_MISSING")
	}
	unlock, err := lockUpdateProcess(store)
	if err != nil {
		return err
	}
	defer unlock()
	current, err := store.Read()
	if err != nil {
		return err
	}
	if current.OperationID != j.OperationID || current.EngineID != j.EngineID || current.PendingStep != j.PendingStep {
		return errors.New("RECOVERY_TRANSACTION_IDENTITY_CHANGED")
	}
	j = current
	if _, err = recoveryDeploymentRoot(reg.Home, j); err != nil {
		return err
	}
	cli.InnerContainer = "nelvi-dind-" + id
	x := LiveUpdate{Registry: reg, Docker: cli}
	var snap engine.Snapshot
	old, exists, err := lookupOuter(ctx, cli, cli.InnerContainer)
	if err != nil {
		return err
	}
	if exists && old.ID == j.DinDOriginalID && old.State.Running {
		snap, err = x.pinnedSnapshot(ctx, j)
		if err != nil {
			return err
		}
	}
	return x.migrateDinDOuter(ctx, j, snap)
}

func (x LiveUpdate) smokeDinDTerminal(ctx context.Context, j DurableJournal) error {
	if j.DinDImageID == "" {
		return nil
	}
	cli := x.Docker
	cli.Timeout = 60 * time.Second
	image, shell := "nelvi-terminal-runtime:"+j.TargetRelease, "/bin/bash"
	if j.TerminalRuntimeDisabled {
		image, shell = j.ControllerImageID, "/bin/sh"
	}
	_, err := cli.Run(ctx, "run", "--rm", "--network=none", "--read-only", "--memory=64m", "--cpus=0.1", "--pids-limit=16",
		"--user=65532:65532", "--entrypoint="+shell, image, "-c", "exit 0")
	if err != nil {
		return fmt.Errorf("DIND_CGROUP_LIMITED_TERMINAL_PROBE_FAILED: %w", err)
	}
	return nil
}

func isDinD(inst instances.Instance) bool { return inst.Engine == "dind" }

// The limited-container smoke test is an effectful Docker operation. Its
// successful observation is durably recorded; inspection never re-runs it.
type dindProbeEvidence struct {
	Operation  string `json:"operation"`
	ImageID    string `json:"imageId"`
	OriginalID string `json:"originalId"`
	DaemonID   string `json:"daemonId"`
	Target     string `json:"target"`
}

func dindProbeFile(store JournalStore) (string, error) {
	dir, err := store.lockDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "dind-cgroup-probe.json"), nil
}
func (x LiveUpdate) recordDinDProbe(j DurableJournal) error {
	store := JournalStore{Registry: x.Registry, InstanceID: j.InstanceID}
	path, err := dindProbeFile(store)
	if err != nil {
		return err
	}
	doc := dindProbeEvidence{j.OperationID, j.DinDImageID, j.DinDOriginalID, j.EngineID, j.TargetRelease}
	raw, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	return publishExclusiveProof(path, raw)
}
func (x LiveUpdate) dinDProbeRecorded(j DurableJournal) (bool, error) {
	if j.DinDImageID == "" {
		return true, nil
	}
	path, err := dindProbeFile(JournalStore{Registry: x.Registry, InstanceID: j.InstanceID})
	if err != nil {
		return false, err
	}
	raw, err := hostpath.SafeFile(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var doc dindProbeEvidence
	if json.Unmarshal(raw, &doc) != nil {
		return false, errors.New("DIND_CGROUP_PROBE_EVIDENCE_INVALID")
	}
	if doc != (dindProbeEvidence{j.OperationID, j.DinDImageID, j.DinDOriginalID, j.EngineID, j.TargetRelease}) {
		return false, errors.New("DIND_CGROUP_PROBE_EVIDENCE_MISMATCH")
	}
	return true, nil
}

// A non-nil preparation proof also represents the verified no-replacement case.
// A scheduled transaction never builds a new outer image after maintenance.
type preparedDinDOuter struct{ image, original string }

func verifyPreparedOuter(ctx context.Context, cli engine.Client, instance, target string, p preparedDinDOuter) error {
	if cli.InnerContainer != "nelvi-dind-"+instance {
		return errors.New("DIND_INSTANCE_CHANGED")
	}
	old, err := getDinDOuter(ctx, cli, cli.InnerContainer)
	if err != nil || !old.State.Running || verifyDinDOuterIdentity(old, instance) != nil || hasOuterEgressMount(old) {
		return errors.New("DIND_OUTER_PREPARATION_IDENTITY_CHANGED")
	}
	if p.image == "" && p.original == "" {
		if !dinDGuardMatchesRelease(old) {
			return errors.New("DIND_OUTER_PREPARATION_REQUIRED")
		}
		return nil
	}
	if !dockerImageDigest.MatchString(p.image) || old.ID != p.original {
		return errors.New("DIND_OUTER_PREPARATION_IDENTITY_CHANGED")
	}
	image, err := inspectPreparedDinDImage(ctx, cli, target)
	if err != nil || image != p.image {
		return errors.New("DIND_OUTER_RELEASE_IMAGE_CHANGED_AFTER_BUILD")
	}
	return nil
}

// VerifyPublishedWorkspace uses the actual published local ports, not a
// client-supplied scope header or the static frontend readiness endpoint.
func VerifyPublishedWorkspace(ctx context.Context, config instances.SystemConfiguration) error {
	if err := config.Validate(); err != nil {
		return err
	}
	u, err := url.Parse(config.PublicOrigin)
	if err != nil {
		return err
	}
	transport := &http.Transport{Proxy: nil}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	probe := func(port int, host, scope string, status int) error {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort("127.0.0.1", strconv.Itoa(port))+"/_nelvi/distribution/branding", nil)
		if err != nil {
			return err
		}
		request.Host = host
		response, err := client.Do(request)
		if err != nil {
			return fmt.Errorf("WORKSPACE_INGRESS_UNREACHABLE: %w", err)
		}
		defer response.Body.Close()
		if response.StatusCode != status || (scope != "" && response.Header.Get("X-Nelvi-Workspace-Access") != scope) {
			return fmt.Errorf("WORKSPACE_WRONG_INGRESS: port=%d HTTP %d", port, response.StatusCode)
		}
		return nil
	}
	scope := "basic"
	if config.AdminWorkspace {
		scope = "admin"
	} else if config.Edition == "" {
		scope = "legacy"
	}
	if err = probe(config.WorkspacePort, u.Host, scope, http.StatusOK); err != nil {
		return err
	}
	if config.AdminWorkspace {
		if err = probe(config.ConsumerPort, "nelvi-consumer-readiness.invalid", "", http.StatusMisdirectedRequest); err != nil {
			return err
		}
	}
	if config.ComposeEnabled {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort("127.0.0.1", strconv.Itoa(config.ComposePort))+"/_nelvi/compose/readyz", nil)
		if err != nil {
			return err
		}
		response, err := client.Do(request)
		if err != nil {
			return fmt.Errorf("COMPOSE_INGRESS_UNREACHABLE: %w", err)
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusOK {
			return fmt.Errorf("COMPOSE_INGRESS_NOT_READY: HTTP %d", response.StatusCode)
		}
	}
	return nil
}

// PrepareInstallCarrierImage shares the existing immutable outer image contract.
// A present canonical tag is checked rather than overwritten on retry.
func PrepareInstallCarrierImage(ctx context.Context, reg instances.Registry, cli engine.Client, root, release string) (string, error) {
	tag := "nelvi-dind-engine:" + release
	rows, err := cli.RunHost(ctx, "image", "ls", "--filter", "reference="+tag, "--format", "{{.Repository}}:{{.Tag}}")
	if err != nil {
		return "", err
	}
	for _, row := range strings.Fields(rows) {
		if row == tag {
			return inspectPreparedDinDImage(ctx, cli, release)
		}
	}
	c := cli
	c.Timeout = 20 * time.Minute
	daemon, err := cli.DaemonHost(ctx)
	if err != nil {
		return "", err
	}
	proof, err := recordPreparationImage(ctx, reg, cli, preparationImage{Instance: strings.TrimPrefix(cli.InnerContainer, "nelvi-dind-"), Scope: "outer", Daemon: daemon, Repo: "nelvi-dind-engine", Release: release})
	if err != nil {
		return "", err
	}
	args := []string{"build", "--quiet", "-t", proof.buildTag(), "--build-arg", "NELVI_VERSION=" + release, "-f", filepath.Join(root, "docker", "dind", "Dockerfile")}
	args = append(args, proof.labels()...)
	args = append(args, root)
	if _, err := c.RunHost(ctx, args...); err != nil {
		return "", err
	}
	if err = proof.publish(ctx, cli); err != nil {
		return "", err
	}
	return inspectPreparedDinDImage(ctx, cli, release)
}

// VerifyInstallCarrierImage checks the original immutable image, not its mutable tag.
func VerifyInstallCarrierImage(ctx context.Context, cli engine.Client, release, id string) error {
	actual, err := inspectPreparedDinDImageRef(ctx, cli, release, id)
	if err != nil {
		return err
	}
	if actual != id {
		return errors.New("INSTALL_CARRIER_IMAGE_CHANGED")
	}
	return nil
}

// VerifyInstallCarrier extends the existing carrier authority with the
// operation-specific label, image, publication and host config bind proofs.
func VerifyInstallCarrier(ctx context.Context, cli engine.Client, inst instances.Instance, configDir, operation, id, image string) (bool, error) {
	outer, err := getDinDOuter(ctx, cli, cli.InnerContainer)
	if err != nil {
		return false, err
	}
	if inst.Configuration == nil || verifyDinDOuterIdentity(outer, inst.ID) != nil || outer.ID != id || outer.ImageID != image || outer.Config.Labels["org.nelvi.install-operation"] != operation || verifyOuterPublications(outer, *inst.Configuration) != nil {
		return false, errors.New("INSTALL_CARRIER_IDENTITY_CHANGED")
	}
	count := 0
	for _, m := range outer.Mounts {
		if m.Destination == "/opt/nelvi/host/instances/"+inst.ID+"/config" {
			if m.Source != configDir && !(strings.HasPrefix(configDir, "/Users/") && m.Source == "/host_mnt"+configDir) {
				return false, errors.New("INSTALL_CARRIER_CONFIG_MOUNT_CHANGED")
			}
			count++
		}
	}
	if count != 1 {
		return false, errors.New("INSTALL_CARRIER_CONFIG_MOUNT_MISSING")
	}
	return outer.State.Running, nil
}
