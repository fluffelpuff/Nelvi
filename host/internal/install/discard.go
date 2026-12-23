package install

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/instances"
	"nelvi.host/internal/update"
)

// UnfinishedInstallation describes a registered installation that never
// completed. DataPossible is true once its services may have been started.
type UnfinishedInstallation struct {
	Release      string
	DataPossible bool
}

// FindUnfinishedInstallation reports whether id names such an installation.
func FindUnfinishedInstallation(reg instances.Registry, id string) (UnfinishedInstallation, bool) {
	var out UnfinishedInstallation
	inst, err := reg.Read(id)
	if err != nil || inst.Status != "prepared" || inst.ActiveRelease != nil {
		return out, false
	}
	out.Release = inst.SelectedRelease
	base, err := reg.Dir(id)
	if err != nil {
		return out, false
	}
	var launch struct{ InstallStep string }
	raw, err := hostpath.SafeFile(filepath.Join(base, "deployment", "launch.json"))
	if err == nil {
		err = json.Unmarshal(raw, &launch)
	}
	// No writer starts before the project graph is recorded. An unreadable
	// record must not be treated as proof that nothing ran.
	out.DataPossible = err != nil && !os.IsNotExist(err) || err == nil && !slices.Contains([]string{"carrier", "prepare", "compose"}, launch.InstallStep)
	return out, true
}

func discardCommand(id string) string {
	return "./nelvi.sh instances discard --instance " + id + " --confirm"
}

// replaceUnfinishedInstallation lets a newer package take over an installation
// that never completed. Anything that may hold data needs an explicit consent.
func replaceUnfinishedInstallation(ctx context.Context, reg instances.Registry, p DinDOptions, report func(string)) error {
	found, ok := FindUnfinishedInstallation(reg, p.Instance)
	if !ok {
		return errors.New("INSTANCE_ALREADY_EXISTS")
	}
	newer, err := update.IsNewerRelease(p.Release, found.Release)
	if err != nil {
		return err
	}
	if !newer && hostpath.ProductVersion(p.Release) != hostpath.ProductVersion(found.Release) {
		return fmt.Errorf("INSTALL_UNFINISHED: release %s is not finished; continue it with that release or remove it with %s", found.Release, discardCommand(p.Instance))
	}
	if found.DataPossible && !p.ReplaceUnfinished {
		return fmt.Errorf("INSTALL_UNFINISHED: release %s is not finished and may already hold data; remove it with %s, then install again", found.Release, discardCommand(p.Instance))
	}
	report("Unfinished installation of " + found.Release + " is removed and replaced by " + p.Release)
	return DiscardUnfinishedInstallation(ctx, reg, p.Instance, p.Context)
}

// DiscardUnfinishedInstallation removes the carrier, the two volumes and the
// registry entry of an installation that never completed. Every resource must
// carry the identity of that installation before anything is removed.
func DiscardUnfinishedInstallation(ctx context.Context, reg instances.Registry, id, dockerContext string) error {
	if err := hostpath.ValidateID(id); err != nil {
		return err
	}
	base, err := reg.Dir(id)
	if err != nil {
		return err
	}
	unlock, err := lockInstallActivation(base)
	if err != nil {
		return err
	}
	defer unlock()
	if _, ok := FindUnfinishedInstallation(reg, id); !ok {
		return errors.New("INSTALL_NOT_UNFINISHED: only an installation that never completed can be removed")
	}
	if locked, err := reg.Locked(id); err != nil || locked {
		return errors.Join(errors.New("INSTALL_DISCARD_BLOCKED_BY_JOURNAL"), err)
	}

	// A prepared registry entry without a launch record owns no resources.
	var proof installPreparation
	launchPath := filepath.Join(base, "deployment", "launch.json")
	if _, err = os.Lstat(launchPath); err == nil {
		if proof, err = readInstallPreparation(launchPath); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	outer := "nelvi-dind-" + id
	r := dindRunner{context: dockerContext, outer: outer}
	if proof.OuterDaemonID != "" {
		host, err := (engine.Client{Context: dockerContext, InnerContainer: outer}).DaemonHost(ctx)
		if err != nil {
			return err
		}
		if host != proof.OuterDaemonID {
			return errors.New("INSTALL_RECOVERY_OUTER_DAEMON_CHANGED")
		}
	}
	owned := func(labelsJSON string) bool {
		var labels map[string]string
		return proof.InstallOperation != "" && json.Unmarshal([]byte(labelsJSON), &labels) == nil &&
			labels["org.nelvi.instance"] == id && labels[installOperationLabel] == proof.InstallOperation
	}
	carrier, err := r.run(ctx, time.Minute, "ps", "-aq", "--no-trunc", "--filter", "name=^/"+outer+"$", "--format", "{{.ID}}")
	if err != nil {
		return err
	}
	if carrier != "" {
		labels, err := r.run(ctx, time.Minute, "inspect", "--format", "{{json .Config.Labels}}", carrier)
		if err != nil {
			return err
		}
		if !owned(labels) {
			return errors.New("INSTALL_DISCARD_CARRIER_NOT_OWNED")
		}
	}
	var volumes []string
	for _, part := range []string{"engine-data", "installation-data"} {
		name := outer + "-" + part
		rows, err := r.run(ctx, time.Minute, "volume", "ls", "--filter", "name="+name, "--format", "{{.Name}}")
		if err != nil {
			return err
		}
		if !slices.Contains(strings.Fields(rows), name) {
			continue
		}
		labels, err := r.run(ctx, time.Minute, "volume", "inspect", "--format", "{{json .Labels}}", name)
		if err != nil {
			return err
		}
		if !owned(labels) {
			return errors.New("INSTALL_DISCARD_VOLUME_NOT_OWNED")
		}
		users, err := r.run(ctx, time.Minute, "ps", "-aq", "--no-trunc", "--filter", "volume="+name, "--format", "{{.ID}}")
		if err != nil {
			return err
		}
		if users != "" && users != carrier {
			return errors.New("INSTALL_DISCARD_VOLUME_IN_USE")
		}
		volumes = append(volumes, name)
	}
	if carrier != "" {
		if _, err = r.run(ctx, 3*time.Minute, "rm", "-f", "-v", carrier); err != nil {
			return err
		}
	}
	for _, name := range volumes {
		if _, err = r.run(ctx, 3*time.Minute, "volume", "rm", name); err != nil {
			return err
		}
	}
	return reg.Remove(id)
}
