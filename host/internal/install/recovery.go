package install

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/instances"
	"nelvi.host/internal/update"
)

const installOperationLabel = "org.nelvi.install-operation"

var installOperationPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
var installImagePattern = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

type installPreparation struct {
	InstallStep, InstallOperation, OuterDaemonID, DaemonID, OuterImageID, OuterContainerID                               string
	CoreRuntimeImageID, FrontendRuntimeImageID, ServiceRuntimeImageID, ControllerImageID, NativeImageID, TerminalImageID string
	NativeMountPlan                                                                                                      *update.NativeV2MountPlan
	NativeProject                                                                                                        *engine.Snapshot
	NativeWriterRecovery                                                                                                 map[string]string
	ProjectRecovery                                                                                                      map[string]string
	ProjectVolumes                                                                                                       map[string]installProjectVolume
	NativeEgressGID                                                                                                      uint32
}

func readInstallPreparation(path string) (installPreparation, error) {
	var proof installPreparation
	raw, err := hostpath.SafeFile(path)
	if err != nil {
		return proof, err
	}
	if json.Unmarshal(raw, &proof) != nil || !installOperationPattern.MatchString(proof.InstallOperation) || proof.OuterDaemonID == "" {
		return proof, errors.New("INSTALL_RECOVERY_PREPARATION_INVALID")
	}
	return proof, nil
}

// The carrier and its volumes carry the same operation identity as the durable
// launch record. Never adopt a resource just because its name matches.
func ensureInstallCarrier(ctx context.Context, reg instances.Registry, r dindRunner, inst instances.Instance, launch map[string]any, report func(string)) (string, error) {
	path := filepath.Join(r.base, "deployment", "launch.json")
	proof, err := readInstallPreparation(path)
	if err != nil {
		return "", err
	}
	cli := engine.Client{Context: r.context, InnerContainer: r.outer}
	checkHost := func() error {
		actual, e := cli.DaemonHost(ctx)
		if e != nil {
			return e
		}
		if actual != proof.OuterDaemonID {
			return errors.New("INSTALL_RECOVERY_OUTER_DAEMON_CHANGED")
		}
		return nil
	}
	if err = checkHost(); err != nil {
		return "", err
	}
	if inst.Configuration == nil {
		return "", errors.New("INSTALL_CONFIGURATION_MISSING")
	}
	if proof.InstallStep != "carrier" && (proof.DaemonID == "" || proof.OuterContainerID == "" || !installImagePattern.MatchString(proof.OuterImageID)) {
		return "", errors.New("INSTALL_RECOVERY_CARRIER_PROOF_MISSING")
	}
	found, err := r.run(ctx, time.Minute, "ps", "-aq", "--no-trunc", "--filter", "name=^/"+r.outer+"$", "--format", "{{.ID}}")
	if err != nil {
		return "", err
	}
	if found != "" && !installOperationPattern.MatchString(found) {
		return "", errors.New("INSTALL_CARRIER_AMBIGUOUS")
	}
	if proof.OuterContainerID != "" && found != proof.OuterContainerID {
		return "", errors.New("INSTALL_RECOVERY_CARRIER_CHANGED")
	}
	if proof.DaemonID != "" && found == "" {
		return "", errors.New("INSTALL_RECOVERY_CARRIER_MISSING")
	}
	if found != "" && proof.OuterImageID == "" {
		return "", errors.New("INSTALL_RECOVERY_CARRIER_IMAGE_MISSING")
	}
	if proof.OuterImageID != "" && !installImagePattern.MatchString(proof.OuterImageID) {
		return "", errors.New("INSTALL_RECOVERY_CARRIER_IMAGE_INVALID")
	}
	if proof.OuterImageID == "" {
		report("Eigene DinD-Engine vorbereiten")
		image, e := update.PrepareInstallCarrierImage(ctx, reg, cli, r.root, inst.SelectedRelease)
		if e != nil {
			return "", e
		}
		proof.OuterImageID = image
		launch["outerImageId"] = image
		if e = persistInstallLaunch(path, launch); e != nil {
			return "", e
		}
	}
	if err = checkHost(); err != nil {
		return "", err
	}
	if err = update.VerifyInstallCarrierImage(ctx, cli, inst.SelectedRelease, proof.OuterImageID); err != nil {
		return "", err
	}
	for _, part := range []string{"engine-data", "installation-data"} {
		name := r.outer + "-" + part
		rows, e := r.run(ctx, time.Minute, "volume", "ls", "--filter", "name="+name, "--format", "{{.Name}}")
		if e != nil {
			return "", e
		}
		exists := false
		for _, row := range strings.Fields(rows) {
			if row == name {
				exists = true
			}
		}
		if !exists {
			if found != "" || proof.InstallStep != "carrier" {
				return "", errors.New("INSTALL_RECOVERY_VOLUME_MISSING")
			}
			if e = checkHost(); e != nil {
				return "", e
			}
			if _, e = r.run(ctx, time.Minute, "volume", "create", "--driver", "local", "--label", "org.nelvi.instance="+inst.ID, "--label", installOperationLabel+"="+proof.InstallOperation, name); e != nil {
				return "", e
			}
		}
		raw, e := r.run(ctx, time.Minute, "volume", "inspect", name)
		if e != nil {
			return "", e
		}
		var vols []struct {
			Name, Driver, Scope string
			Labels, Options     map[string]string
		}
		if json.Unmarshal([]byte(raw), &vols) != nil || len(vols) != 1 || vols[0].Name != name || vols[0].Driver != "local" || vols[0].Scope != "local" || len(vols[0].Options) != 0 || vols[0].Labels["org.nelvi.instance"] != inst.ID || vols[0].Labels[installOperationLabel] != proof.InstallOperation {
			return "", errors.New("INSTALL_RECOVERY_VOLUME_OWNERSHIP_CHANGED")
		}
		users, e := r.run(ctx, time.Minute, "ps", "-aq", "--no-trunc", "--filter", "volume="+name, "--format", "{{.ID}}")
		if e != nil {
			return "", e
		}
		if users != found {
			return "", errors.New("INSTALL_RECOVERY_VOLUME_CONSUMER_CHANGED")
		}
	}
	if found == "" {
		if err = checkHost(); err != nil {
			return "", err
		}
		args := []string{"run", "-d", "--privileged", "--cgroupns=private", "--restart", "unless-stopped", "--name", r.outer,
			"--label", "org.nelvi.dind=true", "--label", "org.nelvi.instance=" + inst.ID, "--label", "org.nelvi.managed=true", "--label", installOperationLabel + "=" + proof.InstallOperation,
			"-v", r.outer + "-engine-data:/var/lib/docker", "-v", r.outer + "-installation-data:/opt/nelvi",
			"--mount", "type=bind,src=" + filepath.Join(r.base, "config") + ",dst=/opt/nelvi/host/instances/" + inst.ID + "/config,readonly"}
		for _, publication := range inst.Configuration.OuterPublications() {
			args = append(args, "--publish", publication.DockerArgument())
		}
		args = append(args, proof.OuterImageID)
		if _, err = r.run(ctx, 2*time.Minute, args...); err != nil {
			return "", err
		}
		found, err = r.run(ctx, time.Minute, "ps", "-aq", "--no-trunc", "--filter", "name=^/"+r.outer+"$", "--format", "{{.ID}}")
		if err != nil {
			return "", err
		}
		if !installOperationPattern.MatchString(found) {
			return "", errors.New("INSTALL_CARRIER_UNVERIFIED")
		}
	}
	if err = checkHost(); err != nil {
		return "", err
	}
	running, err := update.VerifyInstallCarrier(ctx, cli, inst, filepath.Join(r.base, "config"), proof.InstallOperation, found, proof.OuterImageID)
	if err != nil {
		return "", err
	}
	if proof.OuterContainerID == "" {
		launch["outerContainerId"] = found
		if err = persistInstallLaunch(path, launch); err != nil {
			return "", err
		}
	}
	if !running {
		if _, err = r.run(ctx, time.Minute, "start", found); err != nil {
			return "", err
		}
	}
	if err = r.wait(ctx); err != nil {
		return "", err
	}
	if err = checkHost(); err != nil {
		return "", err
	}
	if running, err = update.VerifyInstallCarrier(ctx, cli, inst, filepath.Join(r.base, "config"), proof.InstallOperation, found, proof.OuterImageID); err != nil || !running {
		return "", errors.New("INSTALL_RECOVERY_CARRIER_UNVERIFIED")
	}
	daemon, err := cli.Daemon(ctx)
	if err != nil {
		return "", err
	}
	if proof.DaemonID != "" && proof.DaemonID != daemon {
		return "", errors.New("INSTALL_RECOVERY_DAEMON_CHANGED")
	}
	if proof.InstallStep == "carrier" {
		launch["daemonId"] = daemon
		launch["installStep"] = "prepare"
		if err = persistInstallLaunch(path, launch); err != nil {
			return "", err
		}
	}
	return daemon, nil
}

// A retry may see a partial Compose graph. Only the exact selected services
// can be resumed and existing containers are never recreated by this step.
func verifyPartialInstallProject(ctx context.Context, r dindRunner, inst instances.Instance, proof installPreparation, definition installProjectDefinition) error {
	if proof.InstallStep != "compose" || proof.NativeMountPlan == nil || proof.NativeEgressGID != r.egressGID {
		return errors.New("INSTALL_RECOVERY_COMPOSE_PROOF_INVALID")
	}
	cli := engine.Client{Context: r.context, InnerContainer: r.outer}
	if daemon, e := cli.Daemon(ctx); e != nil || daemon != proof.DaemonID {
		return errors.New("INSTALL_RECOVERY_DAEMON_CHANGED")
	}
	allowed := map[string]bool{}
	for _, svc := range r.initialProjectServices {
		if _, ok := definition.Services[svc]; !ok || !recoverableInstallService(svc) {
			return errors.New("INSTALL_PROJECT_SERVICE_INVALID")
		}
		allowed[svc] = true
	}
	if err := verifyInitialProjectVolumes(ctx, cli, definition, inst.DockerProject, proof.InstallOperation); err != nil {
		return err
	}
	rows, e := cli.Project(ctx, inst.DockerProject)
	if e != nil {
		return e
	}
	seen := map[string]bool{}
	for _, c := range rows {
		labels := c.Config.Labels
		svc := labels["com.docker.compose.service"]
		if !allowed[svc] || seen[svc] || labels[installOperationLabel] != proof.InstallOperation || c.State.Running || c.State.Status != "created" || labels["org.nelvi.instance"] != inst.ID || labels["org.nelvi.managed"] != "true" || c.Name != "/"+inst.DockerProject+"-"+svc+"-1" {
			return errors.New("INSTALL_RECOVERY_FOREIGN_PROJECT_CONTAINER")
		}
		seen[svc] = true
		want := ""
		switch svc {
		case "nelvi-core":
			want = proof.CoreRuntimeImageID
		case "nelvi-frontend":
			want = proof.FrontendRuntimeImageID
		case "nelvi-service-controller":
			want = proof.ControllerImageID
		case "nelvi-file-service", "nelvi-compose", "nelvi-metrics-agent", "nelvi-docker-read-proxy":
			want = proof.ServiceRuntimeImageID
		}
		if planned := definition.Services[svc].Image; planned == "" || c.Config.Image != planned {
			return fmt.Errorf("INSTALL_RECOVERY_PROJECT_IMAGE_REFERENCE_CHANGED: %s", svc)
		}
		if want == "" {
			want, e = cli.Run(ctx, "image", "inspect", "--format", "{{.Id}}", definition.Services[svc].Image)
			if e != nil {
				return e
			}
		}
		if !installImagePattern.MatchString(want) || c.Image != want {
			return fmt.Errorf("INSTALL_RECOVERY_PROJECT_IMAGE_CHANGED: %s", svc)
		}
		if svc == "nelvi-core" || svc == "nelvi-frontend" || svc == "nelvi-service-controller" {
			for target, source := range map[string]string{"/nelvi/releases": "/opt/nelvi/host/shared/releases", "/nelvi/instance/runtime": "/opt/nelvi/host/instances/" + inst.ID + "/runtime"} {
				matches := 0
				for _, m := range c.Mounts {
					if m.Destination == target && m.Source == source && m.Type == "bind" && !m.RW {
						matches++
					}
				}
				if matches != 1 {
					return errors.New("INSTALL_RECOVERY_PROJECT_MOUNT_CHANGED")
				}
			}
		}
	}
	return nil
}

// The snapshot is captured before starting native writers. Reconciliation may
// replace only the controller; every other container and mount stays pinned.
func verifyNativeInstallProject(proof installPreparation, current engine.Snapshot, inst instances.Instance, allowControllerMissing bool) error {
	original := proof.NativeProject
	if inst.Configuration == nil || original == nil || original.Schema != "nelvi.host-container-evidence/v1" || current.Schema != original.Schema || original.Instance != inst.ID || current.Instance != inst.ID || original.Project != inst.DockerProject || current.Project != original.Project || original.DaemonID != proof.DaemonID || current.DaemonID != original.DaemonID {
		return errors.New("INSTALL_NATIVE_PROJECT_PROOF_INVALID")
	}
	before := map[string]engine.ContainerEvidence{}
	for _, c := range original.Containers {
		if c.Service == "" || !installOperationPattern.MatchString(c.ID) || !installImagePattern.MatchString(c.ImageID) || before[c.Service].ID != "" {
			return errors.New("INSTALL_NATIVE_PROJECT_PROOF_INVALID")
		}
		before[c.Service] = c
	}
	controller, found := before["nelvi-service-controller"]
	if !found || before["nelvi-core"].ImageID != proof.CoreRuntimeImageID || before["nelvi-frontend"].ImageID != proof.FrontendRuntimeImageID || controller.ImageID != proof.ControllerImageID || controller.Image != update.ControllerRuntimeTag {
		return errors.New("INSTALL_NATIVE_PROJECT_PROOF_INVALID")
	}
	for _, c := range current.Containers {
		old, exists := before[c.Service]
		if !exists || c.Component != old.Component || c.Image != old.Image || c.ImageID != old.ImageID || !slices.Equal(c.Mounts, old.Mounts) {
			return fmt.Errorf("INSTALL_NATIVE_PROJECT_IDENTITY_CHANGED: %s", c.Service)
		}
		if c.ID != old.ID && (c.Service != "nelvi-service-controller" || proof.InstallStep != "controller" || inst.Configuration.NativeRuntimeDisabled) {
			return fmt.Errorf("INSTALL_NATIVE_PROJECT_CONTAINER_CHANGED: %s", c.Service)
		}
		delete(before, c.Service)
	}
	if allowControllerMissing {
		delete(before, "nelvi-service-controller")
	}
	if len(before) != 0 {
		return errors.New("INSTALL_NATIVE_PROJECT_CONTAINER_MISSING")
	}
	return nil
}

// A resumed Compose graph must not create missing services. Both the persisted
// project snapshot and the verified release's actual selected graph must agree.
func verifyInstallSelectedServices(snapshot engine.Snapshot, selected string) error {
	want := strings.Fields(selected)
	slices.Sort(want)
	have := make([]string, 0, len(snapshot.Containers))
	for _, c := range snapshot.Containers {
		have = append(have, c.Service)
	}
	slices.Sort(have)
	if !slices.Equal(want, have) {
		return errors.New("INSTALL_RECOVERY_SERVICE_GRAPH_CHANGED")
	}
	return nil
}
