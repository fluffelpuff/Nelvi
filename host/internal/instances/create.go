package instances

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"nelvi.host/internal/hostpath"
	"os"
	"path/filepath"
	"time"
)

// Prepare registers a NEW, empty instance in the canonical host-instance/v1
// layout. It never invokes Docker, attaches legacy data, or marks it running.
// The final directory appears only after the complete record is fsynced.
func (r Registry) Prepare(id, engine string) (Instance, error) {
	return r.prepare(id, engine, "", "", "", nil, nil)
}

// PrepareInstallation publishes configuration, generated credentials, runtime
// files and the existing launch intent atomically with the instance registry.
// init receives the private staging directory and eventual canonical path; it
// must not perform Docker operations or other external mutations.
func (r Registry) PrepareInstallation(id, release, project, buildMode string, config SystemConfiguration, init func(stage, final string) error) (Instance, error) {
	if err := config.Validate(); err != nil {
		return Instance{}, err
	}
	if release == "" || project != "nelvi-"+id || (buildMode != "MAIN" && buildMode != "DEV") || init == nil {
		return Instance{}, errors.New("INSTALL_REGISTRATION_INPUT_INVALID")
	}
	return r.prepare(id, "dind", release, project, buildMode, &config, init)
}

func (r Registry) prepare(id, engine, release, project, buildMode string, config *SystemConfiguration, init func(stage, final string) error) (Instance, error) {
	if err := hostpath.ValidateID(id); err != nil {
		return Instance{}, err
	}
	if engine != "dind" {
		return Instance{}, errors.New("INVALID_ENGINE")
	}
	if err := hostpath.NoSymlinkPath(r.Home); err != nil {
		return Instance{}, err
	}
	base := filepath.Join(r.Home, "instances")
	// A shared existing instance ID is never adopted or overwritten.
	final := filepath.Join(base, id)
	if err := hostpath.NoSymlinkPath(base); err != nil {
		return Instance{}, err
	}
	if err := os.MkdirAll(base, 0700); err != nil {
		return Instance{}, err
	}
	if err := hostpath.NoSymlinkPath(base); err != nil {
		return Instance{}, err
	}
	if _, err := os.Lstat(final); err == nil {
		return Instance{}, errors.New("INSTANCE_CONFLICT")
	} else if !os.IsNotExist(err) {
		return Instance{}, err
	}
	for _, rel := range []string{"shared/releases", "shared/runtime/images", "shared/runtime/manifests", "management/registry", "management/locks", "management/downloads", "management/logs"} {
		path := filepath.Join(r.Home, filepath.FromSlash(rel))
		if err := hostpath.NoSymlinkPath(path); err != nil {
			return Instance{}, err
		}
		if err := os.MkdirAll(path, 0700); err != nil {
			return Instance{}, err
		}
		if err := hostpath.NoSymlinkPath(path); err != nil {
			return Instance{}, err
		}
	}
	token := make([]byte, 12)
	if _, err := rand.Read(token); err != nil {
		return Instance{}, err
	}
	temp := filepath.Join(base, ".prepare-"+id+"-"+hex.EncodeToString(token))
	if err := os.Mkdir(temp, 0700); err != nil {
		return Instance{}, err
	}
	defer func() {
		// The unpublished directory is owned by this invocation. Distribution
		// assets may already be sealed read-only; make only directories writable.
		_ = filepath.WalkDir(temp, func(p string, d os.DirEntry, e error) error {
			if e == nil && d.IsDir() {
				return os.Chmod(p, 0700)
			}
			return nil
		})
		_ = os.RemoveAll(temp)
	}()
	for _, rel := range []string{"config", "deployment", "artifacts/napp", "artifacts/distributions", "artifacts/bundles", "artifacts/nar-store", "inbox/apps", "data", "runtime", "maintenance", "logs"} {
		if err := os.MkdirAll(filepath.Join(temp, filepath.FromSlash(rel)), 0700); err != nil {
			return Instance{}, err
		}
	}
	record := struct {
		Schema          string               `json:"schema"`
		ID              string               `json:"id"`
		Engine          string               `json:"engine"`
		Status          string               `json:"status"`
		ActiveRelease   *string              `json:"activeRelease"`
		Legacy          any                  `json:"legacy"`
		CreatedAt       string               `json:"createdAt"`
		SelectedRelease string               `json:"selectedRelease,omitempty"`
		DockerProject   string               `json:"dockerProject,omitempty"`
		BuildMode       string               `json:"buildMode,omitempty"`
		Configuration   *SystemConfiguration `json:"configuration,omitempty"`
	}{"nelvi.host-instance/v1", id, engine, "prepared", nil, nil, time.Now().UTC().Format(time.RFC3339Nano), release, project, buildMode, config}
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return Instance{}, err
	}
	file, err := os.OpenFile(filepath.Join(temp, "config", "instance.json"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return Instance{}, err
	}
	if _, err = file.Write(append(data, '\n')); err != nil {
		_ = file.Close()
		return Instance{}, err
	}
	if err = file.Sync(); err != nil {
		_ = file.Close()
		return Instance{}, err
	}
	if err = file.Close(); err != nil {
		return Instance{}, err
	}
	if init != nil {
		if err := init(temp, final); err != nil {
			return Instance{}, err
		}
	}
	// Sync regular files, then child directories before their parents. The
	// symlink is the existing frontend link; its directory entry is fsynced.
	dirs := []string{}
	if err := filepath.WalkDir(temp, func(p string, d os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if d.IsDir() {
			dirs = append(dirs, p)
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if !d.Type().IsRegular() {
			return errors.New("INSTALL_PREPARATION_FILE_TYPE_INVALID")
		}
		return syncPreparedPath(p)
	}); err != nil {
		return Instance{}, err
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := syncPreparedPath(dirs[i]); err != nil {
			return Instance{}, err
		}
	}
	// The final existence check is repeated immediately before publication.
	// A normal POSIX rename is atomic for readers, but not a cross-program
	// no-replace primitive; an independent writer must observe the canonical
	// instance registry ownership contract before operating on the same ID.
	if _, err := os.Lstat(final); err == nil {
		return Instance{}, errors.New("INSTANCE_CONFLICT")
	} else if !os.IsNotExist(err) {
		return Instance{}, err
	}
	if err := os.Rename(temp, final); err != nil {
		return Instance{}, fmt.Errorf("INSTANCE_REGISTRATION_FAILED: %w", err)
	}
	parent, err := os.Open(base)
	if err != nil {
		return Instance{}, err
	}
	err = parent.Sync()
	closeErr := parent.Close()
	if err != nil {
		return Instance{}, err
	}
	if closeErr != nil {
		return Instance{}, closeErr
	}
	return r.Read(id)
}

func syncPreparedPath(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
