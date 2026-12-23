package instances

import (
	"encoding/json"
	"errors"
	"nelvi.host/internal/hostpath"
	"os"
	"path/filepath"
)

func (r Registry) Configure(id, release, project, buildMode string, config SystemConfiguration) (Instance, error) {
	if err := config.Validate(); err != nil {
		return Instance{}, err
	}
	return r.mutate(id, func(doc map[string]any) error {
		if doc["status"] != "prepared" || doc["activeRelease"] != nil {
			return errors.New("INSTANCE_NOT_PREPARED")
		}
		if buildMode != "MAIN" && buildMode != "DEV" {
			return errors.New("INVALID_BUILD_MODE")
		}
		doc["buildMode"] = buildMode
		doc["selectedRelease"] = release
		doc["dockerProject"] = project
		doc["configuration"] = config
		return nil
	})
}

// CommitDeployment is the common registry publication boundary for initial
// installation (source is empty) and a journal-authorized update. Callers
// must first finish their runtime readiness/maintenance gates and hold the
// lifecycle lock. The old applied selection is not changed until this write.
func (r Registry) CommitDeployment(id, source, target, mode string, expected *SystemConfiguration) (Instance, error) {
	if !hostpath.ArtifactReleasePattern.MatchString(target) || mode != hostpath.ArtifactMode(target) || (source != "" && !hostpath.ArtifactReleasePattern.MatchString(source)) {
		return Instance{}, errors.New("INVALID_DEPLOYMENT_COMMIT_RELEASE")
	}
	inst, err := r.Read(id)
	if err != nil {
		return Instance{}, err
	}
	if source == "" {
		if inst.Status != "prepared" || inst.ActiveRelease != nil || inst.SelectedRelease != target || inst.BuildMode != mode || inst.Configuration == nil || expected == nil || *inst.Configuration != *expected {
			return Instance{}, errors.New("INSTALL_COMMIT_STATE_CHANGED")
		}
	} else if inst.Status != "running" || inst.ActiveRelease == nil || (*inst.ActiveRelease != source && *inst.ActiveRelease != target) || inst.SelectedRelease != *inst.ActiveRelease || inst.Legacy != nil {
		return Instance{}, errors.New("UPDATE_COMMIT_STATE_CHANGED")
	}
	// Read the actual target deployment rather than substituting an intended
	// selection for runtime evidence. During a cutover the registry still
	// holds the source configuration.
	observed := inst
	observed.Status = "running"
	observed.Configuration = nil
	config, err := r.deploymentConfiguration(observed, target)
	if err != nil {
		return Instance{}, err
	}
	if expected == nil {
		expected = inst.Configuration
	}
	if expected != nil && config != *expected {
		return Instance{}, errors.New("DEPLOYMENT_COMMIT_CONFIGURATION_MISMATCH")
	}
	return r.mutate(id, func(doc map[string]any) error {
		if doc["status"] != inst.Status || doc["selectedRelease"] != inst.SelectedRelease || doc["engine"] != inst.Engine {
			return errors.New("INSTANCE_REGISTRY_CHANGED")
		}
		if inst.ActiveRelease == nil {
			if doc["activeRelease"] != nil {
				return errors.New("INSTANCE_RELEASE_CHANGED")
			}
		} else if doc["activeRelease"] != *inst.ActiveRelease {
			return errors.New("INSTANCE_RELEASE_CHANGED")
		}
		doc["configuration"] = config
		doc["status"] = "running"
		doc["buildMode"] = mode
		doc["selectedRelease"] = target
		doc["activeRelease"] = target
		return nil
	})
}

// CommittedDeployment verifies a previously published registry state. A
// matching release alone is insufficient for a same-release reconfiguration.
func (r Registry) CommittedDeployment(id, target string, expected *SystemConfiguration) (bool, error) {
	inst, err := r.Read(id)
	if err != nil {
		return false, err
	}
	if inst.Status != "running" || inst.Legacy != nil || inst.ActiveRelease == nil || *inst.ActiveRelease != target || inst.SelectedRelease != target || inst.BuildMode != hostpath.ArtifactMode(target) || inst.Configuration == nil || (expected != nil && *inst.Configuration != *expected) {
		return false, nil
	}
	_, err = r.deploymentConfiguration(inst, target)
	return err == nil, err
}

func (r Registry) mutate(id string, change func(map[string]any) error) (Instance, error) {
	dir, err := r.Dir(id)
	if err != nil {
		return Instance{}, err
	}
	path := filepath.Join(dir, "config", "instance.json")
	raw, err := hostpath.SafeFile(path)
	if err != nil {
		return Instance{}, err
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return Instance{}, err
	}
	if doc["schema"] != "nelvi.host-instance/v1" || doc["id"] != id {
		return Instance{}, errors.New("INVALID_INSTANCE_REGISTRY")
	}
	if err := change(doc); err != nil {
		return Instance{}, err
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return Instance{}, err
	}
	tmp := path + ".new"
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return Instance{}, err
	}
	if _, err = f.Write(append(out, '\n')); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		_ = os.Remove(tmp)
		return Instance{}, err
	}
	if closeErr != nil {
		_ = os.Remove(tmp)
		return Instance{}, closeErr
	}
	if err = os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return Instance{}, err
	}
	parent, err := os.Open(filepath.Dir(path))
	if err != nil {
		return Instance{}, err
	}
	err = parent.Sync()
	closeErr = parent.Close()
	if err != nil {
		return Instance{}, err
	}
	if closeErr != nil {
		return Instance{}, closeErr
	}
	return r.Read(id)
}
