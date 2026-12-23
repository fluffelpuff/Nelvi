package update

import (
	"context"
	"errors"
	"fmt"
	"time"

	"nelvi.host/internal/engine"
)

// DeploymentSnapshot returns the current graph under the caller's existing
// launch or update journal. The activation code never creates containers or
// infers ownership from a service name alone.
type DeploymentSnapshot func(context.Context) (engine.Snapshot, error)

// setDeploymentService is the common actuator for installation, update and
// recovery. The journal-specific snapshot validates the identities and mounts
// before and after each mutation.
func setDeploymentService(ctx context.Context, cli engine.Client, observe DeploymentSnapshot, name string, running bool) error {
	snap, err := observe(ctx)
	if err != nil {
		return err
	}
	c, err := service(snap, name)
	if err != nil {
		return err
	}
	if c.Running == running {
		return nil
	}
	action := "stop"
	if running {
		action = "start"
	}
	cli.Timeout = 90 * time.Second
	if _, err = cli.Run(ctx, action, c.ID); err != nil {
		return err
	}
	after, err := observe(ctx)
	if err != nil {
		return err
	}
	current, err := service(after, name)
	if err != nil || current.ID != c.ID || current.Running != running {
		return fmt.Errorf("SERVICE_POSTCONDITION_FAILED: %s", name)
	}
	return nil
}

// Wait for the Compose dependency conditions on the exact pinned containers.
// A successful one-shot initializer must never be restarted on recovery.
func waitDeploymentDependencies(ctx context.Context, cli engine.Client, observe DeploymentSnapshot, names []string) error {
	bounded, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	for {
		snap, err := observe(bounded)
		if err != nil {
			return err
		}
		var pending string
		for _, name := range names {
			c, err := service(snap, name)
			if err != nil {
				return err
			}
			row, err := cli.Inspect(bounded, c.ID)
			if err != nil {
				return err
			}
			if row.ID != c.ID {
				return errors.New("DEPLOYMENT_DEPENDENCY_IDENTITY_CHANGED")
			}
			if name == "object-store-init" {
				if row.State.Status == "exited" && !row.State.Running {
					if row.State.ExitCode != 0 {
						return errors.New("OBJECT_STORE_INIT_FAILED")
					}
					continue
				}
			} else if serviceStateReady(row, true) {
				continue
			}
			pending = name
			break
		}
		if pending == "" {
			return nil
		}
		select {
		case <-bounded.Done():
			return fmt.Errorf("DEPLOYMENT_DEPENDENCY_NOT_READY: %s: %w", pending, bounded.Err())
		case <-time.After(2 * time.Second):
		}
	}
}

// ActivateDeploymentCore applies the same service ordering and prerequisite
// gates on both entry points. Only a first installation may run the initial
// object-store setup; an update must use the existing successful initializer.
// Native/controller replacement stays under the respective journal authority.
func ActivateDeploymentCore(ctx context.Context, cli engine.Client, observe DeploymentSnapshot, meta Manifest, serviceImage string, firstInstall bool) error {
	if err := startDeploymentCore(ctx, cli, observe, serviceImage, firstInstall); err != nil {
		return err
	}
	if serviceImage != "" {
		return waitDeploymentCoreServices(ctx, cli, observe, meta, serviceImage)
	}
	return nil
}

func startDeploymentCore(ctx context.Context, cli engine.Client, observe DeploymentSnapshot, serviceImage string, firstInstall bool) error {
	for _, name := range []string{"postgres", "redis", "object-store"} {
		if err := setDeploymentService(ctx, cli, observe, name, true); err != nil {
			return err
		}
	}
	if firstInstall {
		snap, err := observe(ctx)
		if err != nil {
			return err
		}
		init, err := service(snap, "object-store-init")
		if err != nil {
			return err
		}
		row, err := cli.Inspect(ctx, init.ID)
		if err != nil {
			return err
		}
		if row.ID != init.ID {
			return errors.New("DEPLOYMENT_DEPENDENCY_IDENTITY_CHANGED")
		}
		if !row.State.Running && !(row.State.Status == "exited" && row.State.ExitCode == 0) {
			// The initializer can exit successfully before a new snapshot is taken.
			if _, err = cli.Run(ctx, "start", init.ID); err != nil {
				return err
			}
		}
	}
	if serviceImage != "" {
		if err := waitDeploymentDependencies(ctx, cli, observe, []string{"postgres", "redis", "object-store-init"}); err != nil {
			return err
		}
		if err := setDeploymentService(ctx, cli, observe, "nelvi-service-controller", true); err != nil {
			return err
		}
		if err := waitDeploymentDependencies(ctx, cli, observe, []string{"nelvi-service-controller"}); err != nil {
			return err
		}
		for _, name := range []string{"nelvi-docker-read-proxy", "nelvi-file-service"} {
			if err := setDeploymentService(ctx, cli, observe, name, true); err != nil {
				return err
			}
		}
		if err := setDeploymentService(ctx, cli, observe, "nelvi-core", true); err != nil {
			return err
		}
		return nil
	}
	return setDeploymentService(ctx, cli, observe, "nelvi-core", true)
}

// ActivateDeploymentWorkspace restores only the authorized selected services.
// During update the Core itself checks internal readiness after handover.
func ActivateDeploymentWorkspace(ctx context.Context, cli engine.Client, observe DeploymentSnapshot) error {
	snap, err := observe(ctx)
	if err != nil {
		return err
	}
	ordered := []string{"nelvi-docker-read-proxy", "nelvi-file-service", "nelvi-service-controller", "nelvi-metrics-agent", "nelvi-compose", "nelvi-frontend"}
	seen := make(map[string]bool, len(ordered))
	for _, name := range ordered {
		seen[name] = true
		c, err := service(snap, name)
		if err != nil || c.Running {
			continue
		}
		if err := setDeploymentService(ctx, cli, observe, name, true); err != nil {
			return err
		}
	}
	for _, c := range snap.Containers {
		if !seen[c.Service] && !isInfrastructure(c.Service) && c.Service != "nelvi-core" && !c.Running {
			if err := setDeploymentService(ctx, cli, observe, c.Service, true); err != nil {
				return err
			}
		}
	}
	return nil
}

// All services in the already authorized project graph are selected. The
// object-store initializer is the only one-shot service; it must stay exited.
func pendingDeploymentService(snap engine.Snapshot) (string, error) {
	var pending string
	for _, c := range snap.Containers {
		if c.Service == "object-store-init" {
			if c.Running {
				return "", errors.New("ORIGINALLY_STOPPED_SERVICE_RESTARTED")
			}
			continue
		}
		if !c.Running && pending == "" {
			pending = c.Service
		}
	}
	return pending, nil
}

// VerifyDeploymentStarted is the final host-side activation gate for install,
// update and reconfiguration. Application readiness remains with the existing
// installation checks or the target Core's post-update work, respectively.
func VerifyDeploymentStarted(ctx context.Context, cli engine.Client, snap engine.Snapshot) error {
	pending, err := pendingDeploymentService(snap)
	if err != nil {
		return err
	}
	if pending != "" {
		return fmt.Errorf("DEPLOYMENT_SERVICE_NOT_RUNNING: %s", pending)
	}
	for _, c := range snap.Containers {
		if c.Service != "object-store-init" {
			continue
		}
		row, err := cli.Inspect(ctx, c.ID)
		if err != nil || row.ID != c.ID || row.State.Running || row.State.Status != "exited" || row.State.ExitCode != 0 {
			return errors.New("OBJECT_STORE_INIT_NOT_COMPLETED")
		}
	}
	return nil
}
