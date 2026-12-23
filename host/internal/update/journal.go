package update

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/instances"
	"os"
	"path/filepath"
	"regexp"
	"syscall"
	"time"
)

const journalSchema = "nelvi.host-update/v2"

var operationRe = regexp.MustCompile(`^[a-fA-F0-9]{8}-[a-fA-F0-9]{4}-[1-8][a-fA-F0-9]{3}-[89abAB][a-fA-F0-9]{3}-[a-fA-F0-9]{12}$`)

// DurableJournal is not itself an authorization token. SHA-256 detects torn
// writes and accidental changes; hostile filesystem edits require OS ownership
// isolation and must not be treated as cryptographically authenticated.
type DurableJournal struct {
	Schema                   string                             `json:"schema"`
	InstanceID               string                             `json:"instanceId"`
	OperationID              string                             `json:"operationId"`
	EngineID                 string                             `json:"engineId"`
	Project                  string                             `json:"project"`
	SourceRelease            string                             `json:"sourceRelease"`
	TargetRelease            string                             `json:"targetRelease"`
	ConfigurationCutover     *ConfigurationCutover              `json:"configurationCutover,omitempty"`
	ControllerImageID        string                             `json:"controllerImageId,omitempty"`
	ControllerArtifact       bool                               `json:"controllerArtifact,omitempty"`
	RuntimeLauncher          string                             `json:"runtimeLauncher,omitempty"`
	FrontendRuntimeImageID   string                             `json:"frontendRuntimeImageId,omitempty"`
	FrontendOriginalTag      string                             `json:"frontendOriginalTag,omitempty"`
	FileServiceConfigSHA256  string                             `json:"fileServiceConfigSha256,omitempty"`
	CoreRuntimeImageID       string                             `json:"coreRuntimeImageId,omitempty"`
	ServiceRuntimeImageID    string                             `json:"serviceRuntimeImageId,omitempty"`
	ServiceRuntimeMigrations map[string]serviceRuntimeMigration `json:"serviceRuntimeMigrations,omitempty"`
	ComposeTargetID          string                             `json:"composeTargetId,omitempty"`
	TerminalRuntimeDisabled  bool                               `json:"terminalRuntimeDisabled,omitempty"`
	TerminalImageID          string                             `json:"terminalImageId,omitempty"`
	DinDImageID              string                             `json:"dindImageId,omitempty"`
	DinDOriginalID           string                             `json:"dindOriginalId,omitempty"`
	NativeRuntimeImageID     string                             `json:"nativeRuntimeImageId,omitempty"`
	NativeV2Candidates       *NativeV2Candidates                `json:"nativeV2Candidates,omitempty"`
	NativeV2Mounts           *NativeV2MountPlan                 `json:"nativeV2Mounts,omitempty"`
	NativeV2Reconcile        bool                               `json:"nativeV2Reconcile,omitempty"`
	NativeV2Target           *NativeV2Topology                  `json:"nativeV2Target,omitempty"`
	NativeV2ProfileFence     bool                               `json:"nativeV2ProfileFence,omitempty"`
	NativeV2Profiles         *NativeV2ProfileProof              `json:"nativeV2Profiles,omitempty"`
	ReleaseImageProofs       []releaseImageProof                `json:"releaseImageProofs,omitempty"`
	// Releases of interrupted updates that this transaction takes over.
	SupersededReleases     []string          `json:"supersededReleases,omitempty"`
	NativeImageMount       bool              `json:"nativeImageMount,omitempty"`
	NativeEgressGID        uint32            `json:"nativeEgressGid,omitempty"`
	NativeEgressMount      bool              `json:"nativeEgressMount,omitempty"`
	NativeEgressHostDigest string            `json:"nativeEgressHostDigest,omitempty"`
	SourceManifestSHA256   string            `json:"sourceManifestSha256,omitempty"`
	StepReceipts           []stepReceipt     `json:"stepReceipts,omitempty"`
	ControllerSource       string            `json:"controllerSource,omitempty"`
	ReleaseManifestSHA256  string            `json:"releaseManifestSha256,omitempty"`
	Phase                  Phase             `json:"phase"`
	LastVerifiedStep       Phase             `json:"lastVerifiedStep,omitempty"`
	CoreActivationStarted  bool              `json:"coreActivationStarted"`
	DockerContainerIDs     map[string]string `json:"dockerContainerIds"`
	VolumeIDs              map[string]string `json:"volumeIds"`
	CreatedAt              string            `json:"createdAt"`
	UpdatedAt              string            `json:"updatedAt"`
	EvidenceDigest         string            `json:"evidenceDigest"`
	PendingStep            Phase             `json:"pendingStep,omitempty"`
	PendingAt              string            `json:"pendingAt,omitempty"`
	Checksum               string            `json:"checksum"`
}

func (j DurableJournal) digest() (string, error) {
	j.Checksum = ""
	raw, err := json.Marshal(j)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:]), nil
}
func (j *DurableJournal) seal() error {
	v, err := j.digest()
	if err != nil {
		return err
	}
	j.Checksum = v
	return nil
}
func (j DurableJournal) validate() error {
	if j.Schema != journalSchema || hostpath.ValidateID(j.InstanceID) != nil || !operationRe.MatchString(j.OperationID) ||
		j.EngineID == "" || j.Project == "" || !releaseRe.MatchString(j.SourceRelease) || !releaseRe.MatchString(j.TargetRelease) ||
		(j.SourceRelease == j.TargetRelease && j.ConfigurationCutover == nil) || j.Phase == "" || j.CreatedAt == "" || j.UpdatedAt == "" ||
		j.DockerContainerIDs == nil || j.VolumeIDs == nil || len(j.Checksum) != 64 || len(j.EvidenceDigest) != 64 {
		return errors.New("INVALID_GO_UPDATE_JOURNAL")
	}
	for _, release := range j.SupersededReleases {
		if !releaseRe.MatchString(release) || release == j.SourceRelease || release == j.TargetRelease {
			return errors.New("INVALID_GO_UPDATE_JOURNAL_SUPERSEDED_RELEASE")
		}
	}
	known := map[Phase]bool{DinDOuterActivated: true, Planned: true, BuiltVerified: true, AppStopped: true, FilesActivated: true, ControllerActivated: true, CoreStarting: true, FrontendStarting: true, HandoverReady: true, CoreCompleted: true, Committed: true}
	next, _ := nextJournalPhase(j)
	if !known[j.Phase] || (j.LastVerifiedStep != "" && !known[j.LastVerifiedStep]) || (j.PendingStep != "" && (!known[j.PendingStep] || next != j.PendingStep)) || (j.PendingStep == "") != (j.PendingAt == "") {
		return errors.New("UNKNOWN_GO_UPDATE_PHASE")
	}
	if (j.Phase == CoreStarting || j.Phase == FrontendStarting || j.Phase == HandoverReady || j.Phase == CoreCompleted || j.Phase == Committed) && !j.CoreActivationStarted {
		return errors.New("MISSING_DB_MIGRATION_SAFETY_MARKER")
	}
	if j.ControllerArtifact && (!dockerImageDigest.MatchString(j.ControllerImageID) || !releaseFileDigest.MatchString(j.ReleaseManifestSHA256)) {
		return errors.New("INVALID_CONTROLLER_ARTIFACT_PROOF")
	}
	if j.ControllerImageID != "" && (!regexp.MustCompile(`^sha256:[a-f0-9]{64}$`).MatchString(j.ControllerImageID) || (j.SourceManifestSHA256 == "" && !filepath.IsAbs(j.ControllerSource))) {
		return errors.New("INVALID_CONTROLLER_IMAGE_PROOF")
	}
	if j.ReleaseManifestSHA256 != "" && (!releaseFileDigest.MatchString(j.ReleaseManifestSHA256) || (j.SourceManifestSHA256 == "" && !filepath.IsAbs(j.ControllerSource))) {
		return errors.New("INVALID_PINNED_RELEASE_MANIFEST")
	}
	if j.ConfigurationCutover != nil {
		if j.SourceRelease == j.TargetRelease && (j.SourceManifestSHA256 == "" || j.SourceManifestSHA256 != j.ReleaseManifestSHA256) {
			return errors.New("SAME_RELEASE_MANIFEST_PROOF_MISMATCH")
		}
		if err := j.ConfigurationCutover.validate(); err != nil {
			return err
		}
		if j.DinDImageID == "" || j.FrontendRuntimeImageID == "" || j.RuntimeLauncher != runtimeLauncherV2 {
			return errors.New("CONFIGURATION_CUTOVER_RUNTIME_PROOF_MISSING")
		}
		if j.ConfigurationCutover.originChanged() || j.ConfigurationCutover.composeChanged() {
			if _, ok := j.ServiceRuntimeMigrations["nelvi-core"]; !ok {
				return errors.New("CONFIGURATION_CUTOVER_ORIGIN_PROOF_MISSING")
			}
		}
		if j.ConfigurationCutover.editionChanged() {
			for _, name := range []string{"nelvi-core", "nelvi-frontend", "nelvi-file-service"} {
				if _, ok := j.ServiceRuntimeMigrations[name]; !ok {
					return errors.New("CONFIGURATION_CUTOVER_SERVICE_PROOF_MISSING")
				}
			}
		}
	}
	if err := j.validateComposeChange(); err != nil {
		return err
	}
	if err := j.validateServiceRuntimePlan(); err != nil {
		return err
	}
	if err := j.validateStepReceipts(); err != nil {
		return err
	}
	if j.SourceManifestSHA256 != "" && (!releaseFileDigest.MatchString(j.SourceManifestSHA256) || j.ReleaseManifestSHA256 == "" || j.ControllerSource != "") {
		return errors.New("INVALID_PERMANENT_RELEASE_REFERENCE")
	}
	if j.NativeEgressMount && (j.NativeEgressGID == 0 || j.NativeEgressGID > 999999999 || j.ControllerImageID == "" || (j.VolumeIDs[nativeEgressMountKey] != "" && j.VolumeIDs[nativeEgressMountKey] != nativeEgressMountIdentity)) {
		return errors.New("INVALID_NATIVE_EGRESS_MOUNT_PLAN")
	}
	if j.NativeImageMount && (j.ControllerImageID == "" || (!j.nativeRuntimeDisabled() && !dockerImageDigest.MatchString(j.NativeRuntimeImageID)) || (j.VolumeIDs[nativeImageLockKey] != "" && j.VolumeIDs[nativeImageLockKey] != nativeImageLockIdentity)) {
		return errors.New("INVALID_NATIVE_IMAGE_COORDINATION_PLAN")
	}
	if j.NativeRuntimeImageID != "" && (!(j.NativeEgressMount || j.NativeImageMount) || !dockerImageDigest.MatchString(j.NativeRuntimeImageID)) {
		return errors.New("INVALID_NATIVE_RUNTIME_IMAGE_PROOF")
	}
	if j.NativeV2Candidates != nil && j.NativeV2Candidates.validateSelection(j.InstanceID, j.EngineID, j.TargetRelease, j.NativeV2Candidates.Architecture, j.nativeRuntimeDisabled()) != nil {
		return errors.New("INVALID_NATIVE_V2_CANDIDATE_PROOF")
	}
	if err := j.validateNativeV2Mounts(); err != nil {
		return err
	}
	if err := j.validateNativeV2Reconciliation(); err != nil {
		return err
	}
	if len(j.ReleaseImageProofs) > 11 {
		return errors.New("INVALID_RELEASE_IMAGE_PROOFS")
	}
	seenProofs := map[string]bool{}
	for _, p := range j.ReleaseImageProofs {
		key := p.Scope + "|" + p.Repo + "|" + p.Release
		if !p.valid(j) || seenProofs[key] {
			return errors.New("INVALID_RELEASE_IMAGE_PROOF")
		}
		seenProofs[key] = true
	}
	if j.NativeEgressHostDigest != "" && (!j.NativeEgressMount || !regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString(j.NativeEgressHostDigest)) {
		return errors.New("INVALID_NATIVE_EGRESS_HOST_PROOF")
	}
	if !j.NativeEgressMount && j.NativeEgressGID != 0 {
		return errors.New("UNPLANNED_NATIVE_EGRESS_GROUP")
	}
	if j.ConfigurationCutover != nil && j.TerminalRuntimeDisabled != j.ConfigurationCutover.Target.TerminalRuntimeDisabled {
		return errors.New("TERMINAL_RUNTIME_TARGET_MISMATCH")
	}
	if j.TerminalRuntimeDisabled && j.TerminalImageID != "" {
		return errors.New("DISABLED_TERMINAL_IMAGE_PROOF")
	}
	if j.TerminalImageID != "" && (!regexp.MustCompile(`^sha256:[a-f0-9]{64}$`).MatchString(j.TerminalImageID) || j.ControllerImageID == "") {
		return errors.New("INVALID_TERMINAL_RUNTIME_IMAGE_PROOF")
	}
	if (j.DinDImageID == "") != (j.DinDOriginalID == "") || (j.DinDImageID != "" && (!dockerImageDigest.MatchString(j.DinDImageID) || !regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString(j.DinDOriginalID))) {
		return errors.New("INVALID_DIND_OUTER_IMAGE_OR_CONTAINER_PROOF")
	}
	if _, err := time.Parse(time.RFC3339Nano, j.CreatedAt); err != nil {
		return errors.New("INVALID_CREATED_AT")
	}
	if j.PendingAt != "" {
		if _, err := time.Parse(time.RFC3339Nano, j.PendingAt); err != nil {
			return errors.New("INVALID_PENDING_AT")
		}
	}
	if _, err := time.Parse(time.RFC3339Nano, j.UpdatedAt); err != nil {
		return errors.New("INVALID_UPDATED_AT")
	}
	expected, err := j.digest()
	if err != nil {
		return err
	}
	if expected != j.Checksum {
		return errors.New("GO_UPDATE_JOURNAL_CHECKSUM_MISMATCH")
	}
	return nil
}

// JournalStore shares the canonical host-upgrade.lock with the existing JS
// manager. It never clears a legacy lock or assumes that a v1 file is v2.
type JournalStore struct {
	Registry   instances.Registry
	InstanceID string
}

func (s JournalStore) lockDir() (string, error) {
	base, err := s.Registry.Dir(s.InstanceID)
	if err != nil {
		return "", err
	}
	maintenance := filepath.Join(base, "maintenance")
	if err := hostpath.NoSymlinkPath(maintenance); err != nil {
		return "", err
	}
	lock := filepath.Join(maintenance, "host-upgrade.lock")
	if err := hostpath.NoSymlinkPath(lock); err != nil {
		return "", err
	}
	return lock, nil
}
func (s JournalStore) Read() (DurableJournal, error) {
	lock, err := s.lockDir()
	if err != nil {
		return DurableJournal{}, err
	}
	raw, err := hostpath.SafeFile(filepath.Join(lock, "journal.json"))
	if err != nil {
		return DurableJournal{}, err
	}
	var journal DurableJournal
	if err := json.Unmarshal(raw, &journal); err != nil {
		return DurableJournal{}, errors.New("GO_UPDATE_JOURNAL_INVALID_JSON")
	}
	if journal.InstanceID != s.InstanceID {
		return DurableJournal{}, errors.New("GO_UPDATE_JOURNAL_WRONG_INSTANCE")
	}
	if err := journal.validate(); err != nil {
		return DurableJournal{}, err
	}
	return journal, nil
}
func syncDirectory(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
func writeJournal(path string, j DurableJournal, exclusive bool) error {
	if err := j.seal(); err != nil {
		return err
	}
	if err := j.validate(); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	if len(raw) > 2<<20 {
		return errors.New("UPDATE_JOURNAL_TOO_LARGE")
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".go-journal-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(raw); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if exclusive {
		// The lock directory must be freshly created by Create; no preexisting
		// journal is ever silently overwritten on initial acquisition.
		_, statErr := os.Lstat(path)
		if statErr == nil {
			return errors.New("OPERATION_CONFLICT")
		}
		if !os.IsNotExist(statErr) {
			return statErr
		}
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(path))
}

// Create is an internal preparation primitive, NOT a callable update command.
// Its caller must already have reverified Docker, source release and backup.
// Creating a journal without these checks is prohibited by the host ownership contract.
func (s JournalStore) Create(j DurableJournal) error {
	if err := verifyJournalDeployment(s.Registry.Home, j); err != nil {
		return err
	}
	if j.InstanceID != s.InstanceID || j.Phase != Planned || j.LastVerifiedStep != "" || j.PendingStep != "" || j.PendingAt != "" || len(j.StepReceipts) != 0 || j.CoreActivationStarted {
		return errors.New("INVALID_NEW_UPDATE_JOURNAL")
	}
	if j.NativeV2Candidates != nil && j.NativeV2Candidates.validateSelection(j.InstanceID, j.EngineID, j.TargetRelease, j.NativeV2Candidates.Architecture, j.nativeRuntimeDisabled()) != nil {
		return errors.New("INVALID_NATIVE_V2_CANDIDATE_PROOF")
	}
	if err := j.validateNativeV2Mounts(); err != nil {
		return err
	}
	if err := j.validateNativeV2Reconciliation(); err != nil {
		return err
	}
	inst, err := s.Registry.Read(s.InstanceID)
	if err != nil {
		return err
	}
	project, err := inst.Project()
	if err != nil {
		return err
	}
	if inst.ActiveRelease == nil || *inst.ActiveRelease != j.SourceRelease || project != j.Project || inst.Status != "running" {
		return errors.New("CURRENT_INSTANCE_IDENTITY_MISMATCH")
	}
	if err = j.verifyConfigurationSource(s.Registry, inst); err != nil {
		return err
	}
	lock, err := s.lockDir()
	if err != nil {
		return err
	}
	parent := filepath.Dir(lock)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	// Publish complete journals atomically. Serialize all canonical
	// creators on the parent directory and never replace an existing lock.
	parentFD, err := os.Open(parent)
	if err != nil {
		return err
	}
	defer parentFD.Close()
	if err = syscall.Flock(int(parentFD.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("OPERATION_CONFLICT: %w", err)
	}
	defer syscall.Flock(int(parentFD.Fd()), syscall.LOCK_UN)
	if _, err = os.Lstat(lock); err == nil {
		return errors.New("OPERATION_CONFLICT")
	} else if !os.IsNotExist(err) {
		return err
	}
	// Only unpublished journal staging trees can be retired under the
	// same parent flock used to publish the authoritative journal.
	entries, err := os.ReadDir(parent)
	if err != nil {
		return err
	}
	stagingName := regexp.MustCompile(`^\.host-upgrade-preparing-[0-9]+$`)
	for _, entry := range entries {
		if stagingName.MatchString(entry.Name()) {
			if err = retirePreparationTree(filepath.Join(parent, entry.Name())); err != nil {
				return err
			}
		}
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	j.Schema = journalSchema
	j.CreatedAt = now
	j.UpdatedAt = now
	empty := sha256.Sum256([]byte("planned-no-external-proof"))
	j.EvidenceDigest = hex.EncodeToString(empty[:])
	if err = j.seal(); err != nil {
		return err
	}
	if err = j.validate(); err != nil {
		return err
	}
	temp, err := os.MkdirTemp(parent, ".host-upgrade-preparing-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	if err = writeJournal(filepath.Join(temp, "journal.json"), j, true); err != nil {
		return err
	}
	if _, err = os.Lstat(lock); err == nil {
		return errors.New("OPERATION_CONFLICT")
	} else if !os.IsNotExist(err) {
		return err
	}
	if err = os.Rename(temp, lock); err != nil {
		return err
	}
	return syncDirectory(parent)
}

// RecordEvidence records a verified transition. It never invents IDs or proofs;
// failure retains the original journal and update lock for recovery.
func (s JournalStore) RecordEvidence(operationID, engineID string, next Phase, evidence []byte) (DurableJournal, error) {
	original, err := s.Read()
	if err != nil {
		return DurableJournal{}, err
	}
	if original.OperationID != operationID || original.EngineID != engineID {
		return original, errors.New("UPDATE_TRANSACTION_IDENTITY_CHANGED")
	}
	if original.PendingStep != "" && original.PendingStep != next {
		return original, errors.New("PENDING_OPERATION_MUST_BE_RECONCILED")
	}
	if len(evidence) == 0 || len(evidence) > 64<<10 {
		return original, errors.New("MISSING_OR_OVERSIZED_TRANSITION_PROOF")
	}
	if expected, ok := nextJournalPhase(original); !ok || expected != next {
		return original, fmt.Errorf("UNSAFE_PHASE_TRANSITION: %s -> %s", original.Phase, next)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if original.SourceManifestSHA256 != "" {
		original.StepReceipts = append(original.StepReceipts, stepReceipt{Phase: next, IntentAt: original.PendingAt, VerifiedAt: now, SHA256: hashBytes(evidence)})
	}
	original.Phase = next
	original.PendingStep = ""
	original.PendingAt = ""
	original.LastVerifiedStep = next
	if next == CoreStarting {
		original.CoreActivationStarted = true
	}
	if err = original.validateNativeV2Reconciliation(); err != nil {
		return original, err
	}
	original.UpdatedAt = now
	sum := sha256.Sum256(evidence)
	original.EvidenceDigest = hex.EncodeToString(sum[:])
	lock, err := s.lockDir()
	if err != nil {
		return DurableJournal{}, err
	}
	if err := writeJournal(filepath.Join(lock, "journal.json"), original, false); err != nil {
		return DurableJournal{}, err
	}
	original.Checksum, _ = original.digest()
	return original, nil
}

// PrepareStep is always fsync'd before an external mutating side effect.
// Pending steps may only be completed from independent observations after a
// crash; a resume must never blindly replay the original Docker/RPC action.
func (s JournalStore) PrepareStep(operationID, engineID string, next Phase) (DurableJournal, error) {
	j, err := s.Read()
	if err != nil {
		return DurableJournal{}, err
	}
	if j.OperationID != operationID || j.EngineID != engineID {
		return j, errors.New("UPDATE_TRANSACTION_IDENTITY_CHANGED")
	}
	if j.PendingStep != "" {
		return j, errors.New("PENDING_OPERATION_REQUIRES_RECONCILIATION")
	}
	if expected, ok := nextJournalPhase(j); !ok || expected != next {
		return j, errors.New("UNSAFE_PHASE_TRANSITION")
	}
	// The new Core may begin irreversible database migrations as soon as
	// Docker accepts a start. Persist the irreversible boundary BEFORE the
	// docker start call, not only after a successful readiness observation.
	if next == CoreStarting {
		j.CoreActivationStarted = true
	}
	j.PendingStep = next
	j.PendingAt = time.Now().UTC().Format(time.RFC3339Nano)
	j.UpdatedAt = j.PendingAt
	lock, err := s.lockDir()
	if err != nil {
		return j, err
	}
	if err := writeJournal(filepath.Join(lock, "journal.json"), j, false); err != nil {
		return j, err
	}
	j.Checksum, _ = j.digest()
	return j, nil
}

// A receipt preserves each independently verified transition in the same
// checksummed journal. PendingAt is the durable write-ahead intent; a purely
// observed transition has no intent. Never persist potentially secret RPC data.
type stepReceipt struct {
	Phase      Phase  `json:"phase"`
	IntentAt   string `json:"intentAt,omitempty"`
	VerifiedAt string `json:"verifiedAt"`
	SHA256     string `json:"sha256"`
}

func (j DurableJournal) validateStepReceipts() error {
	if j.SourceManifestSHA256 == "" {
		if len(j.StepReceipts) != 0 {
			return errors.New("UNEXPECTED_STEP_RECEIPTS")
		}
		return nil
	}
	if len(j.StepReceipts) > len(succession)+1 {
		return errors.New("UPDATE_STEP_RECEIPTS_OVERSIZED")
	}
	cursor := j
	cursor.Phase = Planned
	for _, r := range j.StepReceipts {
		expected, ok := nextJournalPhase(cursor)
		if !ok || r.Phase != expected {
			return errors.New("UPDATE_STEP_RECEIPT_SEQUENCE_INVALID")
		}
		verified, err := time.Parse(time.RFC3339Nano, r.VerifiedAt)
		if err != nil || !releaseFileDigest.MatchString(r.SHA256) {
			return errors.New("UPDATE_STEP_RECEIPT_INVALID")
		}
		if r.IntentAt != "" {
			intent, e := time.Parse(time.RFC3339Nano, r.IntentAt)
			if e != nil || intent.After(verified) {
				return errors.New("UPDATE_STEP_INTENT_INVALID")
			}
		}
		cursor.Phase = r.Phase
	}
	if len(j.StepReceipts) > 0 && j.StepReceipts[len(j.StepReceipts)-1].SHA256 != j.EvidenceDigest {
		return errors.New("UPDATE_STEP_RECEIPT_EVIDENCE_MISMATCH")
	}
	if cursor.Phase != j.Phase {
		return errors.New("UPDATE_STEP_RECEIPT_PHASE_MISMATCH")
	}
	return nil
}
