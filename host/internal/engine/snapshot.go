package engine

import (
	"context"
	"errors"
	"fmt"
	"nelvi.host/internal/instances"
	"sort"
)

var updateServices = map[string]bool{
	"nelvi-core": true, "nelvi-frontend": true, "nelvi-compose": true,
	"nelvi-file-service": true, "nelvi-metrics-agent": true,
	"nelvi-service-controller": true, "nelvi-docker-read-proxy": true,
}

// ContainerEvidence is the exact identity a future updater must preserve
// through stop/restart, including database and object storage mount identity.
type ContainerEvidence struct {
	ID        string  `json:"id"`
	Service   string  `json:"service"`
	Component string  `json:"component,omitempty"`
	Running   bool    `json:"running"`
	Image     string  `json:"image"`
	ImageID   string  `json:"imageId,omitempty"`
	Mounts    []Mount `json:"mounts"`
}
type Snapshot struct {
	Schema      string              `json:"schema"`
	Instance    string              `json:"instance"`
	DaemonID    string              `json:"daemonId"`
	Project     string              `json:"project"`
	Containers  []ContainerEvidence `json:"containers"`
	AppServices []Service           `json:"appServices"`
}

// Legacy Compose deployments did not label these two services as Nelvi-managed.
// Accept them only when both labels are absent and their Docker container name
// identifies the precise service inside the already audited instance project.
func knownUnlabeledLegacyService(owner Ownership, c Container) bool {
	service := c.Config.Labels["com.docker.compose.service"]
	component := ""
	switch service {
	case "object-store-init":
		component = "object-store-init"
	case "nelvi-docker-read-proxy":
		component = "docker-read-proxy"
	default:
		return false
	}
	labels := c.Config.Labels
	return labels["com.docker.compose.project"] == owner.Project &&
		labels["org.nelvi.instance"] == "" && labels["org.nelvi.managed"] == "" &&
		(labels["org.nelvi.component"] == "" || labels["org.nelvi.component"] == component) &&
		c.Name == "/"+owner.Project+"-"+service+"-1"
}

// BuildSnapshot checks the exact instance identity before any update can
// stop a service. Only the two explicitly recognized legacy services may lack
// Nelvi ownership labels; unrelated or conflicting containers remain blocked.
func BuildSnapshot(owner Ownership, containers []Container) (Snapshot, error) {
	return buildSnapshot(owner, containers, false, false)
}
func buildSnapshot(owner Ownership, containers []Container, missingCore, missingFrontend bool) (Snapshot, error) {
	if !owner.Verified || !owner.ReadOnly || owner.Instance == "" || owner.DaemonID == "" || owner.Project == "" {
		return Snapshot{}, errors.New("OWNER_NOT_VERIFIED")
	}
	out := Snapshot{Schema: "nelvi.host-container-evidence/v1", Instance: owner.Instance, DaemonID: owner.DaemonID, Project: owner.Project, Containers: []ContainerEvidence{}, AppServices: []Service{}}
	seen := map[string]bool{}
	for _, c := range containers {
		labels := c.Config.Labels
		if labels["com.docker.compose.project"] != owner.Project ||
			((labels["org.nelvi.instance"] != owner.Instance || labels["org.nelvi.managed"] != "true") && !knownUnlabeledLegacyService(owner, c)) {
			return Snapshot{}, errors.New("FOREIGN_OR_UNLABELED_CONTAINER")
		}
		svc := labels["com.docker.compose.service"]
		if svc == "" || c.ID == "" || seen[svc] || seen[c.ID] {
			return Snapshot{}, errors.New("AMBIGUOUS_CONTAINER_INVENTORY")
		}
		seen[svc] = true
		seen[c.ID] = true
		mountcopy := append([]Mount(nil), c.Mounts...)
		sort.Slice(mountcopy, func(i, j int) bool { return mountcopy[i].Destination < mountcopy[j].Destination })
		for i, m := range mountcopy {
			if m.Type != "bind" && m.Type != "volume" && m.Type != "tmpfs" {
				return Snapshot{}, fmt.Errorf("UNRECOGNIZED_MOUNT_TYPE: %s", m.Type)
			}
			if m.Destination == "" || (i > 0 && mountcopy[i-1].Destination == m.Destination) {
				return Snapshot{}, errors.New("AMBIGUOUS_MOUNT_INVENTORY")
			}
			if m.Type == "volume" && m.Name == "" {
				return Snapshot{}, errors.New("MISSING_VOLUME_IDENTITY")
			}
		}
		out.Containers = append(out.Containers, ContainerEvidence{ID: c.ID, Service: svc, Component: labels["org.nelvi.component"], Running: c.State.Running, Image: c.Config.Image, ImageID: c.Image, Mounts: mountcopy})
		if updateServices[svc] {
			out.AppServices = append(out.AppServices, Service{Name: svc, ID: c.ID, Running: c.State.Running})
		}
	}
	if (!seen["nelvi-core"] && !missingCore) || (!seen["nelvi-frontend"] && !missingFrontend) {
		return Snapshot{}, errors.New("MISSING_CORE_OR_FRONTEND")
	}
	for _, component := range []string{"core", "frontend"} {
		if (component == "core" && missingCore && !seen["nelvi-core"]) || (component == "frontend" && missingFrontend && !seen["nelvi-frontend"]) {
			continue
		}
		found := false
		for _, c := range out.Containers {
			if c.Component != component {
				continue
			}
			for _, verified := range owner.Observed {
				if verified.Name == component && verified.ID == c.ID && verified.Running == c.Running {
					found = true
				}
			}
		}
		if !found {
			return Snapshot{}, errors.New("OWNER_CONTAINER_ID_CHANGED")
		}
	}
	sort.Slice(out.Containers, func(i, j int) bool { return out.Containers[i].Service < out.Containers[j].Service })
	sort.Slice(out.AppServices, func(i, j int) bool { return out.AppServices[i].Name < out.AppServices[j].Name })
	return out, nil
}

// SameIdentities ensures the same release cutover reuses all containers and
// persistent mount sources. Container running states may legitimately change.
func (before Snapshot) SameIdentities(after Snapshot) error {
	if before.Schema != "nelvi.host-container-evidence/v1" || before.Instance != after.Instance || before.DaemonID != after.DaemonID || before.Project != after.Project || len(before.Containers) != len(after.Containers) {
		return errors.New("DOCKER_OWNERSHIP_CHANGED")
	}
	for i, c := range before.Containers {
		x := after.Containers[i]
		if c.ID != x.ID || c.Service != x.Service || c.Component != x.Component || c.Image != x.Image || len(c.Mounts) != len(x.Mounts) {
			return errors.New("CONTAINER_IDENTITY_CHANGED")
		}
		for j, m := range c.Mounts {
			n := x.Mounts[j]
			if m.Type != n.Type || m.Source != n.Source || m.Name != n.Name || m.Destination != n.Destination || m.RW != n.RW {
				return errors.New("PERSISTENT_MOUNT_CHANGED")
			}
		}
	}
	return nil
}

// SnapshotProject provides a read-only proof of Docker ownership, container
// and volume identities and checks that the daemon did not change during read.
func (c Client) SnapshotProject(ctx context.Context, home string, inst instances.Instance) (Snapshot, error) {
	return c.snapshotProject(ctx, home, inst, false, false, "")
}

// SnapshotDuringCoreReplacement is used only while a durable update journal
// authorizes replacement of the stopped Core. The caller must verify the
// complete remaining inventory and the target image against that journal.
func (c Client) SnapshotDuringCoreReplacement(ctx context.Context, home string, inst instances.Instance) (Snapshot, error) {
	return c.snapshotProject(ctx, home, inst, true, false, "")
}

// SnapshotDuringLauncherReplacement allows only the journal-planned frontend
// generation and temporary absence of explicitly replacing stopped launchers.
// The updater must verify all container IDs, image IDs and mount inventories.
func (c Client) SnapshotDuringLauncherReplacement(ctx context.Context, home string, inst instances.Instance, missingCore, missingFrontend bool, frontendCandidate string) (Snapshot, error) {
	return c.snapshotProject(ctx, home, inst, missingCore, missingFrontend, frontendCandidate)
}
func (c Client) snapshotProject(ctx context.Context, home string, inst instances.Instance, missingCore, missingFrontend bool, frontendCandidate string) (Snapshot, error) {
	owner, err := c.audit(ctx, home, inst, false, missingCore, missingFrontend, frontendCandidate)
	if err != nil {
		return Snapshot{}, err
	}
	containers, err := c.Project(ctx, owner.Project)
	if err != nil {
		return Snapshot{}, err
	}
	proof, err := buildSnapshot(owner, containers, missingCore, missingFrontend)
	if err != nil {
		return Snapshot{}, err
	}
	current, err := c.Daemon(ctx)
	if err != nil || current != owner.DaemonID {
		return Snapshot{}, errors.New("DOCKER_ENGINE_CHANGED")
	}
	return proof, nil
}
