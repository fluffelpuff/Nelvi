package update

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/instances"
)

// An interrupted update that cannot be resumed is not a dead end: a newer
// release takes it over and moves forward. Nothing is rolled back. The
// registry keeps naming the last successfully applied release, which stays the
// source and N-1 of the new transaction. The releases of the interrupted
// transactions may be partly active and are accepted as such.

const supersededJournalDir = "superseded"

// takeoverAllowed limits a takeover to a strictly newer release and to plain
// release updates. A half applied configuration change also owns environment,
// service containers and a Core intent, which only its own transaction can
// finish.
func takeoverAllowed(j DurableJournal, target string) error {
	newer, err := IsNewerRelease(target, j.TargetRelease)
	if err != nil {
		return err
	}
	if !newer {
		return fmt.Errorf("UPDATE_TAKEOVER_REQUIRES_NEWER_RELEASE: %s", j.TargetRelease)
	}
	if j.ConfigurationCutover != nil {
		return errors.New("UPDATE_TAKEOVER_CONFIGURATION_CHANGE_PENDING")
	}
	return nil
}

// supersededReleases lists what may be partly active while a takeover of the
// given journal is planned. A committed journal is consistent by definition.
func supersededReleases(old *DurableJournal) []string {
	if old == nil || old.Phase == Committed {
		return nil
	}
	out := slices.Clone(old.SupersededReleases)
	if old.TargetRelease != old.SourceRelease && !slices.Contains(out, old.TargetRelease) {
		out = append(out, old.TargetRelease)
	}
	return out
}

// Seal publishes the journal of a takeover in place of the interrupted one. The
// interrupted journal stays available until this single atomic replacement, so
// a failed preparation leaves it resumable.
func (s JournalStore) Supersede(old, next DurableJournal) error {
	if old.Phase == Committed {
		if err := s.archiveJournal("history", old.OperationID); err != nil {
			return err
		}
		return s.Create(next)
	}
	if err := verifyJournalDeployment(s.Registry.Home, next); err != nil {
		return err
	}
	if next.InstanceID != s.InstanceID || next.Phase != Planned || next.PendingStep != "" || len(next.StepReceipts) != 0 || next.CoreActivationStarted ||
		next.SourceRelease != old.SourceRelease || next.EngineID != old.EngineID || next.Project != old.Project || !slices.Equal(next.SupersededReleases, supersededReleases(&old)) {
		return errors.New("INVALID_UPDATE_TAKEOVER_JOURNAL")
	}
	unlock, err := lockUpdateProcess(s)
	if err != nil {
		return err
	}
	defer unlock()
	current, err := s.Read()
	if err != nil {
		return err
	}
	if current.OperationID != old.OperationID || current.Checksum != old.Checksum {
		return errors.New("RECOVERY_TRANSACTION_IDENTITY_CHANGED")
	}
	lock, err := s.lockDir()
	if err != nil {
		return err
	}
	base, err := s.Registry.Dir(s.InstanceID)
	if err != nil {
		return err
	}
	archive := filepath.Join(base, "maintenance", supersededJournalDir, current.OperationID)
	if err = hostpath.NoSymlinkPath(archive); err != nil {
		return err
	}
	if err = os.MkdirAll(archive, 0700); err != nil {
		return err
	}
	if err = writeJournal(filepath.Join(archive, "journal.json"), current, false); err != nil {
		return err
	}
	// The carrier probe belongs to the replaced operation and would not match.
	probe, err := dindProbeFile(s)
	if err != nil {
		return err
	}
	if err = os.Remove(probe); err != nil && !os.IsNotExist(err) {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	next.Schema, next.CreatedAt, next.UpdatedAt = journalSchema, now, now
	empty := sha256.Sum256([]byte("planned-no-external-proof"))
	next.EvidenceDigest = hex.EncodeToString(empty[:])
	if err = next.seal(); err != nil {
		return err
	}
	if err = next.validate(); err != nil {
		return err
	}
	return writeJournal(filepath.Join(lock, "journal.json"), next, false)
}

// archiveJournal moves the whole lock directory out of the way.
func (s JournalStore) archiveJournal(kind, operation string) error {
	lock, err := s.lockDir()
	if err != nil {
		return err
	}
	base, err := s.Registry.Dir(s.InstanceID)
	if err != nil {
		return err
	}
	archive := filepath.Join(base, "maintenance", kind)
	if err = hostpath.NoSymlinkPath(archive); err != nil {
		return err
	}
	if err = os.MkdirAll(archive, 0700); err != nil {
		return err
	}
	name := filepath.Join(archive, operation)
	if _, err = os.Lstat(name); err == nil {
		return errors.New("UPDATE_HISTORY_ALREADY_EXISTS")
	}
	if !os.IsNotExist(err) {
		return err
	}
	if err = os.Rename(lock, name); err != nil {
		return err
	}
	if err = syncDirectory(filepath.Dir(lock)); err != nil {
		return err
	}
	return syncDirectory(archive)
}

// supersededHistory reads the journals that takeovers replaced.
func supersededHistory(reg instances.Registry, id string) ([]DurableJournal, error) {
	base, err := reg.Dir(id)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(base, "maintenance", supersededJournalDir)
	if err = hostpath.NoSymlinkPath(dir); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []DurableJournal
	for _, entry := range entries {
		if !operationRe.MatchString(entry.Name()) || !entry.IsDir() {
			continue
		}
		raw, err := hostpath.SafeFile(filepath.Join(dir, entry.Name(), "journal.json"))
		if err != nil {
			return nil, err
		}
		var j DurableJournal
		if json.Unmarshal(raw, &j) != nil || j.validate() != nil || j.InstanceID != id || j.OperationID != entry.Name() {
			return nil, errors.New("SUPERSEDED_HISTORY_INVALID")
		}
		out = append(out, j)
	}
	return out, nil
}
