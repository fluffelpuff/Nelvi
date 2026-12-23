// Package persistence defines the storage ports used by the Nelvi core.
//
// The local JSON store and production backends implement the same contracts.
// The ports deliberately reuse Nelvi domain DTOs so persistence, transport and
// coordination backends can be substituted without duplicating domain logic.
package persistence

import (
	"context"
	"encoding/json"
	"time"

	"nelvi/internal/store"
)

type ComposeVisitorIdentityStore interface {
	RegisterComposeVisitor(ctx context.Context, org, app, username, displayName, password string) (store.PublicUser, string, error)
	AuthenticateComposeVisitor(ctx context.Context, org, app, username, password string) (store.PublicUser, bool, error)
	ComposeVisitorByID(ctx context.Context, id, org, app string) (store.PublicUser, bool, error)
	ResetComposeVisitorPassword(ctx context.Context, org, app, username, recovery, password string) (string, string, error)
}

type IAMStore interface {
	SetupRequired(ctx context.Context) (bool, error)
	CompleteInitialSetup(ctx context.Context, username, displayName, password string) (store.PublicUser, error)
	CompleteInitialSetupForDomain(ctx context.Context, username, displayName, password, organizationName, host string) (store.PublicUser, error)
	Authenticate(ctx context.Context, username, password string) (store.PublicUser, bool, error)
	UserByID(ctx context.Context, id string) (store.PublicUser, bool, error)
	UserByUsername(ctx context.Context, username string) (store.PublicUser, bool, error)
	ListUsers(context.Context) ([]store.PublicUser, error)
	CreateUser(ctx context.Context, username, displayName, role, password string, requestedGroups ...[]string) (store.PublicUser, error)
	CreateUserInOrganization(ctx context.Context, username, displayName, role, password string, groupIDs []string, organizationID, organizationRole string, organizationGroupIDs []string) (store.PublicUser, error)
	UpdateUser(ctx context.Context, id, displayName, role string, enabled bool, groupIDs []string) (store.PublicUser, error)
	SetPassword(ctx context.Context, id, password string) error
	DeleteUser(ctx context.Context, id, currentUserID string) error

	ListGroups(context.Context) ([]store.Group, error)
	CreateGroup(ctx context.Context, name, description string, permissions []string, memberGroupIDs ...[]string) (store.Group, error)
	UpdateGroup(ctx context.Context, id, name, description string, permissions []string, memberGroupIDs ...[]string) (store.Group, error)
	DeleteGroup(ctx context.Context, id string) error
	EffectivePermissions(ctx context.Context, userID string) ([]string, error)

	ListServiceAccounts(ctx context.Context) ([]store.PublicUser, error)
	ListPrincipals(context.Context) ([]store.PublicUser, error)
	CreateServiceAccount(ctx context.Context, username, displayName string, groupIDs []string) (store.PublicUser, error)
	CreateServiceAccountInOrganization(ctx context.Context, username, displayName string, groupIDs []string, organizationID, organizationRole string, organizationGroupIDs []string) (store.PublicUser, error)
	UpdateServiceAccount(ctx context.Context, id, displayName string, enabled bool, groupIDs []string) (store.PublicUser, error)
	DeleteServiceAccount(ctx context.Context, id string) error
}

type OrganizationStore interface {
	Edition(context.Context) (string, error)
	EditionState(context.Context) (store.EditionState, error)
	BeginEditionDeployment(context.Context, store.EditionDeployment) error
	CompleteEditionDeployment(context.Context, string, string, bool) error
	AuthorizationSnapshot(context.Context, string, string, string) (store.AuthorizationSnapshot, error)
	PrincipalScopeAllowed(context.Context, string, string) (bool, error)
	HierarchyOrganizations(context.Context, string) ([]store.Organization, error)
	EnsureInstallationWorkspaceDomain(ctx context.Context, authority string) (store.WorkspaceDomain, error)
	EnsurePrimaryInstallationOrganization(ctx context.Context, authority, organizationName string) error
	CanDisableLastRootDomain(ctx context.Context, id string, replacement *store.WorkspaceDomain) (bool, error)
	WorkspaceDomainByHost(ctx context.Context, authority string) (store.WorkspaceDomain, bool, error)
	ManagedDomainByHost(ctx context.Context, authority string) (store.WorkspaceDomain, bool, error)
	WorkspaceDomainByID(ctx context.Context, id string) (store.WorkspaceDomain, bool, error)
	ListWorkspaceDomains(ctx context.Context) ([]store.WorkspaceDomain, error)
	ListWorkspaceLoginDomains(ctx context.Context) ([]store.WorkspaceDomain, error)
	ListComposeAvailableDomains(ctx context.Context, userID, organizationID string) ([]store.WorkspaceDomain, error)
	ManagedDomainAvailableToOrganization(ctx context.Context, domainID, organizationID string) (bool, error)
	ListWorkspaceDomainDelegations(ctx context.Context) ([]store.WorkspaceDomainDelegation, error)
	DomainDelegationEffective(ctx context.Context, organizationID string) (store.WorkspaceDomainDelegation, error)
	SetWorkspaceDomainDelegation(ctx context.Context, value store.WorkspaceDomainDelegation) (store.WorkspaceDomainDelegation, error)
	SaveWorkspaceDomain(ctx context.Context, value store.WorkspaceDomain) (store.WorkspaceDomain, error)
	DeleteWorkspaceDomain(ctx context.Context, id string) error
	VerifyWorkspaceDomain(ctx context.Context, id string, lookup func(context.Context, string) ([]string, error)) (store.WorkspaceDomain, error)
	WorkspaceDomainAllowsOrganization(ctx context.Context, domain store.WorkspaceDomain, orgID string) (bool, error)
	ListOrganizations(ctx context.Context) ([]store.Organization, error)
	OrganizationByID(context.Context, string) (store.Organization, bool, error)
	ListUserOrganizations(ctx context.Context, userID string) ([]store.Organization, error)
	OrganizationAssignment(context.Context, string) (store.OrganizationAssignment, bool, error)
	CanAccessOrganization(context.Context, string, string) (store.OrganizationAssignment, bool, error)
	OrganizationMigrationReport(ctx context.Context) (store.OrganizationMigrationReport, error)
	ListOrganizationChildren(ctx context.Context, parentOrganizationID string) ([]store.Organization, error)
	OrganizationPath(ctx context.Context, id string) ([]store.Organization, error)
	OrganizationDescendantCount(ctx context.Context, id string) (int, error)
	OrganizationInSubtree(context.Context, string, string) (bool, error)
	CreateOrganization(ctx context.Context, name, slug string) (store.Organization, error)
	CreateOrganizationUnder(ctx context.Context, name, slug, parentOrganizationID string) (store.Organization, error)
	UpdateOrganization(ctx context.Context, id, name string, enabled bool) (store.Organization, error)
	MoveOrganization(ctx context.Context, id, parentOrganizationID string) (store.Organization, error)
	ArchiveOrganization(ctx context.Context, id string) (store.Organization, error)
	RestoreOrganization(ctx context.Context, id string) (store.Organization, error)
	DeleteOrganization(ctx context.Context, id string) error
	ListOrganizationAssignments(ctx context.Context, organizationID string) ([]store.OrganizationAssignment, error)
	SetOrganizationAssignment(ctx context.Context, organizationID, userID, role string, groupIDs []string) (store.OrganizationAssignment, error)
	ContextualUser(ctx context.Context, userID, organizationID string) (store.PublicUser, bool, error)
	SetSessionOrganization(ctx context.Context, sessionID, userID, organizationID string) (store.PublicSession, error)
	ListOrganizationGroups(ctx context.Context, organizationID string) ([]store.Group, error)
	CreateOrganizationGroup(ctx context.Context, organizationID, name, description string, permissions []string, memberGroupIDs ...[]string) (store.Group, error)
	UpdateOrganizationGroup(ctx context.Context, organizationID, id, name, description string, permissions []string, memberGroupIDs ...[]string) (store.Group, error)
	DeleteOrganizationGroup(ctx context.Context, organizationID, id string) error
	AssignOrganizationBundle(ctx context.Context, organizationID, installationID, bundleID string, enabled bool) (store.OrganizationBundle, error)
	UnassignOrganizationBundle(ctx context.Context, organizationID, installationID string) error
	UnassignAllOrganizationBundlesByInstallation(ctx context.Context, installationID string) (int, error)
	ListOrganizationBundles(ctx context.Context, organizationID string) ([]store.OrganizationBundle, error)
	OrganizationBundleAllowed(context.Context, string, string) (bool, error)
	OrganizationAppAllowedForUser(context.Context, store.PublicUser, string) (bool, error)
	SetOrganizationBundleAudience(ctx context.Context, organizationID, installationID, mode string, userIDs, groupIDs []string) (store.OrganizationBundle, error)
	InitializeOrganizationBundles(ctx context.Context, seeds []store.OrganizationBundleSeed) error
	ListAllOrganizationBundles(ctx context.Context) ([]store.OrganizationBundle, error)
}

type SessionStore interface {
	CreateSessionForClient(ctx context.Context, userID string, client store.SessionClient, ttl time.Duration) (string, store.PublicSession, error)
	ResolveSession(ctx context.Context, raw string) (store.PublicUser, store.PublicSession, bool, error)
	ListSessions(ctx context.Context, userID string) ([]store.PublicSession, error)
	SessionByID(ctx context.Context, id string) (store.PublicSession, bool, error)
	RevokeSession(ctx context.Context, id string) (bool, error)
	RevokeUserSessions(ctx context.Context, userID, exceptSessionID string) (int, error)
	CleanupAuthArtifacts(ctx context.Context) (int, error)
}

type TokenStore interface {
	CreateAPIToken(ctx context.Context, userID, name string, expiresAt time.Time) (string, store.PublicAPIToken, error)
	ResolveAPIToken(ctx context.Context, raw string) (store.PublicUser, store.PublicAPIToken, bool, error)
	TouchAPIToken(ctx context.Context, id string) error
	ListAPITokens(ctx context.Context, userID string) ([]store.PublicAPIToken, error)
	APITokenByID(ctx context.Context, id string) (store.PublicAPIToken, bool, error)
	RevokeAPIToken(ctx context.Context, id string) (bool, error)
}

type SettingsStore interface {
	Settings(context.Context, string) (store.UserSettings, error)
	SettingsWithDefaults(context.Context, string, string, string) (store.UserSettings, error)
	UpdateSettings(ctx context.Context, userID, theme, backgroundColor string) (store.UserSettings, error)
	UpdateSettingsWithDefaults(ctx context.Context, userID, theme, backgroundColor, defaultTheme, defaultBackground string) (store.UserSettings, error)
	Setting(context.Context, string, string, string, string) (store.SettingRecord, bool, error)
	ListSettings(context.Context, string, string, string) ([]store.SettingRecord, error)
	SetSetting(ctx context.Context, scope, ownerID, namespace, key string, value any) (store.SettingRecord, error)
	DeleteSetting(ctx context.Context, scope, ownerID, namespace, key string) error
}

type NotificationStore interface {
	CreateNotification(ctx context.Context, input store.CreateNotificationInput) (store.NotificationRecord, error)
	ListNotifications(ctx context.Context, userID, organizationID string, limit int, unreadOnly bool) ([]store.NotificationRecord, error)
	ListNotificationPage(ctx context.Context, userID, organizationID string, limit int, unreadOnly bool, beforeID string) ([]store.NotificationRecord, string, int, error)
	NotificationsEnabled(ctx context.Context, userID, bundleID string) (bool, error)
	ListNotificationPreferences(ctx context.Context, userID string) ([]store.NotificationPreference, error)
	SetNotificationPreference(ctx context.Context, userID, bundleID string, enabled bool) error
	MarkNotificationRead(ctx context.Context, id, userID string, at time.Time) (store.NotificationRecord, error)
	MarkAllNotificationsRead(ctx context.Context, userID, organizationID string, at time.Time) (int, error)
	DismissNotification(ctx context.Context, id, userID string) error
	CleanupNotifications(ctx context.Context, before time.Time) (int, error)
}

type EntityStore interface {
	CreateEntity(ctx context.Context, entityType string, data map[string]any) (store.EntityRecord, error)
	Entity(ctx context.Context, entityType, id string) (store.EntityRecord, bool, error)
	EntityForOrganization(ctx context.Context, organizationID, entityType, id string) (store.EntityRecord, bool, error)
	ListEntities(ctx context.Context, entityType string) ([]store.EntityRecord, error)
	ListEntitiesForOrganization(ctx context.Context, organizationID, entityType string) ([]store.EntityRecord, error)
	UpdateEntity(ctx context.Context, entityType, id string, data map[string]any, expectedRevision uint64) (store.EntityRecord, error)
	DeleteEntity(ctx context.Context, entityType, id string, expectedRevision uint64) error
	EntityCounts(ctx context.Context) (map[string]int, error)
	CreateEntityTransactional(ctx context.Context, entityType string, data map[string]any, meta store.MutationMeta) (store.EntityRecord, bool, error)
	UpdateEntityTransactional(ctx context.Context, entityType, id string, data map[string]any, expectedRevision uint64, meta store.MutationMeta) (store.EntityRecord, bool, error)
	DeleteEntityTransactional(ctx context.Context, entityType, id string, expectedRevision uint64, meta store.MutationMeta) (map[string]any, bool, error)
}

type FileMetadataStore interface {
	CreateFolder(ctx context.Context, input store.FileCreateInput) (store.FileRecord, error)
	CreateFile(ctx context.Context, input store.FileCreateInput) (store.FileRecord, error)
	UpsertFileContent(ctx context.Context, input store.FileCreateInput, overwrite bool, maxVersions int) (store.FileRecord, []string, error)
	ReserveFileUpload(ctx context.Context, input store.FileCreateInput, overwrite bool, replaceFileID string, maxVersions int, expires time.Time, defaultUser, defaultBundle int64, guards ...store.FileUploadGuard) (string, error)
	CommitReservedFile(ctx context.Context, id string, input store.FileCreateInput, maxVersions int, defaultUser, defaultBundle int64) (store.FileRecord, []string, error)
	ReleaseFileReservation(ctx context.Context, id string) error
	StorageQuota(ctx context.Context, kind, id string) (int64, error)
	StorageUsage(ctx context.Context, kind, id string) (int64, error)
	StorageQuotas(ctx context.Context) ([]store.StorageQuota, error)
	SetStorageQuota(ctx context.Context, kind, id string, limit int64) error
	StorageSources(ctx context.Context, orgID string) ([]store.StorageSource, error)
	StorageGroups(ctx context.Context, orgID string) ([]store.StorageGroup, error)
	StorageAssignments(ctx context.Context, orgID string) ([]store.StorageAssignment, error)
	StoragePrimary(ctx context.Context, orgID, userID string) (store.PrimaryStorage, error)
	UpsertStorageSource(ctx context.Context, input store.StorageSource) (store.StorageSource, error)
	DeleteStorageSource(ctx context.Context, orgID, id string) error
	UpsertStorageGroup(ctx context.Context, input store.StorageGroup) (store.StorageGroup, error)
	DeleteStorageGroup(ctx context.Context, orgID, id string) error
	AssignStorage(ctx context.Context, input store.StorageAssignment) (store.StorageAssignment, error)
	RevokeStorageAssignment(ctx context.Context, orgID, id string) error
	SetPrimaryStorage(ctx context.Context, orgID, userID, sourceID string) error
	AccessibleStorage(ctx context.Context, orgID, userID string, groups []string) ([]store.StorageSource, error)
	StorageSelectionOptions(ctx context.Context, orgID string) ([]store.StorageSelectionOption, []store.StorageSelectionOption, error)
	ResolveStorageSelection(ctx context.Context, orgID, principalID, targetID string) (string, string, error)
	ChangeStorageGroupSource(ctx context.Context, orgID, groupID, sourceID string, attach bool) error
	QuotaAncestors(ctx context.Context, orgID string) ([]store.Organization, error)
	PromoteFile(ctx context.Context, id, scope string) (store.FileRecord, error)
	FileAuthorizationSnapshot(context.Context, string, string, store.FileRecord, bool) (store.AuthorizationSnapshot, []store.FileRecord, error)
	FileByID(ctx context.Context, id string) (store.FileRecord, bool, error)
	FileByPath(ctx context.Context, path string) (store.FileRecord, bool, error)
	ListFiles(ctx context.Context, parentPath string) ([]store.FileRecord, error)
	SetFileGrants(ctx context.Context, id string, grants []store.FileGrant) (store.FileRecord, error)
	ChangeFileGrant(ctx context.Context, fileID, principalType, principalID string, permissions []string) (store.FileRecord, error)
	ListFileShares(ctx context.Context, organizationID string) ([]store.FileRecord, error)
	ValidFileSharedWriter(ctx context.Context, userID, fileID, organizationID string) (bool, error)
	GrantFileDelegation(ctx context.Context, grant store.FileDelegation) error
	FileDelegationByID(ctx context.Context, id string) (store.FileDelegation, store.FileRecord, bool, error)
	ValidFileDelegation(ctx context.Context, id, fileID, organizationID, instanceID, mode string) (store.FileDelegation, bool, error)
	RevokeFileDelegation(ctx context.Context, id string) error
	RevokeFileDelegationsForRoute(ctx context.Context, routeID string) error
	RevokeFileDelegationsForFile(ctx context.Context, fileID string) error
	RevokeAllFileDelegations(ctx context.Context) error
	DeleteFileTree(ctx context.Context, id string) ([]store.FileRecord, error)
	MoveFileTree(ctx context.Context, id, newPath, newParentPath, newName string) (store.FileRecord, error)
	FileVersions(ctx context.Context, id string) ([]store.FileVersion, error)
	RestoreFileVersion(ctx context.Context, id string, version int, maxVersions int) (store.FileRecord, []string, error)
	FileCounts(ctx context.Context) (files, folders int, bytes int64, err error)
	FileCountsForOrganization(ctx context.Context, organizationID string) (files, folders int, bytes int64, err error)
	DeleteUnreferencedFileBlob(ctx context.Context, blobKey string, remove func() (bool, error)) (bool, error)
	WithFileBlobAuthority(context.Context, func() error) error
	CleanupExpiredFiles(ctx context.Context, now time.Time) ([]store.FileRecord, error)
}

type SecretStore interface {
	SecretCount(ctx context.Context) (int, error)
	ListSecrets(ctx context.Context) ([]store.PublicSecret, error)
	ListSecretsForOrganization(ctx context.Context, organizationID string) ([]store.PublicSecret, error)
	SecretByID(ctx context.Context, id string) (store.SecretRecord, bool, error)
	SecretByIDForOrganization(ctx context.Context, organizationID, id string) (store.SecretRecord, bool, error)
	SecretByReference(ctx context.Context, reference string) (store.SecretRecord, bool, error)
	CreateSecret(ctx context.Context, id, reference, name, description, scope, scopeID string, envelope store.SecretEnvelope, audit store.SecretAuditContext) (store.PublicSecret, error)
	UpdateSecretMetadata(ctx context.Context, id, name, description string, audit store.SecretAuditContext) (store.PublicSecret, error)
	RotateSecret(ctx context.Context, id string, envelope store.SecretEnvelope, audit store.SecretAuditContext) (store.PublicSecret, error)
	DeleteSecret(ctx context.Context, id string, audit store.SecretAuditContext) error
	AppendSecretResolveAudit(ctx context.Context, item store.SecretRecord, audit store.SecretAuditContext) error
	ListSecretAudit(ctx context.Context, limit int) ([]store.SecretAuditEntry, error)
	ListSecretAuditForOrganization(ctx context.Context, organizationID string, limit int) ([]store.SecretAuditEntry, error)
	SecretAuditCount(ctx context.Context) (int, error)
	SecretAuditCountForOrganization(ctx context.Context, organizationID string) (int, error)
}

type JobStore interface {
	EnqueueJob(ctx context.Context, input store.EnqueueJobInput, meta store.MutationMeta) (store.WorkerJob, bool, error)
	ClaimNextJob(ctx context.Context, now time.Time) (store.WorkerJob, bool, error)
	ClaimNextJobLease(ctx context.Context, now time.Time, leaseOwner string, leaseDuration time.Duration) (store.WorkerJob, bool, error)
	ClaimJobLease(ctx context.Context, id string, now time.Time, leaseOwner string, leaseDuration time.Duration) (store.WorkerJob, bool, error)
	RenewJobLease(ctx context.Context, id, leaseOwner string, now time.Time, leaseDuration time.Duration) (store.WorkerJob, error)
	CompleteJob(ctx context.Context, id string, result any) (store.WorkerJob, error)
	CompleteJobLease(ctx context.Context, id, leaseOwner string, result any) (store.WorkerJob, error)
	FailJob(ctx context.Context, id, code, message string, retryable bool, baseBackoff, maxBackoff time.Duration) (store.WorkerJob, error)
	FailJobLease(ctx context.Context, id, leaseOwner, code, message string, retryable bool, baseBackoff, maxBackoff time.Duration) (store.WorkerJob, error)
	UpdateJobProgress(ctx context.Context, id string, progress store.JobProgress) (store.WorkerJob, error)
	UpdateJobProgressLease(ctx context.Context, id, leaseOwner string, progress store.JobProgress) (store.WorkerJob, error)
	RequestJobCancel(ctx context.Context, id string) (store.WorkerJob, error)
	RetryJob(ctx context.Context, id string) (store.WorkerJob, error)
	RecoverWorkerJobs(ctx context.Context, now time.Time) (int, error)
	RecoverExpiredWorkerJobs(ctx context.Context, now time.Time) (int, error)
	WorkerJob(ctx context.Context, id string) (store.WorkerJob, bool, error)
	WorkerJobForOrganization(ctx context.Context, organizationID, id string) (store.WorkerJob, bool, error)
	ListWorkerJobs(ctx context.Context, limit int, stateFilter string) ([]store.WorkerJob, error)
	WorkerJobsSnapshot(context.Context) ([]store.WorkerJob, error)
	ListWorkerJobsForOrganization(ctx context.Context, organizationID string, limit int, stateFilter string) ([]store.WorkerJob, error)
	WorkerCounts(ctx context.Context) (map[string]int, error)
	WorkerCountsForOrganization(ctx context.Context, organizationID string) (map[string]int, error)
	CleanupWorkerJobs(ctx context.Context, beforeTime time.Time) (int, error)
	RemoveTerminalWorkerJobs(ctx context.Context, organizationID, id string, all bool) ([]store.WorkerJob, error)
}

type AuditStore interface {
	AppendAddonAudit(parent context.Context, outcome string, durationMs int64, errorCode string, ctx store.AddonAuditContext) error
	ListAddonAudit(ctx context.Context, limit int) ([]store.AddonAuditEntry, error)
	ListAddonAuditForOrganization(ctx context.Context, organizationID string, limit int) ([]store.AddonAuditEntry, error)
	AddonAuditCount(ctx context.Context) (int, error)
	AddonAuditCountForOrganization(ctx context.Context, organizationID string) (int, error)
	AppendNetworkAudit(parent context.Context, entry store.NetworkAuditEntry, context store.NetworkAuditContext) error
	ListNetworkAudit(ctx context.Context, limit int) ([]store.NetworkAuditEntry, error)
	ListNetworkAuditForOrganization(ctx context.Context, organizationID string, limit int) ([]store.NetworkAuditEntry, error)
	NetworkAuditCount(ctx context.Context) (int, error)
	NetworkAuditCountForOrganization(ctx context.Context, organizationID string) (int, error)
	AppendBundleAudit(ctx context.Context, action string, details any, auditCtx store.BundleAuditContext) error
	ListBundleAudit(ctx context.Context, limit int) ([]store.BundleAuditEntry, error)
	ListBundleAuditForOrganization(ctx context.Context, organizationID string, limit int) ([]store.BundleAuditEntry, error)
	BundleAuditCount(ctx context.Context) (int, error)
	BundleAuditCountForOrganization(ctx context.Context, organizationID string) (int, error)
	ListCommandAudit(ctx context.Context, limit int) ([]store.CommandAuditEntry, error)
	CommandAuditCount(ctx context.Context) (int, error)
	ListCommandAuditForOrganization(ctx context.Context, organizationID string, limit int) ([]store.CommandAuditEntry, error)
	CommandAuditCountForOrganization(ctx context.Context, organizationID string) (int, error)
}

type ReliabilityStore interface {
	IdempotencyReplay(ctx context.Context, meta store.MutationMeta) ([]byte, bool, error)
	PendingOutbox(ctx context.Context, limit int) ([]store.OutboxEvent, error)
	PendingOutboxForDispatch(ctx context.Context, limit int, internal bool) ([]store.OutboxEvent, error)
	EnqueueOAuthCleanup(ctx context.Context, job store.OAuthCleanup) error
	AcknowledgeOutbox(ctx context.Context, ids []string) error
	ReliabilityCounts(ctx context.Context) (int, int, error)
	CleanupReliability(ctx context.Context, now time.Time) (int, error)
}

type SnapshotStore interface {
	ExportSnapshot(context.Context) ([]byte, error)
	RestoreSnapshot(context.Context, []byte) error
}

type TransactionManager interface {
	RunCommandTransaction(ctx context.Context, meta store.MutationMeta, audit store.CommandAuditContext, fn func(store.CommandTx) (any, error)) (json.RawMessage, bool, error)
}

// Repository is the complete persistence contract required by the current
// Nelvi core. Services should depend on the narrow interfaces above whenever
// possible; Server needs the composed repository because it coordinates all
// platform domains.
// ComposeStore reuses the Nelvi state authority so multiple Core nodes share
// Compose metadata and mutations participate in the coordinated write lock.
type ComposeStore interface {
	SubmitPublishedComposeForm(ctx context.Context, host, path, slot string, values map[string]string) error
	ListComposeSubmissions(ctx context.Context, organizationID, siteID string, limit int) ([]store.ComposeSubmission, error)
	DeleteComposeSubmission(ctx context.Context, organizationID, siteID, submissionID string) error
	ListComposePublications(ctx context.Context, organizationID, siteID string) ([]store.ComposePublicationSummary, error)
	BuildComposePublication(ctx context.Context, organizationID, siteID string, expectedRevision uint64, expectedActiveRevision ...uint64) (store.ComposePublication, error)
	UnpublishComposeSite(ctx context.Context, organizationID, siteID string, expectedActiveRevision uint64) error
	RestoreComposePublication(ctx context.Context, organizationID, siteID string, revision, expectedActiveRevision uint64) (store.ComposePublicationSummary, error)
	ListComposeDomains(ctx context.Context, organizationID, siteID string) ([]store.ComposeDomain, error)
	BindComposeDomain(ctx context.Context, organizationID, siteID, hostname string) (store.ComposeDomain, error)
	BindRegisteredComposeDomain(ctx context.Context, userID, organizationID, siteID, domainID string) (store.ComposeDomain, error)
	VerifyComposeDomain(ctx context.Context, organizationID, siteID, domainID string, lookup func(context.Context, string) ([]string, error)) (store.ComposeDomain, error)
	RemoveComposeDomain(ctx context.Context, organizationID, siteID, domainID string) error
	ResolveComposeHost(ctx context.Context, authority string) (store.ComposeSite, bool, error)
	ResolvePublishedComposeApp(ctx context.Context, authority, pagePath, slot string) (string, string, bool, error)
	ResolvePublishedComposeAppPolicy(ctx context.Context, authority, pagePath, slot string) (string, string, bool, bool, error)
	ResolvePublishedComposeAppAdmission(ctx context.Context, authority, pagePath, slot string) (string, string, bool, bool, bool, error)
	ListComposeSites(ctx context.Context, organizationID string) ([]store.ComposeSite, error)
	ComposeSiteByID(ctx context.Context, id string) (store.ComposeSite, bool, error)
	CreateComposeSite(ctx context.Context, organizationID, name, slug string) (store.ComposeSite, error)
	UpdateComposeSite(ctx context.Context, organizationID, id, name string, expectedRevision uint64, archive bool) (store.ComposeSite, error)
	UpdateComposeSiteTheme(ctx context.Context, organizationID, id string, theme store.ComposeTheme, expectedRevision uint64) (store.ComposeSite, error)
	UpdateComposeSiteTemplates(ctx context.Context, organizationID, id string, templates store.ComposeTemplates, expectedRevision uint64) (store.ComposeSite, error)
	ResolveComposeSiteTemplates(ctx context.Context, org, siteID string) (store.ComposeTemplates, error)
	ListComposeTemplateLibraries(ctx context.Context, org string) ([]store.ComposeTemplateLibrary, error)
	CreateComposeTemplateProject(ctx context.Context, org, name string) (store.ComposeTemplateLibrary, error)
	UpdateComposeTemplateLibrary(ctx context.Context, org, projectID string, templates store.ComposeTemplates, expectedRevision uint64) (store.ComposeTemplateLibrary, error)
	AssignComposeSiteProject(ctx context.Context, org, siteID, projectID string, expectedRevision uint64) (store.ComposeSite, error)
	ListComposeTemplateRevisions(ctx context.Context, org, projectID, siteID string) ([]store.ComposeTemplateRevision, error)
	RestoreComposeTemplateRevision(ctx context.Context, org, projectID, siteID string, revision, expected uint64) (any, error)
	UpdateComposeSiteChrome(ctx context.Context, organizationID, id string, chrome store.ComposeSiteChrome, expectedRevision uint64) (store.ComposeSite, error)
	ValidateComposeSite(ctx context.Context, organizationID, siteID string) error
	ListComposePages(ctx context.Context, organizationID, siteID string) ([]store.ComposePage, error)
	ComposePageByID(ctx context.Context, organizationID, siteID, pageID string) (store.ComposePage, bool, error)
	CreateComposePage(ctx context.Context, organizationID, siteID, path, title string, document json.RawMessage) (store.ComposePage, error)
	UpdateComposePage(ctx context.Context, organizationID, siteID, pageID, title string, document json.RawMessage, expectedRevision uint64) (store.ComposePage, error)
	UpdateComposePageSEO(ctx context.Context, org, siteID, pageID string, seo store.ComposeSEO, expected uint64) (store.ComposePage, error)
	UpdateComposeMediaCatalog(ctx context.Context, org, siteID string, media []store.ComposeMediaAsset, expected uint64) (store.ComposeSite, error)
	ListComposePageRevisions(ctx context.Context, organizationID, siteID, pageID string) ([]store.ComposePageRevision, error)
	ArchiveComposePage(ctx context.Context, organizationID, siteID, pageID string, expectedRevision uint64) (store.ComposePage, error)
}

type OAuthStateStore interface {
	OAuthRecords(context.Context, string) ([]store.OAuthStateRecord, error)
	OAuthRecord(context.Context, string) (store.OAuthStateRecord, bool, error)
	SaveOAuthRecord(context.Context, store.OAuthStateRecord) error
	ConsumeOAuthRecord(context.Context, string) (store.OAuthStateRecord, bool, error)
	DeleteOAuthRecord(context.Context, string) error
	DeleteOAuthRecordIfMatch(context.Context, store.OAuthStateRecord) (bool, error)
}

type Repository interface {
	OAuthStateStore
	ComposeVisitorIdentityStore
	ComposeStore
	Health(context.Context) error
	IAMStore
	OrganizationStore
	SessionStore
	TokenStore
	SettingsStore
	NotificationStore
	EntityStore
	FileMetadataStore
	SecretStore
	JobStore
	AuditStore
	ReliabilityStore
	SnapshotStore
	TransactionManager
}
