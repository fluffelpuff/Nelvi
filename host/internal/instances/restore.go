package instances

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"nelvi.host/internal/hostpath"
)

// StatusRestoring marks an entry whose restore did not complete. It has no
// active release, so no other operation can use it.
const StatusRestoring = "restoring"

// BeginRestore registers a new entry from a backed up record. The entry stays
// unusable until FinishRestore publishes the original record.
func (r Registry) BeginRestore(id string, record []byte) error {
	dir, err := r.Dir(id)
	if err != nil {
		return err
	}
	if _, err = os.Lstat(dir); err == nil {
		return errors.New("INSTANCE_CONFLICT")
	} else if !os.IsNotExist(err) {
		return err
	}
	var doc map[string]any
	if json.Unmarshal(record, &doc) != nil || doc["schema"] != "nelvi.host-instance/v1" || doc["id"] != id {
		return errors.New("INVALID_INSTANCE_REGISTRY")
	}
	doc["status"], doc["activeRelease"] = StatusRestoring, nil
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	config := filepath.Join(dir, "config")
	if err = os.MkdirAll(config, 0700); err != nil {
		return err
	}
	return replaceRecord(filepath.Join(config, "instance.json"), append(raw, '\n'))
}

// FinishRestore publishes the original record of a restored entry.
func (r Registry) FinishRestore(id string, record []byte) error {
	inst, err := r.Read(id)
	if err != nil {
		return err
	}
	if inst.Status != StatusRestoring {
		return errors.New("INSTANCE_NOT_RESTORING")
	}
	dir, err := r.Dir(id)
	if err != nil {
		return err
	}
	return replaceRecord(filepath.Join(dir, "config", "instance.json"), record)
}

func replaceRecord(path string, content []byte) error {
	if err := hostpath.NoSymlinkPath(filepath.Dir(path)); err != nil {
		return err
	}
	tmp := path + ".new"
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(content)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	parent, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	return errors.Join(parent.Sync(), parent.Close())
}

// Remove deletes the registry entry of an instance. The entry is renamed first,
// so that the instance name is free in one step. Docker resources are not
// touched.
func (r Registry) Remove(id string) error {
	base, err := r.Dir(id)
	if err != nil {
		return err
	}
	retired, err := os.MkdirTemp(filepath.Dir(base), ".discard-"+id+"-")
	if err != nil {
		return err
	}
	if err = os.Remove(retired); err != nil {
		return err
	}
	if err = os.Rename(base, retired); err != nil {
		return err
	}
	// Prepared distribution assets may be sealed read-only.
	_ = filepath.WalkDir(retired, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && entry.IsDir() {
			return os.Chmod(path, 0700)
		}
		return nil
	})
	return os.RemoveAll(retired)
}
