package update

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/instances"
)

// Only a committed, checksummed update for this release can attest a shared
// runtime base. A tag or label alone is not evidence of its identity.
func nativeBaseHistory(reg instances.Registry, target string) (map[string]string, error) {
	list, err := reg.List()
	if err != nil {
		return nil, err
	}
	proofs := map[string]string{}
	conflicts := map[string]bool{}
	for _, inst := range list {
		base, err := reg.Dir(inst.ID)
		if err != nil {
			return nil, err
		}
		dir := filepath.Join(base, "maintenance", "history")
		if err := hostpath.NoSymlinkPath(dir); err != nil {
			return nil, err
		}
		entries, err := os.ReadDir(dir)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if !e.IsDir() || !operationRe.MatchString(e.Name()) {
				continue
			}
			path := filepath.Join(dir, e.Name(), "journal.json")
			if err := hostpath.NoSymlinkPath(filepath.Dir(path)); err != nil {
				return nil, err
			}
			raw, err := hostpath.SafeFile(path)
			if err != nil {
				return nil, err
			}
			var j DurableJournal
			if json.Unmarshal(raw, &j) != nil {
				return nil, errors.New("NATIVE_RUNTIME_HISTORY_INVALID")
			}
			if j.TargetRelease != target || j.NativeRuntimeImageID == "" {
				continue
			}
			if j.validate() != nil || j.Phase != Committed || j.InstanceID != inst.ID || j.OperationID != e.Name() {
				return nil, errors.New("NATIVE_RUNTIME_HISTORY_INVALID")
			}
			if old := proofs[j.EngineID]; old != "" && old != j.NativeRuntimeImageID {
				conflicts[j.EngineID] = true
			}
			proofs[j.EngineID] = j.NativeRuntimeImageID
		}
	}
	// Distinct valid builds of the same release are not a single attestation.
	for id := range conflicts {
		delete(proofs, id)
	}
	return proofs, nil
}
