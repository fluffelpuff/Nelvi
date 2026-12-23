package sandbox

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"time"
)

// Only the already installed, immutable publication is eligible. The
// controller supplies the target deployment authority, not a new APK plan.
type nativeAPKMigrationReceipt struct {
	AppID          string `json:"appId"`
	ArtifactSHA256 string `json:"artifactSha256"`
	RevisionSHA256 string `json:"revisionSha256"`
	RootSHA256     string `json:"rootSha256"`
	ProviderID     string `json:"providerId"`
}
type nativeAPKMigrationRequest struct {
	Receipt         nativeAPKMigrationReceipt
	Job, Base       string
	ApprovedKeys    map[string][]APKKey
	Limits          Limits
	MaxInput, MaxDB int64
	Budget          apkWorkspaceBudget
}

func prepareNativeAPKMigration(ctx context.Context, root string, in nativeAPKMigrationRequest) (providerInstallRequest, bool, error) {
	var p providerInstallRequest
	r := in.Receipt
	if !providerContextID.MatchString(r.ProviderID) || !digest.MatchString(r.ArtifactSHA256) || !digest.MatchString(r.RootSHA256) || !digest.MatchString(in.Base) {
		return p, false, errors.New("P4_MIGRATION_RECEIPT_INVALID")
	}
	dir, err := apkRevisionDir(root, Request{App: r.AppID, Revision: r.RevisionSHA256}, false)
	if err != nil {
		return p, false, err
	}
	if err = noAPKRevisionMounts(root, dir); err != nil {
		return p, false, err
	}
	record, err := readAPKPublicationRecord(ctx, dir, r.RevisionSHA256)
	if err != nil {
		return p, false, err
	}
	if err = validateAPKLaunchRoot(filepath.Join(dir, "rootfs"), record.Plan); err != nil {
		return p, false, err
	}
	return nativeAPKMigrationPlan(record, in)
}

func nativeAPKMigrationPlan(record apkPublicationRecord, in nativeAPKMigrationRequest) (p providerInstallRequest, current bool, err error) {
	r := in.Receipt
	plan := record.Plan
	if record.Revision != r.RevisionSHA256 || record.RootDigest != r.RootSHA256 || plan.App != r.AppID || plan.ArtifactDigest != r.ArtifactSHA256 || plan.Architecture != map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH] {
		return p, false, errors.New("P4_MIGRATION_RECEIPT_MISMATCH")
	}
	if err = RequireAPKRuntimeClosure(plan); err != nil {
		return p, false, err
	}
	// Retain every pinned package, index, key and launcher. Only the target
	// runtime base changes; the canonical worker must build a new root.
	current = plan.RuntimeBaseDigest == in.Base
	plan.RuntimeBaseDigest = in.Base
	approved := make(map[string][]APKKey, len(plan.Repositories))
	for _, repo := range plan.Repositories {
		for _, key := range repo.Keys {
			for _, allowed := range in.ApprovedKeys[repo.ID] {
				if allowed == key {
					approved[repo.ID] = append(approved[repo.ID], key)
					break
				}
			}
		}
	}
	revision, err := plan.RevisionID()
	if err != nil {
		return p, false, err
	}
	p = providerInstallRequest{Job: in.Job, Plan: plan, Revision: revision, Artifact: r.ArtifactSHA256, Base: in.Base, App: r.AppID, Architecture: plan.Architecture, Distribution: plan.Distribution, ApprovedKeys: approved, Limits: in.Limits, MaxInput: in.MaxInput, MaxDB: in.MaxDB, Budget: in.Budget}
	if _, _, _, err = p.validate(); err != nil {
		return p, false, err
	}
	return p, current, nil
}

func (m *Manager) migrateNativeAPK(ctx context.Context, in nativeAPKMigrationRequest) (out nativeAPKMigrationReceipt, result error) {
	if m == nil {
		return out, errors.New("P4_MANAGER_UNAVAILABLE")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.lifecycle == nil || m.lifecycle.blocked || m.closing || m.installBlocked {
		return out, errors.New("P4_MIGRATION_STATE_UNAVAILABLE")
	}
	p, current, err := prepareNativeAPKMigration(ctx, managedRoot, in)
	if err != nil {
		return out, err
	}
	if current {
		return in.Receipt, ctx.Err()
	}
	r, trust, _, err := p.validate()
	if err != nil {
		return out, err
	}
	if err = m.lifecycle.pruneRawDiagnostics(time.Now()); err != nil {
		return out, err
	}
	reserved, err := m.sessionReservations(r.Session, nil)
	if err != nil {
		return out, err
	}
	r.Mapping, err = allocateProviderMapping(reserved)
	if err != nil {
		return out, err
	}
	if _, err = p.Budget.options(r.Mapping); err != nil {
		return out, err
	}
	if err = workerResourcesAbsent(r); err != nil {
		return out, err
	}
	defer func() {
		stage := filepath.Join(managedRoot, "cache", "apk-staging", r.Session)
		if workerResourcesAbsent(r) != nil || noAPKRevisionMounts(managedRoot, stage) != nil {
			m.installBlocked = true
			out = nativeAPKMigrationReceipt{}
			result = errors.Join(result, errors.New("P4_INSTALL_RECOVERY_REQUIRED"))
		}
	}()
	// All original bytes are pinned in the manager's content-addressed cache.
	// No new packages, repository downloads or privileged migration scripts.
	pub, err := m.runAPKInstallLocked(ctx, r, nil, p.Plan, trust, p.MaxInput, p.MaxDB, p.Budget, nil)
	if err != nil {
		return out, err
	}
	out = in.Receipt
	out.RevisionSHA256, out.RootSHA256 = pub.Revision, pub.RootDigest
	return out, ctx.Err()
}
