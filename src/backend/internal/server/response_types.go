package server

import (
	"time"

	"nelvi/internal/nar"
	"nelvi/internal/narstore"
	"nelvi/internal/networkgateway"
	"nelvi/internal/registry"
	"nelvi/internal/store"
	"nelvi/internal/workerruntime"
)

// Response types of the Core API. Every method that used to answer with an
// untyped map answers with one of these structs, so the wire contract is
// readable in one place and can be derived mechanically.
// JSON names and zero-value behaviour match the former maps; fields that were
// only sometimes present are omitempty. Fields that carry free-form JSON by
// design (setting values, service configuration values, job results) stay any.

// ---- Files ----

type FileView struct {
	ID                     string            `json:"id"`
	OrganizationID         string            `json:"organizationId"`
	SourceID               string            `json:"sourceId,omitempty"`
	Kind                   string            `json:"kind"`
	Name                   string            `json:"name"`
	DisplayName            string            `json:"displayName"`
	Path                   string            `json:"path"`
	ParentPath             string            `json:"parentPath"`
	Scope                  string            `json:"scope"`
	OwnerID                string            `json:"ownerId"`
	OwnerUsername          string            `json:"ownerUsername"`
	BundleID               string            `json:"bundleId"`
	AddonID                string            `json:"addonId"`
	MIME                   string            `json:"mime"`
	Size                   int64             `json:"size"`
	SHA256                 string            `json:"sha256"`
	Version                int               `json:"version"`
	Grants                 []store.FileGrant `json:"grants"`
	Temporary              bool              `json:"temporary"`
	ExpiresAt              *time.Time        `json:"expiresAt"`
	StandardFolderKey      string            `json:"standardFolderKey"`
	ProtectedDefaultFolder bool              `json:"protectedDefaultFolder"`
	CanMove                bool              `json:"canMove"`
	CanDelete              bool              `json:"canDelete"`
	CanShare               *bool             `json:"canShare,omitempty"`
	StorageSourceID        string            `json:"storageSourceId,omitempty"`
	Provider               string            `json:"provider,omitempty"`
	ReadOnly               *bool             `json:"readOnly,omitempty"`
	Available              *bool             `json:"available,omitempty"`
	Status                 string            `json:"status,omitempty"`
	CreatedAt              string            `json:"createdAt"`
	UpdatedAt              string            `json:"updatedAt"`
}

type FileListView struct {
	Path                 string     `json:"path"`
	DirectoryPath        string     `json:"directoryPath"`
	DisplayPath          string     `json:"displayPath,omitempty"`
	FolderID             string     `json:"folderId,omitempty"`
	Scope                string     `json:"scope,omitempty"`
	SourceID             string     `json:"sourceId,omitempty"`
	Items                []FileView `json:"items"`
	Live                 bool       `json:"live"`
	ViewerID             string     `json:"viewerId"`
	ViewerGroups         []string   `json:"viewerGroups,omitempty"`
	ViewerCanManageFiles bool       `json:"viewerCanManageFiles"`
	ViewerCanShareFiles  bool       `json:"viewerCanShareFiles"`
}

type QuotaOrganizationView struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	UsedBytes  int64  `json:"usedBytes"`
	LimitBytes int64  `json:"limitBytes"`
}

type QuotaSummaryView struct {
	UsedBytes            int64                   `json:"usedBytes"`
	LimitBytes           int64                   `json:"limitBytes"`
	AvailableBytes       int64                   `json:"availableBytes"`
	Organizations        []QuotaOrganizationView `json:"organizations"`
	CountsVersions       bool                    `json:"countsVersions"`
	SharedChargedToOwner bool                    `json:"sharedChargedToOwner"`
}

type FileStatusView struct {
	Files          int              `json:"files"`
	Folders        int              `json:"folders"`
	Bytes          int64            `json:"bytes"`
	Quota          QuotaSummaryView `json:"quota"`
	MaxUploadBytes int64            `json:"maxUploadBytes"`
	TransferTTLMs  int64            `json:"transferTtlMs"`
	TempTTLMs      int64            `json:"tempTtlMs"`
	Backend        string           `json:"backend"`
}

type ArchiveEntryView struct {
	Name           string `json:"name"`
	Kind           string `json:"kind"`
	Size           uint64 `json:"size"`
	CompressedSize uint64 `json:"compressedSize"`
	MIME           string `json:"mime"`
}

type ArchiveListView struct {
	ArchiveID   string             `json:"archiveId"`
	ArchiveName string             `json:"archiveName"`
	Items       []ArchiveEntryView `json:"items"`
	ItemCount   int                `json:"itemCount"`
	Truncated   bool               `json:"truncated"`
}

type ShareTargetView struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

type ShareTargetListView struct {
	Items []ShareTargetView `json:"items"`
}

type DeleteResultView struct {
	Deleted bool   `json:"deleted"`
	ID      string `json:"id"`
	Count   int    `json:"count"`
}

// ---- Jobs ----

type JobView struct {
	ID              string                                `json:"id"`
	OrganizationID  string                                `json:"organizationId"`
	Type            string                                `json:"type"`
	State           string                                `json:"state"`
	Priority        int                                   `json:"priority"`
	OwnerID         string                                `json:"ownerId"`
	OwnerUsername   string                                `json:"ownerUsername"`
	CommandID       string                                `json:"commandId"`
	Attempts        int                                   `json:"attempts"`
	MaxAttempts     int                                   `json:"maxAttempts"`
	RetryStrategy   string                                `json:"retryStrategy"`
	TimeoutMs       int                                   `json:"timeoutMs"`
	NextRunAt       time.Time                             `json:"nextRunAt"`
	CreatedAt       time.Time                             `json:"createdAt"`
	UpdatedAt       time.Time                             `json:"updatedAt"`
	StartedAt       time.Time                             `json:"startedAt"`
	FinishedAt      time.Time                             `json:"finishedAt"`
	Progress        store.JobProgress                     `json:"progress"`
	ErrorCode       string                                `json:"errorCode"`
	ErrorMessage    string                                `json:"errorMessage"`
	CancelRequested bool                                  `json:"cancelRequested"`
	RequestID       string                                `json:"requestId"`
	TraceID         string                                `json:"traceId"`
	ClientKind      string                                `json:"clientKind"`
	ClientName      string                                `json:"clientName"`
	AppID           string                                `json:"appId"`
	BundleID        string                                `json:"bundleId"`
	ComponentID     string                                `json:"componentId"`
	ComponentKind   string                                `json:"componentKind"`
	ComponentSHA256 string                                `json:"componentSha256"`
	WorkerID        string                                `json:"workerId"`
	ContextScope    string                                `json:"contextScope"`
	AccessScope     string                                `json:"accessScope"`
	CanCancel       bool                                  `json:"canCancel"`
	CanRetry        bool                                  `json:"canRetry"`
	CanRemove       bool                                  `json:"canRemove"`
	InstallationID  *string                               `json:"installationId,omitempty"`
	Operation       *string                               `json:"operation,omitempty"`
	Result          any                                   `json:"result,omitempty"`
	Removed         bool                                  `json:"removed,omitempty"`
	GatewayStatus   string                                `json:"gatewayStatus,omitempty"`
	Gateway         *networkgateway.NativeGatewayEvidence `json:"gateway,omitempty"`
}

type JobListView struct {
	Items     []JobView      `json:"items"`
	Counts    map[string]int `json:"counts"`
	CanManage bool           `json:"canManage"`
}

type JobItemsView struct {
	Items []JobView `json:"items"`
}

// ---- Scheduler, workers, packages ----

type ScheduleView struct {
	BundleID      string `json:"bundleId"`
	ComponentID   string `json:"componentId"`
	ComponentKind string `json:"componentKind"`
	ScheduleID    string `json:"scheduleId"`
	WorkerID      string `json:"workerId"`
	Scope         string `json:"scope"`
	EveryMs       uint64 `json:"everyMs"`
	Cron          string `json:"cron"`
}

type ScheduleListView struct {
	Schedules []ScheduleView `json:"schedules"`
}

type EventSubscriptionView struct {
	BundleID      string `json:"bundleId"`
	ComponentID   string `json:"componentId"`
	ComponentKind string `json:"componentKind"`
	Event         string `json:"event"`
	WorkerID      string `json:"workerId"`
	Scope         string `json:"scope"`
}

type EventSubscriptionListView struct {
	Subscriptions []EventSubscriptionView `json:"subscriptions"`
}

type InboxPackageView struct {
	FileName     string `json:"fileName"`
	Size         int    `json:"size"`
	Valid        bool   `json:"valid"`
	Name         string `json:"name"`
	ID           string `json:"id,omitempty"`
	Version      string `json:"version,omitempty"`
	ArtifactKind string `json:"artifactKind,omitempty"`
	SHA256       string `json:"sha256,omitempty"`
}

type InboxListView struct {
	Configured bool               `json:"configured"`
	Items      []InboxPackageView `json:"items"`
}

type ServiceConfigFieldView struct {
	Key         string   `json:"key"`
	Type        string   `json:"type"`
	Required    bool     `json:"required"`
	Description string   `json:"description,omitempty"`
	Default     any      `json:"default,omitempty"`
	Enum        []string `json:"enum,omitempty"`
	MaxLength   uint64   `json:"maxLength,omitempty"`
}

type ServiceConfigView struct {
	ID              string                   `json:"id"`
	Schema          []ServiceConfigFieldView `json:"schema"`
	Values          map[string]any           `json:"values"`
	MissingRequired []string                 `json:"missingRequired"`
	InvalidKeys     []string                 `json:"invalidKeys"`
}

type ServiceConfigValuesView struct {
	ID     string         `json:"id"`
	Values map[string]any `json:"values"`
}

type ServiceSecretRefView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Revision  uint64 `json:"revision"`
	UpdatedAt string `json:"updatedAt"`
}

type ServiceSecretBindingView struct {
	ID          string                `json:"id"`
	Description string                `json:"description"`
	Required    bool                  `json:"required"`
	Bound       bool                  `json:"bound"`
	Secret      *ServiceSecretRefView `json:"secret,omitempty"`
}

type ServiceSecretBindingsView struct {
	ID              string                     `json:"id"`
	Bindings        []ServiceSecretBindingView `json:"bindings"`
	MissingRequired []string                   `json:"missingRequired"`
}

type WorkerDefinitionView struct {
	BundleID      string          `json:"bundleId"`
	ComponentID   string          `json:"componentId"`
	ComponentKind string          `json:"componentKind"`
	WorkerID      string          `json:"workerId"`
	Runtime       string          `json:"runtime"`
	Entry         string          `json:"entry"`
	Idempotent    bool            `json:"idempotent"`
	TimeoutMs     uint64          `json:"timeoutMs"`
	Priority      int64           `json:"priority"`
	Retry         nar.RetryPolicy `json:"retry"`
	Supported     bool            `json:"supported"`
}

type WorkerListView struct {
	Workers []WorkerDefinitionView  `json:"workers"`
	PHP     workerruntime.PHPStatus `json:"php"`
}

// ---- Storage ----

type StorageSourceView struct {
	ID                 string `json:"id"`
	OrganizationID     string `json:"organizationId"`
	Name               string `json:"name"`
	Provider           string `json:"provider"`
	Endpoint           string `json:"endpoint"`
	Root               string `json:"root"`
	CredentialSecretID string `json:"credentialSecretId"`
	ReadOnly           bool   `json:"readOnly"`
	Enabled            bool   `json:"enabled"`
	Available          bool   `json:"available"`
	Status             string `json:"status"`
	CanRemove          bool   `json:"canRemove"`
}

type StorageSourceListView struct {
	Items []StorageSourceView `json:"items"`
}

type GroupableSourceView struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type GroupableSourceListView struct {
	Items []GroupableSourceView `json:"items"`
}

type StorageGroupView struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	SourceIDs   []string `json:"sourceIds"`
	SourceNames string   `json:"sourceNames"`
	SourceCount int      `json:"sourceCount"`
}

type StorageGroupListView struct {
	Items []StorageGroupView `json:"items"`
}

type StorageAssignmentView struct {
	ID            string `json:"id"`
	PrincipalName string `json:"principalName"`
	TargetName    string `json:"targetName"`
	Mode          string `json:"mode"`
}

type StorageAssignmentListView struct {
	Items []StorageAssignmentView `json:"items"`
}

type PrimaryStorageView struct {
	UserID     string `json:"userId"`
	UserName   string `json:"userName"`
	SourceID   string `json:"sourceId"`
	SourceName string `json:"sourceName"`
	LimitBytes int64  `json:"limitBytes"`
	UsedBytes  int64  `json:"usedBytes"`
}

type PrimaryStorageListView struct {
	Items []PrimaryStorageView `json:"items"`
}

type OrganizationStorageView struct {
	ID                   string `json:"id"`
	Name                 string `json:"name"`
	ParentOrganizationID string `json:"parentOrganizationId"`
	UsedBytes            int64  `json:"usedBytes"`
	LimitBytes           int64  `json:"limitBytes"`
	CanManage            bool   `json:"canManage"`
}

type UserStorageView struct {
	ID                  string `json:"id"`
	Username            string `json:"username"`
	LimitBytes          int64  `json:"limitBytes"`
	EffectiveLimitBytes int64  `json:"effectiveLimitBytes"`
	UsedBytes           int64  `json:"usedBytes"`
}

type OrganizationStorageListView struct {
	OrganizationID        string                    `json:"organizationId"`
	Items                 []OrganizationStorageView `json:"items"`
	Users                 []UserStorageView         `json:"users"`
	DefaultUserLimitBytes int64                     `json:"defaultUserLimitBytes"`
	QuotaAccounting       string                    `json:"quotaAccounting"`
	SharedBilling         string                    `json:"sharedBilling"`
}

// ---- Organizations ----

type OrganizationAssignmentView struct {
	Assignment store.OrganizationAssignment `json:"assignment"`
	User       store.PublicUser             `json:"user"`
}

type OrganizationAssignmentListView struct {
	Items []OrganizationAssignmentView `json:"items"`
}

type PermissionOptionView struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Dangerous   bool   `json:"dangerous"`
	Source      string `json:"source"`
}

type PermissionOptionListView struct {
	Items []PermissionOptionView `json:"items"`
}

type OrganizationBundleView struct {
	Assignment   store.OrganizationBundle `json:"assignment"`
	Installation *narstore.Installation   `json:"installation"`
}

type OrganizationBundleListView struct {
	Items     []OrganizationBundleView `json:"items"`
	Available []narstore.Installation  `json:"available"`
}

type OrganizationBrandingView struct {
	LogoPresent     bool   `json:"logoPresent"`
	AccentColor     string `json:"accentColor"`
	BackgroundColor string `json:"backgroundColor"`
}

type OrganizationHierarchyItemView struct {
	ID                   string               `json:"id"`
	ParentOrganizationID string               `json:"parentOrganizationId"`
	Slug                 string               `json:"slug"`
	Name                 string               `json:"name"`
	Enabled              bool                 `json:"enabled"`
	System               bool                 `json:"system"`
	ArchivedAt           string               `json:"archivedAt"`
	CreatedAt            string               `json:"createdAt"`
	UpdatedAt            string               `json:"updatedAt"`
	Depth                int                  `json:"depth"`
	Path                 []store.Organization `json:"path"`
	PathLabel            string               `json:"pathLabel"`
	ParentName           string               `json:"parentName"`
	ChildCount           int                  `json:"childCount"`
	DescendantCount      int                  `json:"descendantCount"`
	DirectUserCount      int                  `json:"directUserCount"`
	CanManage            bool                 `json:"canManage"`
	CanMove              bool                 `json:"canMove"`
	CanArchive           bool                 `json:"canArchive"`
	CanRestore           bool                 `json:"canRestore"`
	CanDelete            bool                 `json:"canDelete"`
}

type OrganizationHierarchyView struct {
	Items   []OrganizationHierarchyItemView `json:"items"`
	Edition string                          `json:"edition"`
}

type WorkspaceHostView struct {
	Current           *store.Organization  `json:"current"`
	Organizations     []store.Organization `json:"organizations"`
	SelectionRequired bool                 `json:"selectionRequired"`
}

type WorkspaceDomainView struct {
	ID                       string   `json:"id"`
	Hostname                 string   `json:"hostname"`
	OwnerOrganizationID      string   `json:"ownerOrganizationId"`
	Purpose                  string   `json:"purpose"`
	AccessMode               string   `json:"accessMode"`
	AllowedOrganizationIDs   []string `json:"allowedOrganizationIds"`
	IncludeDescendants       bool     `json:"includeDescendants"`
	ComposeAudienceMode      string   `json:"composeAudienceMode"`
	AllowedUserIDs           []string `json:"allowedUserIds"`
	AllowedGroupIDs          []string `json:"allowedGroupIds"`
	BrandingOrganizationID   string   `json:"brandingOrganizationId"`
	ShowOrganizationSelector bool     `json:"showOrganizationSelector"`
	Status                   string   `json:"status"`
	VerificationToken        string   `json:"verificationToken"`
	CreatedAt                string   `json:"createdAt"`
	UpdatedAt                string   `json:"updatedAt"`
	CanManage                bool     `json:"canManage"`
}

type WorkspaceDomainListView struct {
	Items            []WorkspaceDomainView           `json:"items"`
	Delegation       store.WorkspaceDomainDelegation `json:"delegation"`
	CanManage        bool                            `json:"canManage"`
	CanShareExternal bool                            `json:"canShareExternal"`
}

type DomainAudienceUserView struct {
	ID               string `json:"id"`
	Username         string `json:"username"`
	DisplayName      string `json:"displayName"`
	OrganizationID   string `json:"organizationId"`
	OrganizationName string `json:"organizationName"`
}

type DomainAudienceOptionsView struct {
	Organizations []store.Organization     `json:"organizations"`
	Users         []DomainAudienceUserView `json:"users"`
	Groups        []store.Group            `json:"groups"`
}

// ---- Sign-in providers ----

type OAuthProviderView struct {
	ID                    string   `json:"id"`
	Name                  string   `json:"name"`
	Kind                  string   `json:"kind"`
	Issuer                string   `json:"issuer"`
	ClientID              string   `json:"clientId"`
	RedirectURI           string   `json:"redirectUri"`
	RegistrationEndpoint  string   `json:"registrationEndpoint"`
	AuthorizationEndpoint string   `json:"authorizationEndpoint"`
	TokenEndpoint         string   `json:"tokenEndpoint"`
	JWKSURI               string   `json:"jwksUri"`
	Scopes                []string `json:"scopes"`
	AllowedOrigins        []string `json:"allowedOrigins"`
	HasClientSecret       bool     `json:"hasClientSecret"`
	SubjectBindings       int      `json:"subjectBindings"`
	Managed               bool     `json:"managed"`
}

type OAuthBindingView struct {
	ProviderID   string `json:"providerId"`
	ProviderName string `json:"providerName"`
	Subject      string `json:"subject"`
	Username     string `json:"username"`
}

type OAuthIntegrationView struct {
	AppID       string `json:"appId"`
	Provider    string `json:"provider"`
	Scopes      string `json:"scopes"`
	Status      string `json:"status"`
	StatusLabel string `json:"statusLabel"`
}

type OAuthProvidersView struct {
	Ready          bool                   `json:"ready"`
	Providers      []OAuthProviderView    `json:"providers"`
	LoginProviders []OAuthProviderView    `json:"loginProviders"`
	Bindings       []OAuthBindingView     `json:"bindings"`
	Integrations   []OAuthIntegrationView `json:"integrations"`
}

type OAuthConnectionView struct {
	Provider    string `json:"provider"`
	Name        string `json:"name"`
	AppID       string `json:"appId"`
	Status      string `json:"status"`
	StatusLabel string `json:"statusLabel"`
	Updated     string `json:"updated"`
}

type OAuthConnectionListView struct {
	Connections []OAuthConnectionView `json:"connections"`
}

// ---- Settings, network, repositories, tests ----

type SettingsView struct {
	Theme                          string                   `json:"theme"`
	BackgroundColor                string                   `json:"backgroundColor"`
	AccentColor                    string                   `json:"accentColor"`
	WallpaperAccentColor           string                   `json:"wallpaperAccentColor"`
	WallpaperAngle                 int                      `json:"wallpaperAngle"`
	GlassClarity                   int                      `json:"glassClarity"`
	GlassContrast                  bool                     `json:"glassContrast"`
	WallpaperID                    string                   `json:"wallpaperId"`
	WallpaperSource                string                   `json:"wallpaperSource"`
	WallpaperExternal              *store.ExternalWallpaper `json:"wallpaperExternal"`
	Locale                         string                   `json:"locale"`
	ResolvedLocale                 string                   `json:"resolvedLocale"`
	ResolvedLocaleName             string                   `json:"resolvedLocaleName"`
	LocaleSource                   string                   `json:"localeSource"`
	AvailableLocales               []string                 `json:"availableLocales"`
	FallbackLocale                 string                   `json:"fallbackLocale"`
	FallbackLocaleName             string                   `json:"fallbackLocaleName"`
	OrganizationLocale             string                   `json:"organizationLocale"`
	InstanceLocale                 string                   `json:"instanceLocale"`
	CanManageOrganizationLocale    bool                     `json:"canManageOrganizationLocale"`
	CanManageInstanceLocale        bool                     `json:"canManageInstanceLocale"`
	WorkspaceMode                  string                   `json:"workspaceMode"`
	WorkspaceDashboardWidgets      []string                 `json:"workspaceDashboardWidgets"`
	WorkspaceAllowedModes          []string                 `json:"workspaceAllowedModes"`
	WorkspaceSingleAppID           string                   `json:"workspaceSingleAppId"`
	OrganizationWorkspaceDefault   string                   `json:"organizationWorkspaceDefault"`
	OrganizationWorkspaceAllowed   string                   `json:"organizationWorkspaceAllowed"`
	OrganizationSingleAppID        string                   `json:"organizationSingleAppId"`
	CanManageOrganizationWorkspace bool                     `json:"canManageOrganizationWorkspace"`
}

type SettingListView struct {
	Items []store.SettingRecord `json:"items"`
}

type NetworkStatusView struct {
	Gateway        networkgateway.Status              `json:"gateway"`
	SystemPolicy   networkgateway.Policy              `json:"systemPolicy"`
	BundlePolicies []registry.RegisteredNetworkPolicy `json:"bundlePolicies"`
	AuditRecords   int                                `json:"auditRecords"`
}

type RepositorySyncStatusView struct {
	Enabled         bool               `json:"enabled"`
	IntervalSeconds int64              `json:"intervalSeconds"`
	UpdateCount     int                `json:"updateCount"`
	Updates         []repositoryUpdate `json:"updates"`
	LastCheck       string             `json:"lastCheck,omitempty"`
}

type TestProfileView struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Enabled  bool   `json:"enabled"`
	ReadOnly bool   `json:"readOnly"`
	Isolated bool   `json:"isolated"`
}

type TestCatalogView struct {
	Profiles []TestProfileView `json:"profiles"`
	Tests    []testCenterCase  `json:"tests"`
}

type NativeSessionStateView struct {
	ID    string `json:"id"`
	State string `json:"state"`
}
