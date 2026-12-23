package narstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"nelvi/internal/lockservice"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"nelvi/internal/nar"
)

const StateVersion uint64 = 1
const stateFilename = "nar-store.cbor"

// ErrInstallationChanged indicates that the installed revision no longer matches
// the revision inspected by the operator. No artifact or state is committed.
var ErrInstallationChanged = errors.New("NAR installation changed since inspection")

const (
	SourceTypeCore         = "core"
	SourceTypeDistribution = "distribution"
	SourceTypeDeployment   = "deployment"
	SourceTypeManual       = "manual"
)

// ArtifactPolicy describes lifecycle policy independently from artifact
// provenance. Provenance answers where an installation came from; policy
// answers what operators may do with it.
type ArtifactPolicy struct {
	DeploymentProtected bool `json:"deploymentProtected,omitempty"`
	Required            bool `json:"required"`
	Removable           bool `json:"removable"`
	Disableable         bool `json:"disableable"`
	Replaceable         bool `json:"replaceable"`
	Managed             bool `json:"managed"`
}

func manualArtifactPolicy() ArtifactPolicy {
	return ArtifactPolicy{Removable: true, Disableable: true, Replaceable: true}
}

func lockedManagedArtifactPolicy() ArtifactPolicy {
	return ArtifactPolicy{Required: true, Managed: true}
}

type Component struct {
	ID                string                 `json:"id"`
	Kind              string                 `json:"kind"`
	Format            string                 `json:"format"`
	Version           string                 `json:"version"`
	Name              string                 `json:"name"`
	SHA256            string                 `json:"sha256"`
	Signed            bool                   `json:"signed"`
	Runtime           string                 `json:"runtime,omitempty"`
	PermissionCount   int                    `json:"permissionCount,omitempty"`
	WindowCount       int                    `json:"windowCount,omitempty"`
	WorkerCount       int                    `json:"workerCount,omitempty"`
	ScheduleCount     int                    `json:"scheduleCount,omitempty"`
	OAuthIntegrations []nar.OAuthIntegration `json:"oauthIntegrations,omitempty"`

	// The following fields are API view metadata. They are derived from the
	// owning installation and are intentionally not persisted in the component
	// record inside nar-store.cbor.
	InstallationID string `json:"installationId,omitempty"`
	OwnerName      string `json:"ownerName,omitempty"`
	SourceType     string `json:"sourceType,omitempty"`
	BundleID       string `json:"bundleId,omitempty"`
	Managed        bool   `json:"managed,omitempty"`
	Enabled        bool   `json:"enabled,omitempty"`
	Status         string `json:"status,omitempty"`
}

type Installation struct {
	NativeAPKPublications []nar.NativeAPKPublication `json:"-"`
	DeploymentProtected   bool                       `json:"deploymentProtected,omitempty"`
	ID                    string                     `json:"id"`
	BundleID              string                     `json:"bundleId"`
	ArtifactKind          string                     `json:"artifactKind"`
	Format                string                     `json:"format"`
	SourceType            string                     `json:"sourceType"`
	Version               string                     `json:"version"`
	Name                  string                     `json:"name"`
	SHA256                string                     `json:"sha256"`
	Signed                bool                       `json:"signed"`
	Required              bool                       `json:"required"`
	Removable             bool                       `json:"removable"`
	Disableable           bool                       `json:"disableable"`
	Replaceable           bool                       `json:"replaceable"`
	Managed               bool                       `json:"managed"`
	ManagedSource         string                     `json:"managedSource,omitempty"`
	DesiredState          string                     `json:"desiredState,omitempty"`
	Mutable               bool                       `json:"mutable"`
	Enabled               bool                       `json:"enabled"`
	Status                string                     `json:"status"`
	Error                 string                     `json:"error,omitempty"`
	InstalledAt           time.Time                  `json:"installedAt"`
	UpdatedAt             time.Time                  `json:"updatedAt"`
	RollbackVersion       string                     `json:"rollbackVersion,omitempty"` // API-only: previous install, if restorable
	Components            []Component                `json:"components"`
	ComponentCount        int                        `json:"componentCount"`
	AppCount              int                        `json:"appCount"`
	ServiceCount          int                        `json:"serviceCount"`
	AddonCount            int                        `json:"addonCount"`
	// outdated marks an intact package in a format this Core no longer runs.
	outdated bool
}

type ArtifactPreview struct {
	Format                    string                         `json:"format"`
	Extension                 string                         `json:"extension"`
	ArtifactKind              string                         `json:"artifactKind"`
	ID                        string                         `json:"id"`
	Version                   string                         `json:"version"`
	Name                      string                         `json:"name"`
	Publisher                 string                         `json:"publisher,omitempty"`
	SHA256                    string                         `json:"sha256"`
	Signed                    bool                           `json:"signed"`
	PermissionCount           int                            `json:"permissionCount"`
	ComponentCount            int                            `json:"componentCount"`
	AppCount                  int                            `json:"appCount"`
	ServiceCount              int                            `json:"serviceCount"`
	AddonCount                int                            `json:"addonCount"`
	Components                []Component                    `json:"components"`
	NativeImages              []nar.NativeAppSpec            `json:"nativeImages,omitempty"`
	NativeInstallV2           bool                           `json:"nativeInstallV2,omitempty"`
	NativeInstallDeclarations []nar.NativeInstallDeclaration `json:"-"`
}

type storeState struct {
	Version              uint64
	Installations        []Installation
	DistributionRemovals []string
	Rollbacks            []Installation // last restorable manual release per package ID
	NativeImages         map[string]NativeImageRecord
	NativeInstallStages  map[string]nativeInstallStage
}

type Store struct {
	mu        sync.Mutex
	root      string
	statePath string
	index     *runtimeComponentIndex // guarded by mu; derived, never persisted
	onChange  atomic.Pointer[func()]
}

// OnChange registers the single observer of persisted package changes. It is
// called while the store is locked and must not block.
func (s *Store) OnChange(fn func()) { s.onChange.Store(&fn) }

func New(root string) (*Store, error) {
	if strings.TrimSpace(root) == "" {
		return nil, errors.New("NAR component store root is required")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return nil, err
	}
	s := &Store{root: abs, statePath: filepath.Join(abs, stateFilename)}
	if _, err := s.loadState(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) Root() string { return s.root }

func artifactKindForFormat(format string) string {
	switch format {
	case nar.FormatApp:
		return "app"
	case nar.FormatService:
		return "service"
	case nar.FormatAddon:
		return "addon"
	case nar.FormatBundle:
		return "bundle"
	default:
		return ""
	}
}

func extensionForArtifactKind(kind string) string {
	switch kind {
	case "app":
		return nar.ExtensionApp
	case "service":
		return nar.ExtensionService
	case "addon":
		return nar.ExtensionAddon
	case "bundle":
		return nar.ExtensionBundle
	default:
		return ".cbor"
	}
}

func componentFromDocument(document *nar.Document, hash string) Component {
	component := Component{
		ID: document.ID, Kind: artifactKindForFormat(document.Format), Format: document.Format,
		Version: document.Version, Name: document.Metadata.Name, SHA256: hash,
		Signed: document.Signature != nil, PermissionCount: len(document.Permissions),
	}
	switch {
	case document.App != nil:
		component.OAuthIntegrations = document.App.OAuthIntegrations
		component.Runtime = nar.ResourceTypeNexa
		if document.App.Type == nar.AppTypeNativeLinux {
			component.Runtime = nar.AppTypeNativeLinux
		}
		component.WindowCount = len(document.App.Windows)
		component.WorkerCount = len(document.App.Workers)
		component.ScheduleCount = len(document.App.Schedules)
	case document.Service != nil:
		component.Runtime = document.Service.Runtime
		component.WorkerCount = len(document.Service.Workers)
		component.ScheduleCount = len(document.Service.Schedules)
	case document.Addon != nil:
		component.Runtime = document.Addon.Runtime
		component.WorkerCount = len(document.Addon.Workers)
		component.ScheduleCount = len(document.Addon.Schedules)
	}
	return component
}

func countComponents(components []Component) (apps, services, addons int) {
	for _, component := range components {
		switch component.Kind {
		case "app":
			apps++
		case "service":
			services++
		case "addon":
			addons++
		}
	}
	return
}

func InspectArtifact(filename string, raw []byte) (ArtifactPreview, error) {
	if len(raw) == 0 {
		return ArtifactPreview{}, errors.New("empty NAR artifact")
	}
	if len(raw) > nar.MaxArtifactBytes {
		return ArtifactPreview{}, fmt.Errorf("NAR artifact exceeds %d bytes", nar.MaxArtifactBytes)
	}
	document, err := nar.Decode(raw)
	if err != nil {
		return ArtifactPreview{}, fmt.Errorf("decode NAR artifact: %w", err)
	}
	if expected := document.Extension(); expected == "" {
		return ArtifactPreview{}, fmt.Errorf("unsupported NAR format %q", document.Format)
	} else if ext := strings.ToLower(filepath.Ext(strings.TrimSpace(filename))); ext != "" && ext != expected {
		return ArtifactPreview{}, fmt.Errorf("NAR format %s requires %s extension", document.Format, expected)
	}
	preview := ArtifactPreview{
		Format: document.Format, Extension: document.Extension(), ArtifactKind: artifactKindForFormat(document.Format),
		ID: document.ID, Version: document.Version, Name: document.Metadata.Name, Publisher: document.Metadata.Publisher,
		SHA256: hashHex(raw), Signed: document.Signature != nil, PermissionCount: len(document.Permissions),
	}
	if document.Bundle != nil {
		components, artifacts, err := componentRecords(document)
		if err != nil {
			return ArtifactPreview{}, err
		}
		preview.Components = components
		for _, artifact := range artifacts {
			d, err := nar.Decode(artifact.raw)
			if err != nil {
				return ArtifactPreview{}, err
			}
			if d.App != nil && d.App.NativeInstall != nil {
				preview.NativeInstallV2 = true
				preview.NativeInstallDeclarations = append(preview.NativeInstallDeclarations, nar.NativeInstallDeclaration{AppID: d.ID, ArtifactSHA256: artifact.hash, Runtime: *d.App.Native, Install: *d.App.NativeInstall})
			} else if d.App != nil && d.App.Native != nil {
				preview.NativeImages = append(preview.NativeImages, *d.App.Native)
			}
		}
	} else {
		preview.Components = []Component{componentFromDocument(document, preview.SHA256)}
		if document.App != nil && document.App.NativeInstall != nil {
			preview.NativeInstallV2 = true
			preview.NativeInstallDeclarations = append(preview.NativeInstallDeclarations, nar.NativeInstallDeclaration{AppID: document.ID, ArtifactSHA256: preview.SHA256, Runtime: *document.App.Native, Install: *document.App.NativeInstall})
		} else if document.App != nil && document.App.Native != nil {
			preview.NativeImages = append(preview.NativeImages, *document.App.Native)
		}
	}
	sort.Slice(preview.NativeInstallDeclarations, func(i, j int) bool {
		return preview.NativeInstallDeclarations[i].AppID < preview.NativeInstallDeclarations[j].AppID
	})
	preview.ComponentCount = len(preview.Components)
	preview.AppCount, preview.ServiceCount, preview.AddonCount = countComponents(preview.Components)
	return preview, nil
}

func (s *Store) Install(filename string, raw []byte) (Installation, error) {
	preview, err := InspectArtifact(filename, raw)
	if err != nil {
		return Installation{}, err
	}
	if preview.ArtifactKind != "bundle" {
		return Installation{}, fmt.Errorf("NAR bundle installer requires %s", nar.ExtensionBundle)
	}
	return s.installArtifact(filename, raw, SourceTypeManual, true, "", manualArtifactPolicy())
}

// InstallArtifact installs any NAR v1 distribution artifact directly. Standalone
// .napp/.nservice/.naddon artifacts become one-component installations; an
// .nbundle keeps ownership of all embedded components.
func (s *Store) InstallArtifact(filename string, raw []byte) (Installation, error) {
	return s.installArtifact(filename, raw, SourceTypeManual, false, "", manualArtifactPolicy())
}

// InstallManualWithFinalize commits the package and the external organization
// assignment as one compensated operation. If the callback fails, the NAR
// installation state (including rollback history) is restored under the lock.
// The callback must not call narstore itself.
func (s *Store) InstallManualWithFinalize(ctx context.Context, filename string, raw []byte, bundleOnly bool, finalize func(Installation) error) (Installation, error) {
	return s.installArtifactWithFinalize(ctx, filename, raw, SourceTypeManual, bundleOnly, "", manualArtifactPolicy(), nil, finalize)
}

// InstallManualWithPrecondition atomically compares the currently installed SHA
// with the revision returned by nar.artifacts.inspect. An empty expected SHA
// requires that the package ID is not installed. A nil precondition retains
// compatibility with older deployment clients that did not perform a preview.
func (s *Store) InstallManualWithPrecondition(ctx context.Context, filename string, raw []byte, bundleOnly bool, expectedCurrentSHA256 *string, finalize func(Installation) error) (Installation, error) {
	return s.InstallManualWithNativePublications(ctx, filename, raw, bundleOnly, expectedCurrentSHA256, finalize, nil)
}

// InstallManualWithNativePublications is the internal, prepared commit path.
// Only the trusted Core install worker may supply controller receipts.
func (s *Store) InstallManualWithNativePublications(ctx context.Context, filename string, raw []byte, bundleOnly bool, expectedCurrentSHA256 *string, finalize func(Installation) error, publications []nar.NativeAPKPublication) (Installation, error) {
	return s.installArtifactWithFinalize(ctx, filename, raw, SourceTypeManual, bundleOnly, "", manualArtifactPolicy(), expectedCurrentSHA256, finalize, publications...)
}

// InstallManaged is the legacy bundle-only adapter for artifacts owned by the
// built distribution. It remains for migration tests but now records the same
// distribution provenance as prebuilt image artifacts.
func (s *Store) InstallManaged(filename string, raw []byte) (Installation, error) {
	return s.installArtifact(filename, raw, SourceTypeDistribution, true, "nelvi", lockedManagedArtifactPolicy())
}

// InstallDistributionArtifact installs a prebuilt NAR v1 artifact selected by
// the active distribution manifest. Distribution provenance is independent of
// artifact kind: .napp, .nservice, .naddon and .nbundle all use the same source.
func (s *Store) InstallDistributionArtifact(filename string, raw []byte, source string, policy ArtifactPolicy) (Installation, error) {
	return s.installArtifact(filename, raw, SourceTypeDistribution, false, strings.TrimSpace(source), policy)
}

// ReconcileCoreArtifact installs an immutable NAPP compiled into the Core binary.
// Only internal bootstrap code calls this method; untrusted file/repository API
// installs always use the manual path and cannot acquire Core provenance.
// A legacy distribution-owned copy of the same app ID is migrated in place.
func (s *Store) ReconcileCoreArtifact(filename string, raw []byte) (Installation, bool, error) {
	preview, err := InspectArtifact(filename, raw)
	if err != nil {
		return Installation{}, false, err
	}
	if preview.ArtifactKind != "app" {
		return Installation{}, false, fmt.Errorf("Core artifact %s must be a NAPP", preview.ID)
	}
	previous, found, err := s.Get(preview.ID)
	if err != nil {
		return Installation{}, false, err
	}
	if found && previous.SourceType == SourceTypeCore && previous.SHA256 == preview.SHA256 &&
		previous.Required && !previous.Removable && !previous.Disableable && !previous.Replaceable && previous.Managed && previous.Enabled && previous.Status != "broken" {
		return previous, false, nil
	}
	inst, err := s.installArtifact(filename, raw, SourceTypeCore, false, "core/"+preview.ID, lockedManagedArtifactPolicy())
	return inst, err == nil, err
}

// ReconcileDistributionArtifact converges one manifest-selected distribution
// artifact without rewriting unchanged installation state on every startup.
// Missing artifacts are materialized, changed bytes/policy/source metadata are
// refreshed and broken content-addressed state is repaired from the immutable
// distribution image. A disabled distribution installation stays disabled when
// the new policy still allows disabling; required+non-disableable artifacts are
// therefore restored to the enabled desired state.
//
// Optional distribution artifacts can carry a persisted local removal intent.
// Reconciliation respects that intent while the artifact remains optional; a
// later required policy explicitly wins and clears the intent so the immutable
// distribution image can restore the artifact.
func (s *Store) ReconcileDistributionArtifact(filename string, raw []byte, source string, policy ArtifactPolicy) (Installation, bool, error) {
	preview, err := InspectArtifact(filename, raw)
	if err != nil {
		return Installation{}, false, err
	}
	source = strings.TrimSpace(source)
	removed, err := s.DistributionRemovalRecorded(preview.ID)
	if err != nil {
		return Installation{}, false, err
	}
	if removed && !policy.Required {
		return Installation{}, false, nil
	}
	if removed && policy.Required {
		if err := s.clearDistributionRemoval(preview.ID); err != nil {
			return Installation{}, false, err
		}
	}
	existing, found, err := s.Get(preview.ID)
	if err != nil {
		return Installation{}, false, err
	}
	expectedDesiredState := ""
	if policy.Required && !policy.Disableable {
		expectedDesiredState = "enabled"
	}
	if found && existing.SourceType == SourceTypeDistribution &&
		strings.TrimSpace(existing.ManagedSource) == source &&
		existing.SHA256 == preview.SHA256 &&
		existing.Required == policy.Required && existing.Removable == policy.Removable &&
		existing.Disableable == policy.Disableable && existing.Replaceable == policy.Replaceable &&
		existing.Managed == policy.Managed && existing.DeploymentProtected == policy.DeploymentProtected && existing.DesiredState == expectedDesiredState &&
		(existing.Status != "broken" || !policy.Required) && (!policy.Required || policy.Disableable || existing.Enabled) {
		return existing, false, nil
	}

	preserveDisabled := found && existing.SourceType == SourceTypeDistribution && !existing.Enabled && policy.Disableable
	installed, err := s.InstallDistributionArtifact(filename, raw, source, policy)
	if err != nil {
		return Installation{}, false, err
	}
	if preserveDisabled {
		installed, err = s.SetEnabled(context.Background(), installed.ID, false)
		if err != nil {
			return Installation{}, false, err
		}
	}
	return installed, true, nil
}

// InstallDeployment installs or refreshes a Docker/deployment managed NAR v1
// artifact. Deployment artifacts may be .napp, .nservice, .naddon or .nbundle
// and are always kept enabled by the deployment reconciler.
func (s *Store) InstallDeployment(filename string, raw []byte, source string) (Installation, error) {
	return s.installArtifact(filename, raw, SourceTypeDeployment, false, strings.TrimSpace(source), lockedManagedArtifactPolicy())
}

func (s *Store) installArtifact(filename string, raw []byte, sourceType string, bundleOnly bool, managedSource string, policy ArtifactPolicy) (Installation, error) {
	return s.installArtifactWithFinalize(context.Background(), filename, raw, sourceType, bundleOnly, managedSource, policy, nil, nil)
}

func (s *Store) installArtifactWithFinalize(ctx context.Context, filename string, raw []byte, sourceType string, bundleOnly bool, managedSource string, policy ArtifactPolicy, expectedCurrentSHA256 *string, finalize func(Installation) error, publications ...nar.NativeAPKPublication) (Installation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	preview, err := InspectArtifact(filename, raw)
	if err != nil {
		return Installation{}, err
	}
	if bundleOnly && preview.ArtifactKind != "bundle" {
		return Installation{}, fmt.Errorf("managed/legacy bundle install requires %s", nar.ExtensionBundle)
	}
	document, err := nar.Decode(raw)
	if err != nil {
		return Installation{}, fmt.Errorf("decode NAR artifact: %w", err)
	}
	now := time.Now().UTC()
	components := append([]Component(nil), preview.Components...)
	artifacts := []componentArtifact{}
	if document.Bundle != nil {
		_, artifacts, err = componentRecords(document)
		if err != nil {
			return Installation{}, err
		}
	}
	if sourceType != SourceTypeCore && sourceType != SourceTypeDistribution && sourceType != SourceTypeDeployment && sourceType != SourceTypeManual {
		return Installation{}, fmt.Errorf("invalid NAR provenance %q", sourceType)
	}
	desiredState := ""
	if policy.Required && !policy.Disableable {
		desiredState = "enabled"
	}
	// BundleID is retained as the runtime ownership namespace for compatibility.
	// For standalone artifacts the component owns its own namespace.
	next := Installation{
		ID: document.ID, BundleID: document.ID, ArtifactKind: preview.ArtifactKind, Format: document.Format, SourceType: sourceType, DeploymentProtected: policy.DeploymentProtected,
		Version: document.Version, Name: document.Metadata.Name, SHA256: preview.SHA256,
		Signed: document.Signature != nil, Required: policy.Required, Removable: policy.Removable, Disableable: policy.Disableable, Replaceable: policy.Replaceable, Managed: policy.Managed, ManagedSource: managedSource, DesiredState: desiredState, Mutable: policy.Removable || policy.Disableable, Enabled: true, Status: "enabled",
		InstalledAt: now, UpdatedAt: now, Components: components,
	}
	next.NativeAPKPublications = canonicalNativeAPKPublications(publications)
	next.ComponentCount = len(components)
	next.AppCount, next.ServiceCount, next.AddonCount = countComponents(components)

	state, err := s.loadState()
	if err != nil {
		return Installation{}, err
	}
	if err := requirePreparedNativeBuilds(state, preview, publications...); err != nil {
		return Installation{}, err
	}
	if preview.NativeInstallV2 && expectedCurrentSHA256 == nil {
		return Installation{}, errors.New("native APK commit requires an exact current revision precondition")
	}
	// Guard the state inside the narstore mutex, not just the HTTP handler's
	// lock: repository/deployment and other writers must not race a stale
	// file-install preview into replacing an unexpected revision.
	if expectedCurrentSHA256 != nil {
		wanted := strings.ToLower(strings.TrimSpace(*expectedCurrentSHA256))
		found := false
		for _, previous := range state.Installations {
			if previous.ID == next.ID {
				found = true
				if strings.ToLower(previous.SHA256) != wanted {
					return Installation{}, ErrInstallationChanged
				}
				break
			}
		}
		if !found && wanted != "" {
			return Installation{}, ErrInstallationChanged
		}
		if found && wanted == "" {
			return Installation{}, ErrInstallationChanged
		}
	}
	replaced := -1
	for i := range state.Installations {
		if state.Installations[i].ID == next.ID {
			existing := state.Installations[i]
			existingSourceType := canonicalSourceType(existing.SourceType, existing.Managed)
			sameOwner := existingSourceType == sourceType && strings.TrimSpace(existing.ManagedSource) == strings.TrimSpace(managedSource)
			// A distribution artifact is identified by its stable NAR id inside the
			// active distribution. Moving the file within a newer image must not be
			// treated as a cross-owner replacement merely because managedSource changed.
			if existingSourceType == SourceTypeDistribution && sourceType == SourceTypeDistribution {
				sameOwner = true
			}
			// Core-embedded upgrade of a legacy distribution-owned system app.
			// No reverse takeover is permitted once provenance becomes Core.
			if sourceType == SourceTypeCore && existingSourceType == SourceTypeDistribution {
				sameOwner = true
			}
			if !sameOwner && !existing.Replaceable {
				return Installation{}, fmt.Errorf("NAR installation %s is not replaceable", next.ID)
			}
			if existingSourceType == SourceTypeManual && sourceType == SourceTypeManual && existing.Replaceable && existing.SHA256 != next.SHA256 {
				// Fail closed if the old bytes are not intact: otherwise we would
				// commit a release without a usable recovery point.
				checked := s.inspectInstallation(existing)
				switch {
				case checked.outdated:
					state.Rollbacks = discardRollback(state.Rollbacks, next.ID)
				case checked.Status == "broken":
					return Installation{}, fmt.Errorf("cannot preserve rollback for %s: %s", existing.ID, checked.Error)
				default:
					state.Rollbacks = replaceRollback(state.Rollbacks, existing)
				}
			} else if existing.SHA256 != next.SHA256 {
				state.Rollbacks = discardRollback(state.Rollbacks, next.ID)
			}
			// Retain an operator-disabled state across a package update.
			if !existing.Enabled && policy.Disableable {
				next.Enabled, next.Status = false, "disabled"
			}
			replaced = i
			next.InstalledAt = state.Installations[i].InstalledAt
			break
		}
	}
	if err := resolveManagedComponentConflicts(state.Installations, next, next.ID, now); err != nil {
		return Installation{}, err
	}
	if err := validateActiveComponentIDs(state.Installations, next, next.ID); err != nil {
		return Installation{}, err
	}
	if err := s.writeArtifact(preview.SHA256, document.Extension(), raw); err != nil {
		return Installation{}, err
	}
	for _, artifact := range artifacts {
		if err := s.writeArtifact(artifact.hash, artifact.extension, artifact.raw); err != nil {
			return Installation{}, err
		}
	}
	if replaced >= 0 {
		state.Installations[replaced] = next
	} else {
		state.Installations = append(state.Installations, next)
	}
	if sourceType == SourceTypeDistribution {
		state.DistributionRemovals = removeString(state.DistributionRemovals, next.ID)
	}
	// Keep the exact previous persisted state, including an older rollback slot.
	// This avoids a failed organization assignment leaving a half-upgraded app.
	var previous storeState
	if finalize != nil {
		previous, err = s.loadState()
		if err != nil {
			return Installation{}, err
		}
	}
	if err := s.saveState(ctx, state); err != nil {
		return Installation{}, err
	}
	installed := s.inspectInstallation(next)
	if finalize != nil {
		if err := finalize(installed); err != nil {
			if restoreErr := s.saveState(context.Background(), previous); restoreErr != nil {
				return Installation{}, fmt.Errorf("finalize installation %s: %v; restore previous NAR state failed: %w", next.ID, err, restoreErr)
			}
			return Installation{}, fmt.Errorf("finalize installation %s: %w (previous NAR state restored)", next.ID, err)
		}
	}
	return installed, nil
}

// A single pinned revision is retained for each manually replaceable package.
// Keeping this in the same atomic state transaction as the new installation
// makes the backup survive restarts and prevents orphaned update metadata.
func discardRollback(items []Installation, id string) []Installation {
	out := make([]Installation, 0, len(items))
	for _, item := range items {
		if item.ID != id {
			out = append(out, item)
		}
	}
	return out
}

func replaceRollback(items []Installation, previous Installation) []Installation {
	return append(discardRollback(items, previous.ID), previous)
}

func (s *Store) withRollback(inst Installation, state storeState) Installation {
	checked := s.inspectInstallation(inst)
	if checked.SourceType != SourceTypeManual || !checked.Replaceable {
		return checked
	}
	for _, previous := range state.Rollbacks {
		if previous.ID == checked.ID && previous.SHA256 != checked.SHA256 && previous.ArtifactKind == checked.ArtifactKind &&
			s.inspectInstallation(previous).Status != "broken" {
			checked.RollbackVersion = previous.Version
			break
		}
	}
	return checked
}

// Rollback restores the last pinned manual revision in one atomic state write.
// A rollback is one-shot: the faulty version is not made the next recovery
// target. App state/data are not modified by a package rollback.
func (s *Store) Rollback(id string) (Installation, error) {
	return s.RollbackWithPrecondition(context.Background(), id, "", "")
}
func (s *Store) RollbackWithPrecondition(ctx context.Context, id, currentSHA, previousSHA string) (Installation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadState()
	if err != nil {
		return Installation{}, err
	}
	id = strings.TrimSpace(id)
	index := -1
	for i := range state.Installations {
		if state.Installations[i].ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		return Installation{}, fmt.Errorf("NAR installation %q not found", id)
	}
	if currentSHA != "" && currentSHA != state.Installations[index].SHA256 {
		return Installation{}, ErrInstallationChanged
	}
	current := state.Installations[index]
	if canonicalSourceType(current.SourceType, current.Managed) != SourceTypeManual || !current.Replaceable {
		return Installation{}, fmt.Errorf("NAR installation %s cannot be rolled back", id)
	}
	for _, previous := range state.Rollbacks {
		if previous.ID != id {
			continue
		}
		if previousSHA != "" && previousSHA != previous.SHA256 {
			return Installation{}, ErrInstallationChanged
		}
		if previous.ArtifactKind != current.ArtifactKind || previous.SHA256 == current.SHA256 || previous.SourceType != SourceTypeManual {
			return Installation{}, fmt.Errorf("invalid rollback snapshot for %s", id)
		}
		if checked := s.inspectInstallation(previous); checked.Status == "broken" {
			return Installation{}, fmt.Errorf("rollback bytes for %s are damaged: %s", id, checked.Error)
		}
		raw, e := os.ReadFile(s.artifactPath(previous.SHA256, extensionForArtifactKind(previous.ArtifactKind)))
		if e != nil {
			return Installation{}, e
		}
		preview, e := InspectArtifact("", raw)
		if e != nil {
			return Installation{}, e
		}
		if e = requirePreparedNativeBuilds(state, preview); e != nil {
			return Installation{}, e
		}
		restored := previous
		restored.InstalledAt = current.InstalledAt
		restored.UpdatedAt = time.Now().UTC()
		if err := validateActiveComponentIDs(state.Installations, restored, id); err != nil {
			return Installation{}, err
		}
		state.Installations[index] = restored
		state.Rollbacks = discardRollback(state.Rollbacks, id)
		if err := s.saveState(ctx, state); err != nil {
			return Installation{}, err
		}
		return s.inspectInstallation(restored), nil
	}
	return Installation{}, fmt.Errorf("no rollback snapshot for NAR installation %s", id)
}

func (s *Store) List() ([]Installation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadState()
	if err != nil {
		return nil, err
	}
	out := make([]Installation, 0, len(state.Installations))
	for _, inst := range state.Installations {
		out = append(out, s.withRollback(inst, state))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// InstallationsAtGeneration reads authoritative persisted installation metadata.
// An uninstall always saves state even when the last installation is removed;
// a missing state file is therefore never evidence that a known generation
// was uninstalled. No artifact inspection or runtime index is needed here.
func (s *Store) InstallationsAtGeneration(at time.Time) ([]Installation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadStateAllowMissing(false)
	if err != nil {
		return nil, err
	}
	var result []Installation
	for _, inst := range state.Installations {
		if inst.InstalledAt.Equal(at) {
			result = append(result, inst)
		}
	}
	return result, nil
}

func (s *Store) Get(id string) (Installation, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadState()
	if err != nil {
		return Installation{}, false, err
	}
	id = strings.TrimSpace(id)
	for _, inst := range state.Installations {
		if inst.ID == id {
			return s.withRollback(inst, state), true, nil
		}
	}
	return Installation{}, false, nil
}

func (s *Store) SetEnabled(ctx context.Context, id string, enabled bool) (Installation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadState()
	if err != nil {
		return Installation{}, err
	}
	id = strings.TrimSpace(id)
	index := -1
	for i := range state.Installations {
		if state.Installations[i].ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		return Installation{}, fmt.Errorf("NAR installation %q not found", id)
	}
	candidate := state.Installations[index]
	if !enabled && !candidate.Disableable {
		return Installation{}, fmt.Errorf("NAR installation %s policy does not allow disabling", id)
	}
	if enabled {
		checked := s.inspectInstallation(candidate)
		if checked.Status == "broken" {
			return Installation{}, fmt.Errorf("NAR installation %s is broken: %s", id, checked.Error)
		}
		candidate.Enabled = true
		candidate.Status = "enabled"
		if err := validateActiveComponentIDs(state.Installations, candidate, candidate.ID); err != nil {
			return Installation{}, err
		}
	} else {
		candidate.Enabled = false
		candidate.Status = "disabled"
	}
	candidate.UpdatedAt = time.Now().UTC()
	state.Installations[index] = candidate
	if err := s.saveState(ctx, state); err != nil {
		return Installation{}, err
	}
	return s.inspectInstallation(candidate), nil
}

// DistributionRemovalRecorded reports whether an optional image-owned artifact
// has been intentionally removed locally. The marker is persisted in the same
// NAR store state as installations so it survives process/container restarts.
func (s *Store) DistributionRemovalRecorded(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadState()
	if err != nil {
		return false, err
	}
	id = strings.TrimSpace(id)
	for _, removedID := range state.DistributionRemovals {
		if removedID == id {
			return true, nil
		}
	}
	return false, nil
}

func (s *Store) clearDistributionRemoval(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadState()
	if err != nil {
		return err
	}
	next := removeString(state.DistributionRemovals, strings.TrimSpace(id))
	if len(next) == len(state.DistributionRemovals) {
		return nil
	}
	state.DistributionRemovals = next
	return s.saveState(context.Background(), state)
}

func removeString(values []string, target string) []string {
	if len(values) == 0 {
		return values
	}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value != target {
			out = append(out, value)
		}
	}
	return out
}

func appendUniqueString(values []string, value string) []string {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

func (s *Store) Uninstall(id string, deleteArtifacts bool) (Installation, error) {
	return s.UninstallWithFinalize(context.Background(), id, deleteArtifacts, nil)
}

// UninstallWithFinalize removes organizational grants before reporting success.
// A failed callback restores the complete prior NAR state, so a cleanup failure
// never permanently uninstalls a still-assigned package.
func (s *Store) UninstallWithFinalize(ctx context.Context, id string, deleteArtifacts bool, finalize func(Installation) error) (Installation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadState()
	if err != nil {
		return Installation{}, err
	}
	id = strings.TrimSpace(id)
	index := -1
	var removed Installation
	for i, inst := range state.Installations {
		if inst.ID == id {
			index, removed = i, inst
			break
		}
	}
	if index < 0 {
		return Installation{}, fmt.Errorf("NAR installation %q not found", id)
	}
	if !removed.Removable {
		return Installation{}, fmt.Errorf("NAR installation %s policy does not allow uninstall", id)
	}
	state.Installations = append(state.Installations[:index], state.Installations[index+1:]...)
	state.Rollbacks = discardRollback(state.Rollbacks, id)
	if canonicalSourceType(removed.SourceType, removed.Managed) == SourceTypeDistribution && !removed.Required {
		state.DistributionRemovals = appendUniqueString(state.DistributionRemovals, removed.ID)
	}
	var previous storeState
	if finalize != nil {
		previous, err = s.loadState()
		if err != nil {
			return Installation{}, err
		}
	}
	if err := s.saveState(ctx, state); err != nil {
		return Installation{}, err
	}
	if finalize != nil {
		if err := finalize(removed); err != nil {
			if restoreErr := s.saveState(context.Background(), previous); restoreErr != nil {
				return Installation{}, fmt.Errorf("finalize uninstall %s: %v; restore previous NAR state failed: %w", id, err, restoreErr)
			}
			return Installation{}, fmt.Errorf("finalize uninstall %s: %w (previous NAR state restored)", id, err)
		}
	}
	if deleteArtifacts {
		_ = s.gcLocked(state)
	}
	return removed, nil
}

func (s *Store) Components(enabledOnly bool) ([]Component, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index, err := s.runtimeIndexLocked()
	if err != nil {
		return nil, err
	}
	return index.componentViews(enabledOnly), nil
}

type ResolvedComponent struct {
	NativeAPKPublication nar.NativeAPKPublication
	InstalledAt          time.Time
	Enabled              bool
	BundleID             string
	BundleVersion        string
	Managed              bool
	Component            Component
	Document             *nar.Document
}

// ServiceArtifact returns the exact validated .nservice bytes from the content-addressed store.
// Container deployment uses the original artifact rather than re-encoding a decoded document.
func (s *Store) ServiceArtifact(componentID string) ([]byte, error) {
	resolved, err := s.ServiceComponent(componentID, true)
	if err != nil {
		return nil, err
	}
	if resolved.Document == nil || resolved.Document.Format != nar.FormatService {
		return nil, fmt.Errorf("NAR component %q is not a service", componentID)
	}
	raw, err := os.ReadFile(s.artifactPath(resolved.Component.SHA256, nar.ExtensionService))
	if err != nil {
		return nil, fmt.Errorf("read service artifact %q: %w", componentID, err)
	}
	return raw, nil
}

// AppComponents resolves enabled .napp components together with their owning
// .nbundle. The exact component bytes stay in the content-addressed store; NAR
// consumers operate on the validated document model and resource IDs only.
func (s *Store) ServiceComponents(enabledOnly bool) ([]ResolvedComponent, error) {
	return s.resolvedComponents(enabledOnly, nar.FormatService, "service")
}

func (s *Store) ServiceComponent(componentID string, enabledOnly bool) (ResolvedComponent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index, err := s.runtimeIndexLocked()
	if err != nil {
		return ResolvedComponent{}, err
	}
	if entry, found := index.lookup(strings.TrimSpace(componentID), enabledOnly, nar.FormatService); found {
		return entry.ResolvedComponent, nil
	}
	return ResolvedComponent{}, fmt.Errorf("NAR service component %q not found", componentID)
}

func (s *Store) resolvedComponents(enabledOnly bool, format, kind string) ([]ResolvedComponent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index, err := s.runtimeIndexLocked()
	if err != nil {
		return nil, err
	}
	return index.list(enabledOnly, format, kind), nil
}

func (s *Store) AppComponents(enabledOnly bool) ([]ResolvedComponent, error) {
	return s.resolvedComponents(enabledOnly, nar.FormatApp, "app")
}

// AppComponent is an O(1) component-ID index lookup; it does not enumerate
// unrelated apps or rehash/decode their artifacts on the request path.
func (s *Store) AppComponent(componentID string, enabledOnly bool) (ResolvedComponent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index, err := s.runtimeIndexLocked()
	if err != nil {
		return ResolvedComponent{}, err
	}
	if entry, found := index.lookup(strings.TrimSpace(componentID), enabledOnly, nar.FormatApp); found {
		return entry.ResolvedComponent, nil
	}
	return ResolvedComponent{}, fmt.Errorf("NAR app component %q not found", componentID)
}

func (s *Store) ResolvedComponent(componentID string, enabledOnly bool) (ResolvedComponent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index, err := s.runtimeIndexLocked()
	if err != nil {
		return ResolvedComponent{}, err
	}
	if entry, found := index.lookup(strings.TrimSpace(componentID), enabledOnly, ""); found {
		return entry.ResolvedComponent, nil
	}
	return ResolvedComponent{}, fmt.Errorf("NAR component %q not found", componentID)
}

func (s *Store) AddonComponents(enabledOnly bool) ([]ResolvedComponent, error) {
	return s.resolvedComponents(enabledOnly, nar.FormatAddon, "addon")
}

func (s *Store) AddonComponent(componentID string, enabledOnly bool) (ResolvedComponent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index, err := s.runtimeIndexLocked()
	if err != nil {
		return ResolvedComponent{}, err
	}
	if entry, found := index.lookup(strings.TrimSpace(componentID), enabledOnly, nar.FormatAddon); found {
		return entry.ResolvedComponent, nil
	}
	return ResolvedComponent{}, fmt.Errorf("NAR addon component %q not found", componentID)
}

func (s *Store) ComponentDocument(componentID string, enabledOnly bool) (*nar.Document, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index, err := s.runtimeIndexLocked()
	if err != nil {
		return nil, err
	}
	if entry, found := index.lookup(strings.TrimSpace(componentID), enabledOnly, ""); found {
		return entry.Document, nil // documents are immutable after validation
	}
	return nil, fmt.Errorf("NAR component %q not found", componentID)
}

func (s *Store) Resource(componentID, resourceID string, enabledOnly bool) (nar.Resource, error) {
	document, err := s.ComponentDocument(componentID, enabledOnly)
	if err != nil {
		return nar.Resource{}, err
	}
	resource, ok := document.Resource(strings.TrimSpace(resourceID))
	if !ok {
		return nar.Resource{}, fmt.Errorf("NAR resource %q not found in component %s", resourceID, componentID)
	}
	return resource, nil
}

type componentArtifact struct {
	hash      string
	extension string
	raw       []byte
}

func componentRecords(bundle *nar.Document) ([]Component, []componentArtifact, error) {
	records := make([]Component, 0, len(bundle.Bundle.Components))
	artifacts := make([]componentArtifact, 0, len(bundle.Bundle.Components))
	for _, embedded := range bundle.Bundle.Components {
		document, err := nar.Decode(embedded.Artifact)
		if err != nil {
			return nil, nil, fmt.Errorf("component %s: %w", embedded.ID, err)
		}
		hash := hex.EncodeToString(embedded.SHA256)
		record := componentFromDocument(document, hash)
		// Embedded kind is validated by NAR v1 and remains the bundle's declared kind.
		record.Kind = embedded.Kind
		records = append(records, record)
		artifacts = append(artifacts, componentArtifact{hash: hash, extension: document.Extension(), raw: append([]byte(nil), embedded.Artifact...)})
	}
	sort.Slice(records, func(i, j int) bool { return records[i].ID < records[j].ID })
	sort.Slice(artifacts, func(i, j int) bool { return artifacts[i].hash < artifacts[j].hash })
	return records, artifacts, nil
}

func canonicalSourceType(sourceType string, managed bool) string {
	switch sourceType {
	case SourceTypeCore:
		return SourceTypeCore
	case SourceTypeDistribution:
		return SourceTypeDistribution
	case SourceTypeDeployment:
		return SourceTypeDeployment
	case SourceTypeManual:
		return SourceTypeManual
	case "system", "managed":
		// RC2/RC3.0 persisted image-owned artifacts under the old system names.
		return SourceTypeDistribution
	case "standalone", "bundle":
		// Before RC3.1.2 artifact packaging and provenance shared one field.
		return SourceTypeManual
	case "":
		if managed {
			return SourceTypeDistribution
		}
		return SourceTypeManual
	default:
		return sourceType
	}
}

func installationPriority(inst Installation) int {
	switch canonicalSourceType(inst.SourceType, inst.Managed) {
	case SourceTypeCore:
		return 4
	case SourceTypeDistribution:
		return 3
	case SourceTypeDeployment:
		return 2
	default:
		return 1
	}
}

func componentsOverlap(a, b []Component) (string, bool) {
	ids := make(map[string]bool, len(a))
	for _, component := range a {
		ids[component.ID] = true
	}
	for _, component := range b {
		if ids[component.ID] {
			return component.ID, true
		}
	}
	return "", false
}

// resolveManagedComponentConflicts keeps the active component namespace unique.
// Provenance priority remains distribution > deployment > manual, while the current owner's explicit
// replaceable policy decides whether another provenance may displace it.
func resolveManagedComponentConflicts(existing []Installation, candidate Installation, replacementID string, now time.Time) error {
	candidatePriority := installationPriority(candidate)
	for i := range existing {
		current := &existing[i]
		if !current.Enabled || current.ID == replacementID {
			continue
		}
		componentID, overlap := componentsOverlap(current.Components, candidate.Components)
		if !overlap {
			continue
		}
		currentPriority := installationPriority(*current)
		if !current.Replaceable {
			return fmt.Errorf("NAR component id %s is provided by non-replaceable %s installation %s", componentID, current.SourceType, current.ID)
		}
		if candidatePriority <= currentPriority && candidate.SourceType == current.SourceType {
			return fmt.Errorf("NAR component id %s is already provided by %s installation %s", componentID, current.SourceType, current.ID)
		}
		current.Enabled = false
		current.Status = "disabled"
		current.UpdatedAt = now
	}
	return nil
}

// PruneDistribution removes image-owned distribution installations that are no
// longer selected by the current distribution manifest. Content-addressed
// artifacts are retained for rollback/audit and may be garbage-collected later.
func (s *Store) PruneDistribution(desiredIDs map[string]bool) ([]Installation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadState()
	if err != nil {
		return nil, err
	}
	kept := make([]Installation, 0, len(state.Installations))
	removed := make([]Installation, 0)
	for _, inst := range state.Installations {
		if canonicalSourceType(inst.SourceType, inst.Managed) == SourceTypeDistribution && !desiredIDs[inst.ID] {
			removed = append(removed, s.inspectInstallation(inst))
			continue
		}
		kept = append(kept, inst)
	}
	keptRemovals := make([]string, 0, len(state.DistributionRemovals))
	for _, id := range state.DistributionRemovals {
		if desiredIDs[id] {
			keptRemovals = append(keptRemovals, id)
		}
	}
	changed := len(removed) > 0 || len(keptRemovals) != len(state.DistributionRemovals)
	if !changed {
		return removed, nil
	}
	state.Installations = kept
	state.DistributionRemovals = keptRemovals
	if err := s.saveState(context.Background(), state); err != nil {
		return nil, err
	}
	return removed, nil
}

// PruneDeployment removes deployment-managed installations that are no longer
// present in the current Docker/deployment desired set. Content-addressed
// artifacts are retained for rollback/audit and may be garbage-collected later.
func (s *Store) PruneDeployment(desiredIDs map[string]bool) ([]Installation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadState()
	if err != nil {
		return nil, err
	}
	kept := make([]Installation, 0, len(state.Installations))
	removed := make([]Installation, 0)
	for _, inst := range state.Installations {
		if inst.SourceType == "deployment" && !desiredIDs[inst.ID] {
			removed = append(removed, s.inspectInstallation(inst))
			continue
		}
		kept = append(kept, inst)
	}
	if len(removed) == 0 {
		return removed, nil
	}
	state.Installations = kept
	if err := s.saveState(context.Background(), state); err != nil {
		return nil, err
	}
	return removed, nil
}

func validateActiveComponentIDs(existing []Installation, candidate Installation, replacementID string) error {
	owners := map[string]string{}
	for _, inst := range existing {
		if !inst.Enabled || inst.ID == replacementID {
			continue
		}
		for _, c := range inst.Components {
			owners[c.ID] = inst.ID
		}
	}
	for _, c := range candidate.Components {
		if owner, ok := owners[c.ID]; ok {
			return fmt.Errorf("NAR component id %s is already provided by enabled bundle %s", c.ID, owner)
		}
	}
	return nil
}

func (s *Store) inspectInstallation(inst Installation) Installation {
	out := inst
	if out.ArtifactKind == "" {
		out.ArtifactKind = "bundle"
	}
	if out.Format == "" {
		out.Format = nar.FormatBundle
	}
	out.SourceType = canonicalSourceType(out.SourceType, out.Managed)
	out.Mutable = out.Removable || out.Disableable
	if out.BundleID == "" {
		out.BundleID = out.ID
	}
	if !out.Enabled {
		out.Status = "disabled"
	} else {
		out.Status = "enabled"
	}
	verify := func(hash, ext string) ([]byte, error) {
		raw, err := os.ReadFile(s.artifactPath(hash, ext))
		if err != nil {
			return nil, err
		}
		if hashHex(raw) != hash {
			return nil, errors.New("artifact hash mismatch")
		}
		if _, err = nar.Decode(raw); err != nil {
			// The bytes are exactly those once installed, so the package is
			// intact but written for a package format this Core has dropped.
			out.outdated = true
			return nil, fmt.Errorf("package format is not supported by this version, install a current version: %w", err)
		}
		return raw, nil
	}
	if _, err := verify(out.SHA256, extensionForArtifactKind(out.ArtifactKind)); err != nil {
		out.Status, out.Error = "broken", "artifact: "+err.Error()
		return out
	}
	enriched := make([]Component, 0, len(out.Components))
	apkPreview := ArtifactPreview{Signed: out.Signed}
	for _, component := range out.Components {
		raw, err := verify(component.SHA256, extensionForKind(component.Kind))
		if err != nil {
			out.Status, out.Error = "broken", fmt.Sprintf("component %s: %v", component.ID, err)
			return out
		}
		document, err := nar.Decode(raw)
		if err != nil {
			out.Status, out.Error = "broken", fmt.Sprintf("component %s: %v", component.ID, err)
			return out
		}
		if document.App != nil && document.App.NativeInstall != nil {
			apkPreview.NativeInstallV2 = true
			apkPreview.NativeInstallDeclarations = append(apkPreview.NativeInstallDeclarations, nar.NativeInstallDeclaration{AppID: document.ID, ArtifactSHA256: component.SHA256})
		}
		detailed := componentFromDocument(document, component.SHA256)
		detailed.Kind = component.Kind
		enriched = append(enriched, detailed)
	}
	if err := validateNativeAPKPublications(apkPreview, out.NativeAPKPublications); err != nil {
		out.Status, out.Error = "broken", err.Error()
		return out
	}
	out.Components = enriched
	out.ComponentCount = len(out.Components)
	out.AppCount, out.ServiceCount, out.AddonCount = countComponents(out.Components)
	out.Error = ""
	return out
}

func (s *Store) writeArtifact(hash, extension string, raw []byte) error {
	if hashHex(raw) != hash {
		return errors.New("refusing to persist artifact with mismatching content hash")
	}
	path := s.artifactPath(hash, extension)
	if existing, err := os.ReadFile(path); err == nil {
		if hashHex(existing) != hash {
			return fmt.Errorf("content-addressed artifact %s is corrupt", path)
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	tmp, err := os.CreateTemp(s.root, ".nar-artifact-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		_ = tmp.Close()
		if !ok {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	ok = true
	return syncDir(s.root)
}

func (s *Store) artifactPath(hash, extension string) string {
	return filepath.Join(s.root, hash+extension)
}

func extensionForKind(kind string) string {
	switch kind {
	case "app":
		return nar.ExtensionApp
	case "service":
		return nar.ExtensionService
	case "addon":
		return nar.ExtensionAddon
	}
	return ".cbor"
}

func hashHex(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (s *Store) gcLocked(state storeState) error {
	referenced := map[string]bool{stateFilename: true}
	for _, stage := range state.NativeInstallStages {
		referenced[stage.SHA256+stage.Extension] = true
	}
	for _, inst := range append(append([]Installation(nil), state.Installations...), state.Rollbacks...) {
		kind := inst.ArtifactKind
		if kind == "" {
			kind = "bundle"
		}
		referenced[inst.SHA256+extensionForArtifactKind(kind)] = true
		for _, c := range inst.Components {
			referenced[c.SHA256+extensionForKind(c.Kind)] = true
		}
	}
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || referenced[entry.Name()] || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		if strings.HasSuffix(entry.Name(), nar.ExtensionBundle) || strings.HasSuffix(entry.Name(), nar.ExtensionApp) || strings.HasSuffix(entry.Name(), nar.ExtensionService) || strings.HasSuffix(entry.Name(), nar.ExtensionAddon) {
			_ = os.Remove(filepath.Join(s.root, entry.Name()))
		}
	}
	return nil
}

func (s *Store) loadState() (storeState, error) {
	return s.loadStateAllowMissing(true)
}

func (s *Store) loadStateAllowMissing(allowMissing bool) (storeState, error) {
	raw, err := os.ReadFile(s.statePath)
	if allowMissing && errors.Is(err, os.ErrNotExist) {
		return storeState{Version: StateVersion, Installations: []Installation{}, DistributionRemovals: []string{}, Rollbacks: []Installation{}}, nil
	}
	if err != nil {
		return storeState{}, err
	}
	value, err := nar.DecodeCanonical(raw)
	if err != nil {
		return storeState{}, fmt.Errorf("decode NAR component store state: %w", err)
	}
	root, ok := value.(map[string]any)
	if !ok {
		return storeState{}, errors.New("NAR component store root must be a CBOR map")
	}
	if err := onlyKeys(root, "version", "installations", "distributionRemovals", "rollbacks", "nativeImages", "nativeInstallStages"); err != nil {
		return storeState{}, err
	}
	version, ok := root["version"].(uint64)
	if !ok || version != StateVersion {
		return storeState{}, fmt.Errorf("unsupported NAR component store state version %v", root["version"])
	}
	array, ok := root["installations"].([]any)
	if !ok {
		return storeState{}, errors.New("NAR component store installations must be an array")
	}
	state := storeState{Version: version, Installations: make([]Installation, 0, len(array)), DistributionRemovals: []string{}}
	if rawRemovals, exists := root["distributionRemovals"]; exists {
		array, ok := rawRemovals.([]any)
		if !ok {
			return storeState{}, errors.New("NAR component store distributionRemovals must be an array")
		}
		seenRemovals := map[string]bool{}
		for _, item := range array {
			id, ok := item.(string)
			if !ok || !nar.ValidIdentifier(id) {
				return storeState{}, errors.New("NAR component store distribution removal id is invalid")
			}
			if seenRemovals[id] {
				return storeState{}, fmt.Errorf("duplicate NAR distribution removal id %s", id)
			}
			seenRemovals[id] = true
			state.DistributionRemovals = append(state.DistributionRemovals, id)
		}
	}
	ids := map[string]bool{}
	for _, item := range array {
		m, ok := item.(map[string]any)
		if !ok {
			return storeState{}, errors.New("NAR component store installation must be a map")
		}
		inst, err := installationFromMap(m)
		if err != nil {
			return storeState{}, err
		}
		if ids[inst.ID] {
			return storeState{}, fmt.Errorf("duplicate NAR installation id %s", inst.ID)
		}
		ids[inst.ID] = true
		state.Installations = append(state.Installations, inst)
	}
	if rawSnapshots, exists := root["rollbacks"]; exists {
		snapshots, ok := rawSnapshots.([]any)
		if !ok {
			return storeState{}, errors.New("NAR store rollbacks must be an array")
		}
		seen := make(map[string]bool)
		for _, item := range snapshots {
			m, ok := item.(map[string]any)
			if !ok {
				return storeState{}, errors.New("NAR rollback must be an installation map")
			}
			backup, err := installationFromMap(m)
			if err != nil {
				return storeState{}, fmt.Errorf("NAR rollback: %w", err)
			}
			if seen[backup.ID] || canonicalSourceType(backup.SourceType, backup.Managed) != SourceTypeManual {
				return storeState{}, fmt.Errorf("invalid duplicate or managed rollback for %s", backup.ID)
			}
			seen[backup.ID] = true
			state.Rollbacks = append(state.Rollbacks, backup)
		}
	}
	if rawStages, ok := root["nativeInstallStages"]; ok {
		state.NativeInstallStages, err = nativeInstallStagesFromMap(rawStages)
		if err != nil {
			return storeState{}, err
		}
	}
	if rawImages, ok := root["nativeImages"]; ok {
		state.NativeImages, err = nativeImagesFromMap(rawImages)
		if err != nil {
			return storeState{}, err
		}
	}
	return state, nil
}

func (s *Store) saveState(ctx context.Context, state storeState) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	state.Version = StateVersion
	sort.Slice(state.Installations, func(i, j int) bool { return state.Installations[i].ID < state.Installations[j].ID })
	arr := make([]any, 0, len(state.Installations))
	for _, inst := range state.Installations {
		arr = append(arr, installationMap(inst))
	}
	removals := append([]string(nil), state.DistributionRemovals...)
	sort.Strings(removals)
	removalValues := make([]any, 0, len(removals))
	for _, id := range removals {
		removalValues = append(removalValues, id)
	}
	// Retain the old on-disk shape for installations without rollback history.
	root := map[string]any{"version": state.Version, "installations": arr, "distributionRemovals": removalValues}
	if len(state.Rollbacks) > 0 {
		backups := append([]Installation(nil), state.Rollbacks...)
		sort.Slice(backups, func(i, j int) bool { return backups[i].ID < backups[j].ID })
		values := make([]any, 0, len(backups))
		for _, old := range backups {
			values = append(values, installationMap(old))
		}
		root["rollbacks"] = values
	}
	if len(state.NativeInstallStages) > 0 {
		root["nativeInstallStages"] = nativeInstallStagesMap(state.NativeInstallStages)
	}
	if len(state.NativeImages) > 0 {
		root["nativeImages"] = nativeImagesMap(state.NativeImages)
	}
	raw, err := nar.EncodeCanonical(root)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.root, ".nar-state-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	ok := false
	defer func() {
		_ = tmp.Close()
		if !ok {
			_ = os.Remove(name)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := lockservice.Validate(ctx); err != nil {
		return err
	}
	if err := os.Rename(name, s.statePath); err != nil {
		return err
	}
	// The committed state is now visible. A failed directory fsync must not
	// leave readers with stale components or permissions.
	s.index = nil
	ok = true
	if fn := s.onChange.Load(); fn != nil {
		(*fn)()
	}
	return syncDir(s.root)
}

func installationMap(v Installation) map[string]any {
	comps := make([]any, 0, len(v.Components))
	cs := append([]Component(nil), v.Components...)
	sort.Slice(cs, func(i, j int) bool { return cs[i].ID < cs[j].ID })
	for _, c := range cs {
		comps = append(comps, map[string]any{"id": c.ID, "kind": c.Kind, "format": c.Format, "version": c.Version, "name": c.Name, "sha256": c.SHA256, "signed": c.Signed})
	}
	artifactKind := v.ArtifactKind
	if artifactKind == "" {
		artifactKind = "bundle"
	}
	format := v.Format
	if format == "" {
		format = nar.FormatBundle
	}
	sourceType := canonicalSourceType(v.SourceType, v.Managed)
	out := map[string]any{
		"id": v.ID, "bundleId": v.BundleID, "artifactKind": artifactKind, "format": format, "sourceType": sourceType,
		"version": v.Version, "name": v.Name, "sha256": v.SHA256,
		"signed": v.Signed, "deploymentProtected": v.DeploymentProtected, "required": v.Required, "removable": v.Removable, "disableable": v.Disableable, "replaceable": v.Replaceable, "managed": v.Managed, "managedSource": v.ManagedSource, "desiredState": v.DesiredState, "enabled": v.Enabled, "installedAt": uint64(v.InstalledAt.UnixMilli()), "updatedAt": uint64(v.UpdatedAt.UnixMilli()), "components": comps,
	}
	if len(v.NativeAPKPublications) > 0 {
		out["nativeAPKPublications"] = nativeAPKPublicationsMap(v.NativeAPKPublications)
	}
	return out
}

func installationFromMap(m map[string]any) (Installation, error) {
	if err := onlyKeys(m, "id", "bundleId", "artifactKind", "format", "sourceType", "version", "name", "sha256", "signed", "deploymentProtected", "required", "removable", "disableable", "replaceable", "managed", "managedSource", "desiredState", "enabled", "installedAt", "updatedAt", "components", "nativeAPKPublications"); err != nil {
		return Installation{}, err
	}
	getString := func(k string) (string, error) {
		v, ok := m[k].(string)
		if !ok || strings.TrimSpace(v) == "" {
			return "", fmt.Errorf("installation.%s must be text", k)
		}
		return v, nil
	}
	var out Installation
	var err error
	if out.ID, err = getString("id"); err != nil {
		return out, err
	}
	if !nar.ValidIdentifier(out.ID) {
		return out, fmt.Errorf("invalid installation id %q", out.ID)
	}
	if out.BundleID, err = getString("bundleId"); err != nil {
		return out, err
	}
	if value, exists := m["artifactKind"]; exists {
		v, ok := value.(string)
		if !ok || artifactKindForFormat(map[string]string{"app": nar.FormatApp, "service": nar.FormatService, "addon": nar.FormatAddon, "bundle": nar.FormatBundle}[v]) == "" {
			return out, errors.New("installation.artifactKind is invalid")
		}
		out.ArtifactKind = v
	} else {
		out.ArtifactKind = "bundle"
	}
	if value, exists := m["format"]; exists {
		v, ok := value.(string)
		if !ok || artifactKindForFormat(v) == "" {
			return out, errors.New("installation.format is invalid")
		}
		out.Format = v
	} else {
		out.Format = nar.FormatBundle
	}
	if value, exists := m["sourceType"]; exists {
		v, ok := value.(string)
		if !ok || (v != SourceTypeCore && v != SourceTypeDistribution && v != SourceTypeDeployment && v != SourceTypeManual && v != "standalone" && v != "bundle" && v != "managed" && v != "system") {
			return out, errors.New("installation.sourceType is invalid")
		}
		out.SourceType = v
	}
	if out.Version, err = getString("version"); err != nil {
		return out, err
	}
	if out.Name, err = getString("name"); err != nil {
		return out, err
	}
	if out.SHA256, err = getString("sha256"); err != nil {
		return out, err
	}
	if _, err := hex.DecodeString(out.SHA256); err != nil || len(out.SHA256) != 64 {
		return out, errors.New("installation.sha256 must be 64 hex chars")
	}
	signed, ok := m["signed"].(bool)
	if !ok {
		return out, errors.New("installation.signed must be boolean")
	}
	out.Signed = signed
	if value, exists := m["deploymentProtected"]; exists {
		protected, ok := value.(bool)
		if !ok {
			return out, errors.New("installation.deploymentProtected must be boolean")
		}
		out.DeploymentProtected = protected
	}
	policyFieldsPresent := false
	readPolicyBool := func(key string, target *bool) error {
		value, exists := m[key]
		if !exists {
			return nil
		}
		policyFieldsPresent = true
		flag, ok := value.(bool)
		if !ok {
			return fmt.Errorf("installation.%s must be boolean", key)
		}
		*target = flag
		return nil
	}
	if err := readPolicyBool("required", &out.Required); err != nil {
		return out, err
	}
	if err := readPolicyBool("removable", &out.Removable); err != nil {
		return out, err
	}
	if err := readPolicyBool("disableable", &out.Disableable); err != nil {
		return out, err
	}
	if err := readPolicyBool("replaceable", &out.Replaceable); err != nil {
		return out, err
	}
	if managed, exists := m["managed"]; exists {
		value, ok := managed.(bool)
		if !ok {
			return out, errors.New("installation.managed must be boolean")
		}
		out.Managed = value
	}
	if value, exists := m["managedSource"]; exists {
		text, ok := value.(string)
		if !ok {
			return out, errors.New("installation.managedSource must be text")
		}
		out.ManagedSource = text
	}
	if value, exists := m["desiredState"]; exists {
		text, ok := value.(string)
		if !ok || (text != "" && text != "enabled") {
			return out, errors.New("installation.desiredState is invalid")
		}
		out.DesiredState = text
	}
	out.SourceType = canonicalSourceType(out.SourceType, out.Managed)
	if !policyFieldsPresent {
		legacy := manualArtifactPolicy()
		if out.Managed || out.SourceType == SourceTypeCore || out.SourceType == SourceTypeDistribution || out.SourceType == SourceTypeDeployment {
			legacy = lockedManagedArtifactPolicy()
		}
		out.Required, out.Removable, out.Disableable, out.Replaceable, out.Managed = legacy.Required, legacy.Removable, legacy.Disableable, legacy.Replaceable, legacy.Managed
	}
	if out.DeploymentProtected && (!out.Required || out.Removable || out.Disableable || out.Replaceable || !out.Managed) {
		return out, errors.New("deployment protected NAR artifact must be immutable and managed")
	}
	out.Mutable = out.Removable || out.Disableable
	enabled, ok := m["enabled"].(bool)
	if !ok {
		return out, errors.New("installation.enabled must be boolean")
	}
	out.Enabled = enabled
	installed, ok := m["installedAt"].(uint64)
	if !ok {
		return out, errors.New("installation.installedAt must be uint")
	}
	updated, ok := m["updatedAt"].(uint64)
	if !ok {
		return out, errors.New("installation.updatedAt must be uint")
	}
	out.InstalledAt = time.UnixMilli(int64(installed)).UTC()
	out.UpdatedAt = time.UnixMilli(int64(updated)).UTC()
	arr, ok := m["components"].([]any)
	if !ok {
		return out, errors.New("installation.components must be array")
	}
	ids := map[string]bool{}
	for _, item := range arr {
		cm, ok := item.(map[string]any)
		if !ok {
			return out, errors.New("component record must be map")
		}
		c, err := componentFromMap(cm)
		if err != nil {
			return out, err
		}
		if ids[c.ID] {
			return out, fmt.Errorf("duplicate component %s", c.ID)
		}
		ids[c.ID] = true
		out.Components = append(out.Components, c)
	}
	if raw, exists := m["nativeAPKPublications"]; exists {
		out.NativeAPKPublications, err = nativeAPKPublicationsFromMap(raw)
		if err != nil {
			return out, err
		}
	}
	out.ComponentCount = len(out.Components)
	out.AppCount, out.ServiceCount, out.AddonCount = countComponents(out.Components)
	if out.DeploymentProtected && (!out.Required || out.Removable || out.Disableable || out.Replaceable || !out.Managed) {
		return out, errors.New("deployment protected NAR artifact must be immutable and managed")
	}
	out.Mutable = out.Removable || out.Disableable
	if out.Enabled {
		out.Status = "enabled"
	} else {
		out.Status = "disabled"
	}
	return out, nil
}

func componentFromMap(m map[string]any) (Component, error) {
	if err := onlyKeys(m, "id", "kind", "format", "version", "name", "sha256", "signed"); err != nil {
		return Component{}, err
	}
	var c Component
	vals := []*string{&c.ID, &c.Kind, &c.Format, &c.Version, &c.Name, &c.SHA256}
	keys := []string{"id", "kind", "format", "version", "name", "sha256"}
	for i, k := range keys {
		v, ok := m[k].(string)
		if !ok || strings.TrimSpace(v) == "" {
			return c, fmt.Errorf("component.%s must be text", k)
		}
		*vals[i] = v
	}
	signed, ok := m["signed"].(bool)
	if !ok {
		return c, errors.New("component.signed must be boolean")
	}
	c.Signed = signed
	if !nar.ValidIdentifier(c.ID) {
		return c, fmt.Errorf("invalid component id %q", c.ID)
	}
	if len(c.SHA256) != 64 {
		return c, errors.New("component.sha256 must be 64 hex chars")
	}
	if _, err := hex.DecodeString(c.SHA256); err != nil {
		return c, errors.New("component.sha256 must be hex")
	}
	return c, nil
}

func onlyKeys(m map[string]any, allowed ...string) error {
	set := map[string]bool{}
	for _, k := range allowed {
		set[k] = true
	}
	for k := range m {
		if !set[k] {
			return fmt.Errorf("unknown NAR component store field %q", k)
		}
	}
	return nil
}

func syncDir(path string) error {
	d, err := os.Open(path)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// Read the pinned rollback artifact without changing the active installation.
// RollbackWithPrecondition rechecks both revisions before committing.
func (s *Store) RollbackArtifact(id string) (Installation, ArtifactPreview, []byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.loadState()
	if err != nil {
		return Installation{}, ArtifactPreview{}, nil, err
	}
	for _, current := range state.Installations {
		if current.ID != id {
			continue
		}
		if canonicalSourceType(current.SourceType, current.Managed) != SourceTypeManual || !current.Replaceable {
			break
		}
		for _, previous := range state.Rollbacks {
			if previous.ID != id {
				continue
			}
			if previous.ArtifactKind != current.ArtifactKind || previous.SourceType != SourceTypeManual || previous.SHA256 == current.SHA256 || s.inspectInstallation(previous).Status == "broken" {
				break
			}
			raw, err := os.ReadFile(s.artifactPath(previous.SHA256, extensionForArtifactKind(previous.ArtifactKind)))
			if err != nil {
				return Installation{}, ArtifactPreview{}, nil, err
			}
			if hashHex(raw) != previous.SHA256 {
				return Installation{}, ArtifactPreview{}, nil, errors.New("rollback artifact hash mismatch")
			}
			p, err := InspectArtifact("", raw)
			if err != nil {
				return Installation{}, ArtifactPreview{}, nil, err
			}
			return current, p, raw, nil
		}
	}
	return Installation{}, ArtifactPreview{}, nil, errors.New("restorable rollback snapshot unavailable")
}
