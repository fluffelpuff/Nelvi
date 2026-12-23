package sandbox

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

// Profile metadata is local mapped-identity evidence on the existing managed
// volume, never an admission record. Only the data subdirectory is guest-mounted.
type profileRecord struct {
	Owner   profileOwner
	Mapping Mapping
	Data    fileIdentity
}

func (p profileOwner) valid() bool {
	return providerContextID.MatchString(p.Organization) && providerContextID.MatchString(p.User) && appID.MatchString(p.App)
}
func profileDataIdentity(path string, m Mapping) (fileIdentity, error) {
	st, e := os.Lstat(path)
	if e != nil {
		return fileIdentity{}, e
	}
	s, ok := st.Sys().(*syscall.Stat_t)
	if !ok || !st.IsDir() || s.Uid != m.Base+65532 || s.Gid != m.Base+65532 || st.Mode().Perm() != 0700 {
		return fileIdentity{}, errors.New("P8_PROFILE_DATA_OWNERSHIP")
	}
	return fileIdentity{uint64(s.Dev), s.Ino}, nil
}
func readProfile(root, key string) (profileRecord, error) {
	return readProfileAt(filepath.Join(root, "profiles", key), key)
}
func readProfileAt(dir, key string) (profileRecord, error) {
	var r profileRecord
	if !digest.MatchString(key) {
		return r, errors.New("P8_PROFILE_NAME_INVALID")
	}
	if _, e := ownedDirectory(dir); e != nil {
		return r, e
	}
	f := filepath.Join(dir, "owner.json")
	if e := checkRecordFile(f); e != nil {
		return r, e
	}
	b, e := os.ReadFile(f)
	if e != nil {
		return r, e
	}
	if json.Unmarshal(b, &r) != nil || !r.Owner.valid() || r.Owner.key() != key || !r.Mapping.valid() || uint64(r.Mapping.Base)%mappingSize != 0 || !r.Data.present() {
		return r, errors.New("P8_PROFILE_METADATA_INVALID")
	}
	id, e := profileDataIdentity(filepath.Join(dir, "data"), r.Mapping)
	if e != nil || id != r.Data {
		return r, errors.New("P8_PROFILE_DATA_IDENTITY")
	}
	return r, nil
}

// All persisted ranges remain reserved even without a running session. This
// also prevents APK workers and ephemeral sessions from inheriting profile IDs.
func profileInventory(root string) (map[string]profileRecord, error) {
	out := map[string]profileRecord{}
	dir := filepath.Join(root, "profiles")
	if _, e := ownedDirectory(dir); e != nil {
		return nil, e
	}
	entries, e := os.ReadDir(dir)
	if e != nil {
		return nil, e
	}
	var mappings []Mapping
	for _, entry := range entries {
		r, e := readProfile(root, entry.Name())
		if e != nil {
			return nil, e
		}
		if e = checkMapping(r.Mapping, mappings); e != nil {
			return nil, e
		}
		mappings = append(mappings, r.Mapping)
		out[entry.Name()] = r
	}
	return out, nil
}

// Called under the manager lock after the session's durable intent. Publication
// is atomic; an interrupted staging directory blocks readiness rather than
// silently deleting unknown data or assigning its mapping to another user.
func prepareProfile(root string, p profileOwner, m Mapping) error {
	if !p.valid() || !m.valid() || uint64(m.Base)%mappingSize != 0 {
		return errors.New("P8_PROFILE_BINDING_INVALID")
	}
	dir := profileDir(root, p)
	if _, e := os.Lstat(dir); e == nil {
		r, e := readProfile(root, p.key())
		if e != nil {
			return e
		}
		if r.Owner != p || r.Mapping != m {
			return errors.New("P8_PROFILE_MAPPING_MISMATCH")
		}
		return nil
	} else if !os.IsNotExist(e) {
		return e
	}
	return publishProfile(root, p, m, func(data string) error {
		if err := os.Mkdir(data, 0700); err != nil {
			return err
		}
		uid := int(m.Base + 65532)
		return os.Chown(data, uid, uid)
	})
}

// New profiles use the canonical atomic publication path.
func publishProfile(root string, p profileOwner, m Mapping, populate func(string) error) error {
	dir := profileDir(root, p)
	parent := filepath.Dir(dir)
	if _, e := ownedDirectory(parent); e != nil {
		return e
	}
	stage := filepath.Join(parent, ".pending-"+p.key())
	if e := os.Mkdir(stage, 0700); e != nil {
		return e
	}
	if e := syncAPKDir(parent); e != nil {
		return e
	}
	data := filepath.Join(stage, "data")
	var e error
	if e = populate(data); e != nil {
		return e
	}
	return commitProfileStage(root, p, m)
}

// Normal creation never adopts a stage or existing owner record.
func commitProfileStage(root string, p profileOwner, m Mapping) error {
	dir := profileDir(root, p)
	parent := filepath.Dir(dir)
	stage := filepath.Join(parent, ".pending-"+p.key())
	data := filepath.Join(stage, "data")
	if _, e := ownedDirectory(parent); e != nil {
		return e
	}
	if _, e := ownedDirectory(stage); e != nil {
		return e
	}
	entries, e := os.ReadDir(stage)
	if e != nil {
		return e
	}
	for _, entry := range entries {
		if entry.Name() != "data" && entry.Name() != "owner.json" {
			return errors.New("P8_PROFILE_STAGE_UNKNOWN_ENTRY")
		}
	}
	id, e := profileDataIdentity(data, m)
	if e != nil {
		return e
	}
	owner := filepath.Join(stage, "owner.json")
	if _, e = os.Lstat(owner); e == nil {
		return errors.New("P8_PROFILE_STAGE_OWNER_EXISTS")
	} else if os.IsNotExist(e) {
		raw, err := json.Marshal(profileRecord{p, m, id})
		if err != nil {
			return err
		}
		f, err := os.OpenFile(owner, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, err = f.Write(raw)
		if err == nil {
			err = f.Sync()
		}
		err = errors.Join(err, f.Close())
		if err != nil {
			return err
		}
	} else {
		return e
	}
	if e = syncAPKDir(data); e != nil {
		return e
	}
	if e = syncAPKDir(stage); e != nil {
		return e
	}
	if _, e = os.Lstat(dir); !os.IsNotExist(e) {
		return errors.New("P8_PROFILE_ALREADY_EXISTS")
	}
	if e = os.Rename(stage, dir); e != nil {
		return e
	}
	return syncAPKDir(parent)
}
func (l *sessionLedger) flushProfile(ctx context.Context, r sessionRecord) error {
	if !r.PersistentProfile {
		return nil
	}
	p := profileOwnerFor(r.Provider)
	rec, e := readProfile(l.root, p.key())
	// A failed construction may have committed the session intent before it
	// published a profile. No bundle means no guest could have written it.
	if !r.Bundle.present() {
		if _, absent := os.Lstat(profileDir(l.root, p)); os.IsNotExist(absent) {
			return l.recoverEmptyProfileStage(r)
		}
	}
	if e != nil || rec.Owner != p || rec.Mapping != r.Mapping {
		return errors.New("P8_PROFILE_FLUSH_IDENTITY")
	}
	// GNU coreutils sync -f invokes syncfs and reports writeback errors. Never
	// walk app-controlled paths or follow guest-created symlinks for flushing.
	if e = exec.CommandContext(ctx, "sync", "-f", profileDir(l.root, p)).Run(); e != nil {
		return fmt.Errorf("P8_PROFILE_FLUSH_FAILED: %w", e)
	}
	return ctx.Err()
}

// Only the durable pre-bundle intent can authorize removing a known empty
// stage. Never recursively remove an actual profile or app-created data.
func (l *sessionLedger) recoverEmptyProfileStage(r sessionRecord) error {
	if !r.PersistentProfile || r.Provider == nil || r.Bundle.present() {
		return errors.New("P8_PROFILE_STAGE_AUTHORITY")
	}
	p := profileOwnerFor(r.Provider)
	stage := filepath.Join(l.root, "profiles", ".pending-"+p.key())
	if _, err := os.Lstat(stage); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	if _, err := ownedDirectory(stage); err != nil {
		return err
	}
	entries, err := os.ReadDir(stage)
	if err != nil {
		return err
	}
	var paths []string
	for _, ent := range entries {
		f := filepath.Join(stage, ent.Name())
		switch ent.Name() {
		case "data":
			st, e := os.Lstat(f)
			if e != nil {
				return e
			}
			s, ok := st.Sys().(*syscall.Stat_t)
			uid := r.Mapping.Base + 65532
			if !ok || !st.IsDir() || st.Mode().Perm() != 0700 || !((s.Uid == 0 && s.Gid == 0) || (s.Uid == uid && s.Gid == uid)) {
				return errors.New("P8_PROFILE_STAGE_DATA_IDENTITY")
			}
			children, e := os.ReadDir(f)
			if e != nil || len(children) != 0 {
				return errors.New("P8_PROFILE_STAGE_NOT_EMPTY")
			}
		case "owner.json":
			if e := checkRecordFile(f); e != nil {
				return e
			}
		default:
			return errors.New("P8_PROFILE_STAGE_UNKNOWN_ENTRY")
		}
		paths = append(paths, f)
	}
	for _, f := range paths {
		if e := os.Remove(f); e != nil {
			return e
		}
	}
	if err := os.Remove(stage); err != nil {
		return err
	}
	return syncAPKDir(filepath.Dir(stage))
}

// OfflineProfileEvidence is the identity of the current runtime's persisted
// profiles, not an assertion about compatibility with any earlier app format.
// The host update journal uses it while all writers are stopped. The same
// canonical owner records and allocation checks used at startup are reused.
type OfflineProfileEvidence struct {
	Digest string `json:"digest"`
	Count  int    `json:"count"`
}

func offlineProfileEvidence(root string) (OfflineProfileEvidence, error) {
	var out OfflineProfileEvidence
	rootID, err := ownedDirectory(root)
	if err != nil {
		return out, err
	}
	var dirID fileIdentity
	profiles := map[string]profileRecord{}
	dir := filepath.Join(root, "profiles")
	if _, err = os.Lstat(dir); os.IsNotExist(err) {
		entries, e := os.ReadDir(root)
		if e != nil || len(entries) != 0 {
			return out, errors.New("NATIVE_PROFILE_INVENTORY_MISSING")
		}
	} else if err != nil {
		return out, err
	} else {
		dirID, err = ownedDirectory(dir)
		if err != nil {
			return out, err
		}
		profiles, err = profileInventory(root)
		if err != nil {
			return out, err
		}
	}
	if len(profiles) > 4096 {
		return out, errors.New("NATIVE_PROFILE_INVENTORY_LIMIT")
	}
	// JSON sorts map keys, and no user identifiers leave the offline process.
	b, err := json.Marshal(struct {
		Contract        string
		Root, Directory fileIdentity
		Profiles        map[string]profileRecord
	}{"nelvi.native.profile-inventory/v1", rootID, dirID, profiles})
	if err != nil {
		return out, err
	}
	return OfflineProfileEvidence{Digest: fmt.Sprintf("%x", sha256.Sum256(b)), Count: len(profiles)}, nil
}

// ReadOfflineProfileEvidence is available only through the trusted system image
// entrypoint. Require a private read-only mount of the entire runtime volume;
// never start a second manager, allocate an ID or touch user data here.
func ReadOfflineProfileEvidence() (OfflineProfileEvidence, error) {
	var zero OfflineProfileEvidence
	mount := func() (string, error) {
		b, err := os.ReadFile("/proc/self/mountinfo")
		if err != nil {
			return "", err
		}
		return verifyPrivateReadOnlyMount(string(b), managedRoot)
	}
	id, err := mount()
	if err != nil {
		return zero, err
	}
	first, err := offlineProfileEvidence(managedRoot)
	if err != nil {
		return zero, err
	}
	again, err := offlineProfileEvidence(managedRoot)
	if err != nil || again != first {
		return zero, errors.New("NATIVE_PROFILE_INVENTORY_CHANGED")
	}
	current, err := mount()
	if err != nil || current != id {
		return zero, errors.New("NATIVE_PROFILE_MOUNT_CHANGED")
	}
	return first, nil
}
