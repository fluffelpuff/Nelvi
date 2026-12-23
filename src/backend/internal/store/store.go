package store

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"nelvi/internal/lockservice"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"nelvi/internal/statebackend"
)

const (
	passwordIterations      = 180000
	stateVersion            = 1
	PrincipalHuman          = "human"
	PrincipalService        = "service"
	PrincipalComposeVisitor = "compose-visitor"
)

type User struct {
	ID           string   `json:"id"`
	Kind         string   `json:"kind,omitempty"`
	Username     string   `json:"username"`
	DisplayName  string   `json:"displayName"`
	Role         string   `json:"role"`
	Enabled      bool     `json:"enabled"`
	GroupIDs     []string `json:"groupIds,omitempty"`
	PasswordHash string   `json:"passwordHash"`
	CreatedAt    string   `json:"createdAt"`
	UpdatedAt    string   `json:"updatedAt"`
}

type PublicUser struct {
	ID                   string   `json:"id"`
	Kind                 string   `json:"kind"`
	Username             string   `json:"username"`
	DisplayName          string   `json:"displayName"`
	Role                 string   `json:"role"`
	AssignedRole         string   `json:"assignedRole,omitempty"`
	Enabled              bool     `json:"enabled"`
	GroupIDs             []string `json:"groupIds"`
	GlobalGroupIDs       []string `json:"globalGroupIds,omitempty"`
	OrganizationGroupIDs []string `json:"organizationGroupIds,omitempty"`
	HomeOrganizationID   string   `json:"homeOrganizationId,omitempty"`
	OrganizationID       string   `json:"organizationId,omitempty"`
	OrganizationRole     string   `json:"organizationRole,omitempty"`
	CreatedAt            string   `json:"createdAt"`
	UpdatedAt            string   `json:"updatedAt"`
}

type ExternalWallpaper struct {
	Source           string `json:"source"`
	PhotoID          string `json:"photoId"`
	ImageURL         string `json:"imageUrl"`
	PreviewURL       string `json:"previewUrl,omitempty"`
	Color            string `json:"color,omitempty"`
	Description      string `json:"description,omitempty"`
	PhotographerName string `json:"photographerName"`
	PhotographerURL  string `json:"photographerUrl"`
	SourceURL        string `json:"sourceUrl"`
}

type UserSettings struct {
	Theme                string             `json:"theme"`
	BackgroundColor      string             `json:"backgroundColor"`
	AccentColor          string             `json:"accentColor"`
	WallpaperAccentColor string             `json:"wallpaperAccentColor"`
	WallpaperAngle       int                `json:"wallpaperAngle"`
	GlassClarity         int                `json:"glassClarity"`
	GlassContrast        bool               `json:"glassContrast"`
	WallpaperID          string             `json:"wallpaperId"`
	WallpaperSource      string             `json:"wallpaperSource"`
	WallpaperExternal    *ExternalWallpaper `json:"wallpaperExternal,omitempty"`
	Locale               string             `json:"locale"`
	ResolvedLocale       string             `json:"resolvedLocale,omitempty"`
}

type Group struct {
	ID             string   `json:"id"`
	OrganizationID string   `json:"organizationId,omitempty"`
	Name           string   `json:"name"`
	Description    string   `json:"description,omitempty"`
	Permissions    []string `json:"permissions"`
	MemberGroupIDs []string `json:"memberGroupIds"`
	System         bool     `json:"system,omitempty"`
	CreatedAt      string   `json:"createdAt"`
	UpdatedAt      string   `json:"updatedAt"`
}

type EntityRecord struct {
	ID             string `json:"id"`
	Type           string `json:"type"`
	OrganizationID string `json:"organizationId,omitempty"`
	// Visitor ownership is Core-managed metadata, never taken from app entity data.
	VisitorOwnerID string         `json:"visitorOwnerId,omitempty"`
	VisitorAppID   string         `json:"visitorAppId,omitempty"`
	Data           map[string]any `json:"data"`
	Revision       uint64         `json:"revision"`
	CreatedAt      string         `json:"createdAt"`
	UpdatedAt      string         `json:"updatedAt"`
}

type state struct {
	Version                        int                         `json:"version"`
	Edition                        string                      `json:"edition,omitempty"`
	EditionDeployment              *EditionDeployment          `json:"editionDeployment,omitempty"`
	Users                          []User                      `json:"users"`
	ComposeVisitors                []ComposeVisitorAccount     `json:"composeVisitors,omitempty"`
	Groups                         []Group                     `json:"groups,omitempty"`
	Organizations                  []Organization              `json:"organizations,omitempty"`
	ComposeSites                   []ComposeSite               `json:"composeSites,omitempty"`
	ComposeTemplateLibraries       []ComposeTemplateLibrary    `json:"composeTemplateLibraries,omitempty"`
	ComposeTemplateRevisions       []ComposeTemplateRevision   `json:"composeTemplateRevisions,omitempty"`
	ComposePages                   []ComposePage               `json:"composePages,omitempty"`
	ComposeRevisions               []ComposePageRevision       `json:"composePageRevisions,omitempty"`
	ComposeDomains                 []ComposeDomain             `json:"composeDomains,omitempty"`
	WorkspaceDomains               []WorkspaceDomain           `json:"workspaceDomains,omitempty"`
	WorkspaceDomainDelegations     []WorkspaceDomainDelegation `json:"workspaceDomainDelegations,omitempty"`
	ComposePublications            []ComposePublication        `json:"composePublications,omitempty"`
	ComposeSubmissions             []ComposeSubmission         `json:"composeSubmissions,omitempty"`
	OrganizationAssignments        []OrganizationAssignment    `json:"organizationAssignments,omitempty"`
	OrganizationBundles            []OrganizationBundle        `json:"organizationBundles,omitempty"`
	OrganizationBundlesInitialized bool                        `json:"organizationBundlesInitialized,omitempty"`
	Settings                       map[string]UserSettings     `json:"settings,omitempty"`

	SettingValues []SettingRecord `json:"settingValues,omitempty"`

	Entities                map[string]map[string]EntityRecord `json:"entities,omitempty"`
	Sessions                []AuthSession                      `json:"sessions,omitempty"`
	APITokens               []APIToken                         `json:"apiTokens,omitempty"`
	Outbox                  []OutboxEvent                      `json:"outbox,omitempty"`
	Idempotency             []IdempotencyRecord                `json:"idempotency,omitempty"`
	CommandAudit            []CommandAuditEntry                `json:"commandAudit,omitempty"`
	Secrets                 []SecretRecord                     `json:"secrets,omitempty"`
	SecretAudit             []SecretAuditEntry                 `json:"secretAudit,omitempty"`
	NetworkAudit            []NetworkAuditEntry                `json:"networkAudit,omitempty"`
	AddonAudit              []AddonAuditEntry                  `json:"addonAudit,omitempty"`
	BundleAudit             []BundleAuditEntry                 `json:"bundleAudit,omitempty"`
	WorkerJobs              []WorkerJob                        `json:"workerJobs,omitempty"`
	Notifications           []NotificationRecord               `json:"notifications,omitempty"`
	NotificationPreferences []NotificationPreference           `json:"notificationPreferences,omitempty"`
	Files                   []FileRecord                       `json:"files,omitempty"`
	FileDelegations         []FileDelegation                   `json:"fileDelegations,omitempty"`
	StorageQuotas           []StorageQuota                     `json:"storageQuotas,omitempty"`
	StorageSources          []StorageSource                    `json:"storageSources,omitempty"`
	StorageGroups           []StorageGroup                     `json:"storageGroups,omitempty"`
	StorageAssignments      []StorageAssignment                `json:"storageAssignments,omitempty"`
	PrimaryStorage          []PrimaryStorage                   `json:"primaryStorage,omitempty"`
	FileReservations        []FileReservation                  `json:"fileReservations,omitempty"`
	OAuthState              []OAuthStateRecord                 `json:"oauthState,omitempty"`
}

type Store struct {
	mu                                  coordinatedMutex
	path                                string
	backend                             statebackend.Backend
	backendRevision                     uint64
	observerMu                          sync.Mutex
	serviceObserver                     func()
	serviceInputs                       [sha256.Size]byte
	syncErr                             error
	data                                state
	organizationMigrationReport         OrganizationMigrationReport
	legacyOrganizationAssignmentRecords int
	domainIndependentAdmin              bool
	composeCompiler                     ComposePageCompiler
}

func Open(dataDir, bootstrapUser, bootstrapPassword string, installation ...InstallationOptions) (*Store, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sharedStateTimeout)
	defer cancel()
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return nil, "", err
	}
	s := &Store{path: filepath.Join(dataDir, "nelvi-state.json"), data: emptyState()}
	s.mu.owner = s
	if raw, err := os.ReadFile(s.path); err == nil {
		if err := s.decodeState(raw); err != nil {
			return nil, "", err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, "", err
	}
	return s.finishOpen(ctx, bootstrapUser, bootstrapPassword, installation...)
}

// OpenWithBackend opens the same Store implementation on an alternative durable
// backend. Domain behavior remains exactly the same as the local state backend.
func OpenWithBackend(backend statebackend.Backend, legacyDataDir, bootstrapUser, bootstrapPassword string, installation ...InstallationOptions) (*Store, string, error) {
	if backend == nil {
		return nil, "", errors.New("persistence backend is required")
	}
	_ = legacyDataDir
	s := &Store{backend: backend, data: emptyState()}
	s.mu.owner = s
	ctx, cancel := context.WithTimeout(context.Background(), sharedStateTimeout)
	defer cancel()
	var openGuard statebackend.StateGuard
	if coordinated, ok := backend.(statebackend.CoordinatedBackend); ok {
		var err error
		openGuard, err = coordinated.AcquireState(ctx)
		if err != nil {
			return nil, "", err
		}
		s.mu.guard = openGuard
		defer func() { openGuard.Release(); s.mu.guard = nil }()
	}
	var raw []byte
	var found bool
	var err error
	if openGuard != nil {
		raw, found, s.backendRevision, err = openGuard.LoadVersioned(ctx)
	} else {
		raw, found, err = backend.Load(ctx)
	}
	if err != nil {
		return nil, "", err
	}
	if found {
		if err := s.decodeState(raw); err != nil {
			return nil, "", err
		}
	}
	return s.finishOpen(ctx, bootstrapUser, bootstrapPassword, installation...)
}

func emptyState() state {
	return state{Version: stateVersion, Settings: map[string]UserSettings{}, SettingValues: []SettingRecord{}, Entities: map[string]map[string]EntityRecord{}}
}

func (s *Store) decodeState(raw []byte) error {
	next := emptyState()
	if err := json.Unmarshal(raw, &next); err != nil {
		return fmt.Errorf("decode state: %w", err)
	}
	// RC10.4 writes only organizationAssignments. Older RCs persisted the same
	// records under organizationMemberships; accept that legacy field exactly
	// once during load and let the normal save path rewrite canonical state.
	var legacy struct {
		OrganizationMemberships []OrganizationAssignment `json:"organizationMemberships"`
	}
	if err := json.Unmarshal(raw, &legacy); err != nil {
		return fmt.Errorf("decode legacy organization assignments: %w", err)
	}
	if len(next.OrganizationAssignments) == 0 && len(legacy.OrganizationMemberships) > 0 {
		next.OrganizationAssignments = append([]OrganizationAssignment(nil), legacy.OrganizationMemberships...)
		s.legacyOrganizationAssignmentRecords = len(legacy.OrganizationMemberships)
	}
	if err := validateEditionState(next); err != nil {
		return err
	}
	if err := validateEditionDeployment(next); err != nil {
		return err
	}
	if err := validateGroupGraph(next.Groups); err != nil {
		return err
	}
	s.data = next
	if s.data.Settings == nil {
		s.data.Settings = map[string]UserSettings{}
	}
	if s.data.SettingValues == nil {
		s.data.SettingValues = []SettingRecord{}
	}
	if s.data.Entities == nil {
		s.data.Entities = map[string]map[string]EntityRecord{}
	}
	if s.data.Version != stateVersion {
		return fmt.Errorf("unsupported Nelvi state version %d; Nelvi 1.0 RC1 establishes state baseline v%d and does not migrate pre-RC state", s.data.Version, stateVersion)
	}
	return nil
}

func (s *Store) normalizeStateFoundationLocked() bool {
	migrated := s.ensureStateContainersLocked()
	if s.ensurePrincipalKindsLocked() {
		migrated = true
	}
	if s.ensureOrganizationFoundationLocked() {
		migrated = true
	}
	if s.ensureBaseGroupsLocked() {
		migrated = true
	}
	if s.normalizeSessionClientsLocked() {
		migrated = true
	}
	return migrated
}

func (s *Store) finishOpen(ctx context.Context, bootstrapUser, bootstrapPassword string, installation ...InstallationOptions) (*Store, string, error) {
	// Startup owns the unopened Store and, for shared persistence, the open guard.
	s.mu.writeContext = ctx
	defer func() { s.mu.writeContext = nil }()
	migrated := s.normalizeStateFoundationLocked()
	editionChanged, err := s.initializeEditionLocked(installation)
	if err != nil {
		return nil, "", err
	}
	if editionChanged {
		if err := s.saveLocked(); err != nil {
			return nil, "", err
		}
	}
	if s.migrateLegacyComposeDomainsToRegistryLocked() {
		migrated = true
	}
	if s.cleanupAuthArtifactsLocked(time.Now().UTC()) > 0 {
		migrated = true
	}
	if migrated && len(s.data.Users) > 0 {
		if err := s.saveLocked(); err != nil {
			return nil, "", err
		}
	}

	if len(s.data.Users) == 0 {
		password := strings.TrimSpace(bootstrapPassword)
		if password != "" && len(password) < 10 {
			return nil, "", errors.New("NELVI_BOOTSTRAP_PASSWORD must contain at least 10 characters")
		}
		// Automated deployments can still bootstrap the first administrator by
		// providing a password through an environment variable or secret file.
		// Interactive installations intentionally remain userless until the
		// one-time setup flow creates the administrator from the UI.
		if password != "" {
			if strings.TrimSpace(bootstrapUser) == "" {
				bootstrapUser = "admin"
			}
			user, err := newUser(bootstrapUser, "Administrator", "admin", password)
			if err != nil {
				return nil, "", err
			}
			user.GroupIDs = []string{"nelvi-administrators", "nelvi-users"}
			s.data.Users = append(s.data.Users, user)
			s.ensureDefaultOrganizationAssignmentForUserLocked(user)
			if err := s.saveLocked(); err != nil {
				return nil, "", err
			}
		}
	}
	return s, "", nil
}

// SetupRequired reports whether this installation still needs its first
// administrator. It deliberately exposes no account data.
func (s *Store) SetupRequired(ctx context.Context) (bool, error) {
	if lockErr := s.mu.AcquireRead(ctx); lockErr != nil {
		return false, lockErr
	}
	defer s.mu.RUnlock()
	return s.syncErr == nil && len(s.data.Users) == 0, nil
}

// CompleteInitialSetup atomically creates the first administrator. Exactly one
// caller can succeed, which also makes parallel first-start browser tabs safe.
func (s *Store) CompleteInitialSetup(ctx context.Context, username, displayName, password string) (PublicUser, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return PublicUser{}, lockErr
	}
	defer s.mu.Unlock()
	if len(s.data.Users) != 0 {
		return PublicUser{}, errors.New("Die Einrichtung wurde bereits abgeschlossen")
	}
	username = normalizeUsername(username)
	if username == "" {
		return PublicUser{}, errors.New("Benutzername ist erforderlich")
	}
	if len(password) < 10 {
		return PublicUser{}, errors.New("Passwort muss mindestens 10 Zeichen lang sein")
	}
	user, err := newUser(username, displayName, "admin", password)
	if err != nil {
		return PublicUser{}, err
	}
	user.GroupIDs = []string{"nelvi-administrators", "nelvi-users"}
	before := cloneState(s.data)
	s.data.Users = append(s.data.Users, user)
	s.ensureDefaultOrganizationAssignmentForUserLocked(user)
	if err := s.persistMutationLocked(before); err != nil {
		return PublicUser{}, err
	}
	return public(user), nil
}

func (s *Store) Authenticate(ctx context.Context, username, password string) (PublicUser, bool, error) {
	if lockErr := s.mu.AcquireRead(ctx); lockErr != nil {
		return PublicUser{}, false, lockErr
	}
	defer s.mu.RUnlock()
	username = normalizeUsername(username)
	for _, user := range s.data.Users {
		if principalKind(user) == PrincipalHuman && user.Username == username && user.Enabled && verifyPassword(password, user.PasswordHash) {
			return s.effectivePublicUserLocked(user), true, nil
		}
	}
	return PublicUser{}, false, nil
}

func (s *Store) UserByID(ctx context.Context, id string) (PublicUser, bool, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return PublicUser{}, false, err
	}
	defer s.mu.RUnlock()
	for _, user := range s.data.Users {
		if user.ID == id && user.Enabled {
			return s.effectivePublicUserLocked(user), true, nil
		}
	}
	return PublicUser{}, false, nil
}

func (s *Store) UserByUsername(ctx context.Context, username string) (PublicUser, bool, error) {
	if lockErr := s.mu.AcquireRead(ctx); lockErr != nil {
		return PublicUser{}, false, lockErr
	}
	defer s.mu.RUnlock()
	username = normalizeUsername(username)
	for _, user := range s.data.Users {
		if user.Username == username && user.Enabled {
			return s.effectivePublicUserLocked(user), true, nil
		}
	}
	return PublicUser{}, false, nil
}

func (s *Store) ListUsers(ctx context.Context) ([]PublicUser, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return nil, err
	}
	defer s.mu.RUnlock()
	users := make([]PublicUser, 0, len(s.data.Users))
	for _, user := range s.data.Users {
		if principalKind(user) != PrincipalHuman {
			continue
		}
		users = append(users, public(user))
	}
	sort.Slice(users, func(i, j int) bool { return users[i].Username < users[j].Username })
	return users, nil
}

func (s *Store) CreateUser(ctx context.Context, username, displayName, role, password string, requestedGroups ...[]string) (PublicUser, error) {
	groupIDs := []string(nil)
	if len(requestedGroups) > 0 {
		groupIDs = requestedGroups[0]
	}
	organizationRole := "member"
	if normalizeRole(role) == "admin" {
		organizationRole = "admin"
	}
	return s.CreateUserInOrganization(ctx, username, displayName, role, password, groupIDs, DefaultOrganizationID, organizationRole, nil)
}

// CreateUserInOrganization creates the identity and its one canonical
// organization assignment in a single persisted mutation. This avoids the RC9/
// RC10.0 transitional state where a newly-created identity briefly existed in
// the root organization before a second request moved it to its intended home.
func (s *Store) CreateUserInOrganization(ctx context.Context, username, displayName, role, password string, groupIDs []string, organizationID, organizationRole string, organizationGroupIDs []string) (PublicUser, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return PublicUser{}, lockErr
	}
	defer s.mu.Unlock()
	username = normalizeUsername(username)
	organizationID = strings.TrimSpace(organizationID)
	if username == "" {
		return PublicUser{}, errors.New("Benutzername ist erforderlich")
	}
	if len(password) < 10 {
		return PublicUser{}, errors.New("Passwort muss mindestens 10 Zeichen lang sein")
	}
	if organizationID == "" {
		organizationID = DefaultOrganizationID
	}
	if !s.organizationEnabledLocked(organizationID) {
		return PublicUser{}, errors.New("Zielorganisation wurde nicht gefunden oder ist deaktiviert")
	}
	for _, existing := range s.data.Users {
		if existing.Username == username {
			return PublicUser{}, errors.New("Benutzername ist bereits vergeben")
		}
	}
	user, err := newUser(username, displayName, role, password)
	if err != nil {
		return PublicUser{}, err
	}
	before := cloneState(s.data)
	user.GroupIDs = []string{"nelvi-users"}
	if groupIDs != nil {
		user.GroupIDs = s.normalizeGroupIDsLocked(groupIDs, user.Role)
	} else if user.Role == "admin" {
		user.GroupIDs = []string{"nelvi-administrators", "nelvi-users"}
	}
	s.data.Users = append(s.data.Users, user)
	timestamp := now()
	membership := OrganizationAssignment{
		OrganizationID: organizationID,
		UserID:         user.ID,
		Role:           normalizeOrganizationRole(organizationRole),
		Enabled:        true,
		GroupIDs:       s.normalizeOrganizationGroupIDsLocked(organizationID, organizationGroupIDs),
		CreatedAt:      timestamp,
		UpdatedAt:      timestamp,
	}
	s.data.OrganizationAssignments = append(s.data.OrganizationAssignments, membership)
	if err := s.persistMutationLocked(before); err != nil {
		return PublicUser{}, err
	}
	out := public(user)
	out.HomeOrganizationID = organizationID
	return out, nil
}

func (s *Store) UpdateUser(ctx context.Context, id, displayName, role string, enabled bool, groupIDs []string) (PublicUser, error) {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return PublicUser{}, lockErr
	}
	defer s.mu.Unlock()
	for index := range s.data.Users {
		user := &s.data.Users[index]
		if user.ID != id {
			continue
		}
		if principalKind(*user) != PrincipalHuman {
			return PublicUser{}, errors.New("Servicekonto muss über die Service-Account-API verwaltet werden")
		}
		role = normalizeRole(role)
		if user.Role == "admin" && (!enabled || role != "admin") && s.enabledAdminCountLocked() <= 1 {
			return PublicUser{}, errors.New("Der letzte aktive Administrator kann nicht entzogen oder deaktiviert werden")
		}
		before := cloneState(s.data)
		user.DisplayName = strings.TrimSpace(displayName)
		if user.DisplayName == "" {
			user.DisplayName = user.Username
		}
		user.Role = role
		user.Enabled = enabled
		user.GroupIDs = s.normalizeGroupIDsLocked(groupIDs, role)
		user.UpdatedAt = now()
		if err := s.persistMutationLocked(before); err != nil {
			return PublicUser{}, err
		}
		return public(*user), nil
	}
	return PublicUser{}, errors.New("Benutzer wurde nicht gefunden")
}

func (s *Store) SetPassword(ctx context.Context, id, password string) error {
	if len(password) < 10 {
		return errors.New("Passwort muss mindestens 10 Zeichen lang sein")
	}
	hash, err := hashPassword(password)
	if err != nil {
		return err
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	for index := range s.data.Users {
		if s.data.Users[index].ID == id {
			if principalKind(s.data.Users[index]) != PrincipalHuman {
				return errors.New("Servicekonten verwenden API-Tokens statt Passwörtern")
			}
			before := cloneState(s.data)
			s.data.Users[index].PasswordHash = hash
			s.data.Users[index].UpdatedAt = now()
			s.revokeUserSessionsLocked(id, "")
			return s.persistMutationLocked(before)
		}
	}
	return errors.New("Benutzer wurde nicht gefunden")
}

// ResetAdministratorPassword is the offline recovery primitive used by the
// local nelvi CLI. It intentionally only targets human administrator accounts
// and revokes all sessions/API tokens for the recovered identity. This method
// never logs or returns the password.
func (s *Store) ResetAdministratorPassword(ctx context.Context, username, password string) (PublicUser, error) {
	username = normalizeUsername(username)
	if username == "" {
		return PublicUser{}, errors.New("Administrator-Benutzername ist erforderlich")
	}
	if len(password) < 10 {
		return PublicUser{}, errors.New("Passwort muss mindestens 10 Zeichen lang sein")
	}
	hash, err := hashPassword(password)
	if err != nil {
		return PublicUser{}, err
	}

	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return PublicUser{}, lockErr
	}
	defer s.mu.Unlock()
	for index := range s.data.Users {
		user := &s.data.Users[index]
		if normalizeUsername(user.Username) != username {
			continue
		}
		if principalKind(*user) != PrincipalHuman || user.Role != "admin" {
			return PublicUser{}, errors.New("Recovery ist nur für menschliche Administratorkonten erlaubt")
		}
		before := cloneState(s.data)
		user.PasswordHash = hash
		user.UpdatedAt = now()
		s.removeAuthArtifactsForUserLocked(user.ID)
		if err := s.persistMutationLocked(before); err != nil {
			return PublicUser{}, err
		}
		return public(*user), nil
	}
	return PublicUser{}, errors.New("Administrator wurde nicht gefunden")
}

func (s *Store) DeleteUser(ctx context.Context, id, currentUserID string) error {
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	if id == currentUserID {
		return errors.New("Das eigene Konto kann nicht gelöscht werden")
	}
	for index, user := range s.data.Users {
		if user.ID != id {
			continue
		}
		if principalKind(user) != PrincipalHuman {
			return errors.New("Servicekonto muss über die Service-Account-API gelöscht werden")
		}
		if user.Role == "admin" && user.Enabled && s.enabledAdminCountLocked() <= 1 {
			return errors.New("Der letzte aktive Administrator kann nicht gelöscht werden")
		}
		before := cloneState(s.data)
		s.removePrincipalLocked(index, id)
		return s.persistMutationLocked(before)
	}
	return errors.New("Benutzer wurde nicht gefunden")
}

const defaultBackgroundColor = "#3157c8"
const defaultWallpaperAccentColor = "#7568f8"
const defaultUserAccentColor = "#645ec1"
const defaultWallpaperAngle = 135
const defaultWallpaperID = "silk"

func (s *Store) Settings(ctx context.Context, userID string) (UserSettings, error) {
	return s.SettingsWithDefaults(ctx, userID, "system", defaultBackgroundColor)
}

func (s *Store) SettingsWithDefaults(ctx context.Context, userID, defaultTheme, defaultBackground string) (UserSettings, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return UserSettings{}, err
	}
	defer s.mu.RUnlock()
	if !validTheme(defaultTheme) {
		defaultTheme = "system"
	}
	if !validBackgroundColor(defaultBackground) {
		defaultBackground = defaultBackgroundColor
	}
	settings := UserSettings{Theme: defaultTheme, BackgroundColor: strings.ToLower(defaultBackground), AccentColor: defaultUserAccentColor, WallpaperAccentColor: defaultWallpaperAccentColor, WallpaperAngle: defaultWallpaperAngle, GlassClarity: 60, GlassContrast: false, WallpaperID: defaultWallpaperID, WallpaperSource: "nelvi", Locale: "auto"}
	if value, ok := s.settingLocked(SettingScopeUser, userID, "ui", "theme"); ok {
		if theme, valid := value.Value.(string); valid && validTheme(theme) {
			settings.Theme = theme
		}
	} else {
		legacy, legacyOK := s.data.Settings[userID]
		if legacyOK && validTheme(legacy.Theme) {
			settings.Theme = legacy.Theme
		}
	}
	if value, ok := s.settingLocked(SettingScopeUser, userID, "ui", "backgroundcolor"); ok {
		if color, valid := value.Value.(string); valid && validBackgroundColor(color) {
			settings.BackgroundColor = strings.ToLower(color)
		}
	}
	if value, ok := s.settingLocked(SettingScopeUser, userID, "ui", "wallpaperaccentcolor"); ok {
		if color, valid := value.Value.(string); valid && validBackgroundColor(color) {
			settings.WallpaperAccentColor = strings.ToLower(color)
		}
	}
	// Preserve the old personal accent on upgrade unless a separate UI accent was chosen.
	if value, ok := s.settingLocked(SettingScopeUser, userID, "ui", "accentcolor"); ok {
		if color, valid := value.Value.(string); valid && validBackgroundColor(color) {
			settings.AccentColor = strings.ToLower(color)
		}
	} else if value, ok := s.settingLocked(SettingScopeUser, userID, "ui", "wallpaperaccentcolor"); ok {
		if color, valid := value.Value.(string); valid && validBackgroundColor(color) {
			settings.AccentColor = strings.ToLower(color)
		}
	}
	if value, ok := s.settingLocked(SettingScopeUser, userID, "ui", "wallpaperangle"); ok {
		if angle, valid := numericSettingInt(value.Value); valid && angle >= 0 && angle <= 359 {
			settings.WallpaperAngle = angle
		}
	}
	if value, ok := s.settingLocked(SettingScopeUser, userID, "ui", "glassclarity"); ok {
		if n, valid := numericSettingInt(value.Value); valid && n >= 0 && n <= 100 {
			settings.GlassClarity = n
		}
	}
	if value, ok := s.settingLocked(SettingScopeUser, userID, "ui", "glasscontrast"); ok {
		if b, valid := value.Value.(bool); valid {
			settings.GlassContrast = b
		}
	}
	if value, ok := s.settingLocked(SettingScopeUser, userID, "ui", "wallpaper"); ok {
		if wallpaper, valid := value.Value.(string); valid && validWallpaperID(wallpaper) {
			settings.WallpaperID = wallpaper
		}
	}
	if value, ok := s.settingLocked(SettingScopeUser, userID, "ui", "wallpapersource"); ok {
		if source, valid := value.Value.(string); valid && (source == "nelvi" || source == "unsplash") {
			settings.WallpaperSource = source
		}
	}
	if value, ok := s.settingLocked(SettingScopeUser, userID, "ui", "wallpaperexternal"); ok {
		raw, _ := json.Marshal(value.Value)
		var external ExternalWallpaper
		if json.Unmarshal(raw, &external) == nil && external.Source == "unsplash" && external.PhotoID != "" && external.ImageURL != "" {
			settings.WallpaperExternal = &external
		}
	}
	if settings.WallpaperSource == "unsplash" && settings.WallpaperExternal == nil {
		settings.WallpaperSource = "nelvi"
	}
	if value, ok := s.settingLocked(SettingScopeUser, userID, "ui", "locale"); ok {
		if locale, valid := value.Value.(string); valid && validLocalePreference(locale) {
			settings.Locale = locale
		}
	}
	return settings, nil
}

func (s *Store) UpdateSettings(ctx context.Context, userID, theme, backgroundColor string) (UserSettings, error) {
	return s.UpdateSettingsWithDefaults(ctx, userID, theme, backgroundColor, "system", defaultBackgroundColor)
}

func (s *Store) UpdateSettingsWithDefaults(ctx context.Context, userID, theme, backgroundColor, defaultTheme, defaultBackground string) (UserSettings, error) {
	current, err := s.SettingsWithDefaults(ctx, userID, defaultTheme, defaultBackground)
	if err != nil {
		return UserSettings{}, err
	}
	result := current
	if theme != "" {
		if !validTheme(theme) {
			return UserSettings{}, errors.New("Ungültiges Erscheinungsbild")
		}
		if _, err := s.SetSetting(ctx, SettingScopeUser, userID, "ui", "theme", theme); err != nil {
			return UserSettings{}, err
		}
		result.Theme = theme
	}
	if backgroundColor != "" {
		if !validBackgroundColor(backgroundColor) {
			return UserSettings{}, errors.New("Ungültige Hintergrundfarbe")
		}
		backgroundColor = strings.ToLower(backgroundColor)
		if _, err := s.SetSetting(ctx, SettingScopeUser, userID, "ui", "backgroundcolor", backgroundColor); err != nil {
			return UserSettings{}, err
		}
		result.BackgroundColor = backgroundColor
	}
	return result, nil
}

func validTheme(theme string) bool { return theme == "system" || theme == "light" || theme == "dark" }
func validLocalePreference(locale string) bool {
	return locale == "auto" || locale == "de-DE" || locale == "en-US"
}

var supportedWallpaperIDs = map[string]struct{}{
	"silk": {}, "mesh": {}, "halo": {}, "prism": {}, "ribbons": {}, "waves": {},
	"orbit": {}, "facets": {}, "grid": {}, "strata": {}, "comet": {}, "dunes": {},
	"horizon": {}, "pulse": {}, "lattice": {}, "nebula": {}, "folds": {}, "studio": {},
	"collection-aurora-glas": {}, "collection-blaue-seide": {}, "collection-lichtbrise": {}, "collection-violette-facetten": {}, "collection-fliessende-wellen": {}, "collection-sommerwiese": {}, "collection-sanfte-huegel": {}, "collection-morgenlicht": {}, "collection-herbstgold": {}, "collection-fruehlingsblumen": {}, "collection-kuestenblick": {}, "collection-fjordmorgen": {}, "collection-bergsee": {}, "collection-mondwiese": {}, "collection-violette-daemmerung": {}, "collection-sternennacht": {},
}

func validWallpaperID(value string) bool {
	_, ok := supportedWallpaperIDs[strings.TrimSpace(value)]
	return ok
}

func numericSettingInt(value any) (int, bool) {
	switch typed := value.(type) {
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case float64:
		if typed != float64(int(typed)) {
			return 0, false
		}
		return int(typed), true
	default:
		return 0, false
	}
}

func validBackgroundColor(value string) bool {
	if len(value) != 7 || value[0] != '#' {
		return false
	}
	for _, ch := range value[1:] {
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')) {
			return false
		}
	}
	return true
}

func (s *Store) ensurePrincipalKindsLocked() bool {
	changed := false
	for i := range s.data.Users {
		kind := principalKind(s.data.Users[i])
		if s.data.Users[i].Kind != kind {
			s.data.Users[i].Kind = kind
			changed = true
		}
	}
	return changed
}

func principalKind(user User) string {
	if user.Kind == PrincipalService {
		return PrincipalService
	}
	if user.Kind == PrincipalComposeVisitor {
		return PrincipalComposeVisitor
	}
	if user.Kind == PrincipalComposeVisitor {
		return PrincipalComposeVisitor
	}
	return PrincipalHuman
}

func (s *Store) ensureBaseGroupsLocked() bool {
	changed := false
	nowValue := now()
	ensure := func(id, name, description string, permissions []string) {
		for i := range s.data.Groups {
			if s.data.Groups[i].ID == id {
				if id == "nelvi-administrators" && !containsString(s.data.Groups[i].Permissions, "*") {
					s.data.Groups[i].Permissions = []string{"*"}
					s.data.Groups[i].UpdatedAt = nowValue
					changed = true
				}
				if id == "nelvi-users" {
					for _, permission := range permissions {
						if !containsString(s.data.Groups[i].Permissions, permission) {
							s.data.Groups[i].Permissions = append(s.data.Groups[i].Permissions, permission)
							s.data.Groups[i].UpdatedAt = nowValue
							changed = true
						}
					}
				}
				return
			}
		}
		s.data.Groups = append(s.data.Groups, Group{ID: id, OrganizationID: DefaultOrganizationID, Name: name, Description: description, Permissions: append([]string(nil), permissions...), System: true, CreatedAt: nowValue, UpdatedAt: nowValue})
		changed = true
	}
	ensure("nelvi-administrators", "Administratoren", "Technischer Nelvi-Vollzugriff.", []string{"*"})
	ensure("nelvi-users", "Benutzer", "Standardrechte für angemeldete Nelvi-Benutzer.", []string{"nelvi.registry.read", "nelvi.system.read", "nelvi.background.read", "nelvi.runtime.use", "nelvi.settings.read", "nelvi.settings.write", "nelvi.files.use"})
	for i := range s.data.Users {
		if len(s.data.Users[i].GroupIDs) == 0 {
			s.data.Users[i].GroupIDs = []string{"nelvi-users"}
			if s.data.Users[i].Role == "admin" {
				s.data.Users[i].GroupIDs = []string{"nelvi-administrators", "nelvi-users"}
			}
			changed = true
		}
	}
	return changed
}

func (s *Store) normalizeGroupIDsLocked(groupIDs []string, role string) []string {
	known := map[string]bool{}
	for _, group := range s.data.Groups {
		// Technical groups are only managed at the platform/root level.
		if group.OrganizationID == "" || group.OrganizationID == DefaultOrganizationID {
			known[group.ID] = true
		}
	}
	seen := map[string]bool{}
	result := []string{}
	for _, id := range groupIDs {
		id = strings.TrimSpace(id)
		if id != "" && known[id] && !seen[id] {
			seen[id] = true
			result = append(result, id)
		}
	}
	if !seen["nelvi-users"] {
		result = append(result, "nelvi-users")
		seen["nelvi-users"] = true
	}
	if role == "admin" && !seen["nelvi-administrators"] {
		result = append(result, "nelvi-administrators")
	}
	if role != "admin" {
		filtered := result[:0]
		for _, id := range result {
			if id != "nelvi-administrators" {
				filtered = append(filtered, id)
			}
		}
		result = filtered
	}
	sort.Strings(result)
	return result
}

func containsString(values []string, needle string) bool {
	for _, value := range values {
		if value == needle {
			return true
		}
	}
	return false
}

func (s *Store) enabledAdminCountLocked() int {
	count := 0
	for _, user := range s.data.Users {
		if user.Enabled && user.Role == "admin" {
			count++
		}
	}
	return count
}

func (s *Store) persistMutationLocked(before state) error {
	if err := s.saveLocked(); err != nil {
		s.data = before
		return err
	}
	return nil
}

func cloneState(source state) state {
	result := state{
		Version:                        source.Version,
		Edition:                        source.Edition,
		EditionDeployment:              cloneEditionDeployment(source.EditionDeployment),
		Users:                          make([]User, len(source.Users)),
		ComposeVisitors:                append([]ComposeVisitorAccount(nil), source.ComposeVisitors...),
		Groups:                         make([]Group, len(source.Groups)),
		Organizations:                  append([]Organization(nil), source.Organizations...),
		ComposeSites:                   append([]ComposeSite(nil), source.ComposeSites...),
		ComposeTemplateLibraries:       append([]ComposeTemplateLibrary(nil), source.ComposeTemplateLibraries...),
		ComposeTemplateRevisions:       append([]ComposeTemplateRevision(nil), source.ComposeTemplateRevisions...),
		ComposePages:                   make([]ComposePage, len(source.ComposePages)),
		ComposeRevisions:               make([]ComposePageRevision, len(source.ComposeRevisions)),
		ComposeDomains:                 append([]ComposeDomain(nil), source.ComposeDomains...),
		WorkspaceDomains:               append([]WorkspaceDomain(nil), source.WorkspaceDomains...),
		WorkspaceDomainDelegations:     append([]WorkspaceDomainDelegation(nil), source.WorkspaceDomainDelegations...),
		ComposePublications:            make([]ComposePublication, len(source.ComposePublications)),
		ComposeSubmissions:             append([]ComposeSubmission(nil), source.ComposeSubmissions...),
		OrganizationAssignments:        make([]OrganizationAssignment, len(source.OrganizationAssignments)),
		OrganizationBundles:            append([]OrganizationBundle(nil), source.OrganizationBundles...),
		OrganizationBundlesInitialized: source.OrganizationBundlesInitialized,
		Settings:                       make(map[string]UserSettings, len(source.Settings)),
		SettingValues:                  make([]SettingRecord, len(source.SettingValues)),
		Entities:                       make(map[string]map[string]EntityRecord, len(source.Entities)),
		Sessions:                       append([]AuthSession(nil), source.Sessions...),
		APITokens:                      append([]APIToken(nil), source.APITokens...),
		Outbox:                         append([]OutboxEvent(nil), source.Outbox...),
		Idempotency:                    append([]IdempotencyRecord(nil), source.Idempotency...),
		CommandAudit:                   make([]CommandAuditEntry, len(source.CommandAudit)),
		Secrets:                        append([]SecretRecord(nil), source.Secrets...),
		SecretAudit:                    append([]SecretAuditEntry(nil), source.SecretAudit...),
		NetworkAudit:                   append([]NetworkAuditEntry(nil), source.NetworkAudit...),
		AddonAudit:                     append([]AddonAuditEntry(nil), source.AddonAudit...),
		BundleAudit:                    make([]BundleAuditEntry, len(source.BundleAudit)),
		WorkerJobs:                     make([]WorkerJob, len(source.WorkerJobs)),
		Notifications:                  append([]NotificationRecord(nil), source.Notifications...),
		NotificationPreferences:        append([]NotificationPreference(nil), source.NotificationPreferences...),
		Files:                          make([]FileRecord, len(source.Files)),
		FileDelegations:                append([]FileDelegation(nil), source.FileDelegations...),
		StorageQuotas:                  append([]StorageQuota(nil), source.StorageQuotas...),
		StorageSources:                 append([]StorageSource(nil), source.StorageSources...),
		StorageGroups:                  make([]StorageGroup, len(source.StorageGroups)),
		StorageAssignments:             append([]StorageAssignment(nil), source.StorageAssignments...),
		PrimaryStorage:                 append([]PrimaryStorage(nil), source.PrimaryStorage...),
		FileReservations:               append([]FileReservation(nil), source.FileReservations...),
		OAuthState:                     append([]OAuthStateRecord(nil), source.OAuthState...),
	}
	for i, group := range source.StorageGroups {
		result.StorageGroups[i] = group
		result.StorageGroups[i].SourceIDs = append([]string(nil), group.SourceIDs...)
	}
	for i := range result.WorkspaceDomains {
		result.WorkspaceDomains[i] = copyWorkspaceDomain(source.WorkspaceDomains[i])
	}
	for i := range result.OrganizationBundles {
		result.OrganizationBundles[i].AllowedUserIDs = append([]string(nil), source.OrganizationBundles[i].AllowedUserIDs...)
		result.OrganizationBundles[i].AllowedGroupIDs = append([]string(nil), source.OrganizationBundles[i].AllowedGroupIDs...)
	}
	for i := range result.ComposeTemplateRevisions {
		result.ComposeTemplateRevisions[i].Templates = cloneComposeTemplates(source.ComposeTemplateRevisions[i].Templates)
	}
	for i := range result.ComposeTemplateLibraries {
		result.ComposeTemplateLibraries[i].Templates = cloneComposeTemplates(source.ComposeTemplateLibraries[i].Templates)
	}
	for i := range result.ComposeSites {
		result.ComposeSites[i].Chrome.Links = append([]ComposePublicNavigation(nil), source.ComposeSites[i].Chrome.Links...)
		result.ComposeSites[i].Templates = cloneComposeTemplates(source.ComposeSites[i].Templates)
		result.ComposeSites[i].Media = append([]ComposeMediaAsset(nil), source.ComposeSites[i].Media...)
	}
	for i, pub := range source.ComposePublications {
		result.ComposePublications[i] = cloneComposePublication(pub)
	}
	for i, page := range source.ComposePages {
		result.ComposePages[i] = cloneComposePage(page)
	}
	for i, rev := range source.ComposeRevisions {
		result.ComposeRevisions[i] = cloneComposeRevision(rev)
	}
	copy(result.Users, source.Users)
	for i := range result.Users {
		result.Users[i].GroupIDs = append([]string(nil), source.Users[i].GroupIDs...)
	}
	copy(result.Groups, source.Groups)
	copy(result.OrganizationAssignments, source.OrganizationAssignments)
	for i := range result.OrganizationAssignments {
		result.OrganizationAssignments[i].GroupIDs = append([]string(nil), source.OrganizationAssignments[i].GroupIDs...)
	}
	for i := range result.Groups {
		result.Groups[i] = cloneGroup(source.Groups[i])
	}
	for i := range result.Outbox {
		result.Outbox[i].Data = append(json.RawMessage(nil), source.Outbox[i].Data...)
	}
	for i := range result.Idempotency {
		result.Idempotency[i].Result = append(json.RawMessage(nil), source.Idempotency[i].Result...)
	}
	for i := range source.CommandAudit {
		result.CommandAudit[i] = cloneCommandAudit(source.CommandAudit[i])
	}
	for i := range source.BundleAudit {
		result.BundleAudit[i] = source.BundleAudit[i]
		result.BundleAudit[i].Details = append(json.RawMessage(nil), source.BundleAudit[i].Details...)
	}
	for i := range source.WorkerJobs {
		result.WorkerJobs[i] = cloneWorkerJob(source.WorkerJobs[i])
	}
	for i := range source.Files {
		result.Files[i] = cloneFileRecord(source.Files[i])
	}
	for key, value := range source.Settings {
		result.Settings[key] = value
	}
	for i := range source.SettingValues {
		result.SettingValues[i] = cloneSettingRecord(source.SettingValues[i])
	}
	for entityType, records := range source.Entities {
		cloned := make(map[string]EntityRecord, len(records))
		for id, record := range records {
			cloned[id] = cloneRecord(record)
		}
		result.Entities[entityType] = cloned
	}
	return result
}

// OnServiceInputsChanged registers the single observer of the state that decides
// which services must run. It is called while the store is locked and must not
// block.
func (s *Store) OnServiceInputsChanged(fn func()) {
	s.observerMu.Lock()
	defer s.observerMu.Unlock()
	s.serviceObserver, s.serviceInputs = fn, [sha256.Size]byte{}
}

// notifyServiceInputsLocked ignores unrelated writes such as sessions or jobs.
func (s *Store) notifyServiceInputsLocked() {
	s.observerMu.Lock()
	defer s.observerMu.Unlock()
	if s.serviceObserver == nil {
		return
	}
	type principal struct {
		ID      string
		Enabled bool
	}
	users := make([]principal, len(s.data.Users))
	for i, user := range s.data.Users {
		users[i] = principal{user.ID, user.Enabled}
	}
	var intents []SettingRecord
	for _, record := range s.data.SettingValues {
		if record.Namespace == ServiceLifecycleSettingsNamespace {
			intents = append(intents, record)
		}
	}
	raw, err := json.Marshal([]any{users, s.data.Organizations, s.data.OrganizationAssignments, s.data.OrganizationBundles, intents})
	if err != nil {
		s.serviceObserver()
		return
	}
	if digest := sha256.Sum256(raw); digest != s.serviceInputs {
		s.serviceInputs = digest
		s.serviceObserver()
	}
}

func (s *Store) saveLocked() error {
	err := s.persistLocked()
	if err == nil {
		s.notifyServiceInputsLocked()
	}
	return err
}

func (s *Store) persistLocked() error {
	if err := validateEditionState(s.data); err != nil {
		return err
	}
	if err := validateEditionDeployment(s.data); err != nil {
		return err
	}
	parent := s.mu.writeContext
	if parent == nil {
		return statebackend.ErrLockLost
	}
	if err := lockservice.Validate(parent); err != nil {
		return statebackend.Unavailable(err)
	}
	raw, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}
	if s.backend != nil {
		if s.syncErr != nil {
			return statebackend.Unavailable(s.syncErr)
		}
		ctx, cancel := context.WithTimeout(parent, sharedStateTimeout)
		defer cancel()
		if _, ok := s.backend.(statebackend.CoordinatedBackend); ok {
			if s.mu.guard == nil {
				return statebackend.ErrLockLost
			}
			revision, err := s.mu.guard.SaveVersioned(ctx, raw)
			if err != nil {
				if cause := lockservice.ContextError(ctx); cause != nil {
					err = errors.Join(err, cause)
				}
			}
			if err == nil {
				s.backendRevision = revision
			} else {
				s.syncErr = statebackend.Unavailable(err)
			}
			return statebackend.Unavailable(err)
		}
		return statebackend.Unavailable(s.backend.Save(ctx, raw))
	}
	tmp := s.path + ".tmp"
	file, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return statebackend.Unavailable(err)
	}
	if _, err = file.Write(raw); err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		_ = os.Remove(tmp)
		return statebackend.Unavailable(err)
	}
	if closeErr != nil {
		_ = os.Remove(tmp)
		return statebackend.Unavailable(closeErr)
	}
	if err := lockservice.Validate(parent); err != nil {
		_ = os.Remove(tmp)
		return statebackend.Unavailable(err)
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		return statebackend.Unavailable(err)
	}
	if dir, err := os.Open(filepath.Dir(s.path)); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}

func newUser(username, displayName, role, password string) (User, error) {
	hash, err := hashPassword(password)
	if err != nil {
		return User{}, err
	}
	username = normalizeUsername(username)
	displayName = strings.TrimSpace(displayName)
	if displayName == "" {
		displayName = username
	}
	timestamp := now()
	return User{ID: randomID(), Kind: PrincipalHuman, Username: username, DisplayName: displayName, Role: normalizeRole(role), Enabled: true, PasswordHash: hash, CreatedAt: timestamp, UpdatedAt: timestamp}, nil
}

func public(user User) PublicUser {
	return PublicUser{ID: user.ID, Kind: principalKind(user), Username: user.Username, DisplayName: user.DisplayName, Role: user.Role, Enabled: user.Enabled, GroupIDs: append([]string(nil), user.GroupIDs...), GlobalGroupIDs: append([]string(nil), user.GroupIDs...), CreatedAt: user.CreatedAt, UpdatedAt: user.UpdatedAt}
}

func normalizeUsername(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func normalizeRole(value string) string {
	if strings.EqualFold(strings.TrimSpace(value), "admin") {
		return "admin"
	}
	return "user"
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }

func randomID() string {
	buf := make([]byte, 16)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

func hashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	hash := pbkdf2SHA256([]byte(password), salt, passwordIterations, 32)
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", passwordIterations, base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(hash)), nil
}

func verifyPassword(password, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2-sha256" {
		return false
	}
	iterations, err := strconv.Atoi(parts[1])
	if err != nil || iterations < 10000 || iterations > 1000000 {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[2])
	if err != nil {
		return false
	}
	expected, err := base64.RawStdEncoding.DecodeString(parts[3])
	if err != nil || len(expected) == 0 {
		return false
	}
	actual := pbkdf2SHA256([]byte(password), salt, iterations, len(expected))
	return subtle.ConstantTimeCompare(actual, expected) == 1
}

func pbkdf2SHA256(password, salt []byte, iterations, keyLength int) []byte {
	hashLength := sha256.Size
	blocks := (keyLength + hashLength - 1) / hashLength
	result := make([]byte, 0, blocks*hashLength)
	for block := 1; block <= blocks; block++ {
		mac := hmac.New(sha256.New, password)
		_, _ = mac.Write(salt)
		counter := []byte{byte(block >> 24), byte(block >> 16), byte(block >> 8), byte(block)}
		_, _ = mac.Write(counter)
		u := mac.Sum(nil)
		t := append([]byte(nil), u...)
		for iteration := 1; iteration < iterations; iteration++ {
			mac = hmac.New(sha256.New, password)
			_, _ = mac.Write(u)
			u = mac.Sum(nil)
			for index := range t {
				t[index] ^= u[index]
			}
		}
		result = append(result, t...)
	}
	return result[:keyLength]
}

// ExportSnapshot returns a coherent, backend-neutral Nelvi state snapshot.
// Shared backends are refreshed through coordinatedMutex before serialization.
func (s *Store) ExportSnapshot(ctx context.Context) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if lockErr := s.mu.AcquireRead(ctx); lockErr != nil {
		return nil, lockErr
	}
	defer s.mu.RUnlock()
	if s.syncErr != nil {
		return nil, s.syncErr
	}
	return json.MarshalIndent(s.data, "", "  ")
}

// RestoreSnapshot atomically replaces the durable state with a validated
// snapshot. Restore is intended for offline recovery; callers must stop the
// running Core before invoking it.
func (s *Store) RestoreSnapshot(ctx context.Context, raw []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := ValidateSnapshot(raw); err != nil {
		return err
	}
	if lockErr := s.mu.AcquireWrite(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.Unlock()
	before := cloneState(s.data)
	if s.editionDeploymentActiveLocked() {
		return errors.New("EDITION_DEPLOYMENT_RECOVERY_REQUIRED")
	}
	if err := s.decodeState(raw); err != nil {
		return err
	}
	s.data.Edition = before.Edition // Restore data, not the operator-selected installation edition.
	s.data.EditionDeployment = nil  // Data snapshots never grant deployment authority.
	s.normalizeStateFoundationLocked()
	if err := s.saveLocked(); err != nil {
		s.data = before
		return err
	}
	return nil
}

// Health verifies that the configured persistence backend is reachable.
func (s *Store) Health(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.backend != nil {
		return s.backend.Health(ctx)
	}
	if lockErr := s.mu.AcquireRead(ctx); lockErr != nil {
		return lockErr
	}
	defer s.mu.RUnlock()
	dir := filepath.Dir(s.path)
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("state directory is not a directory")
	}
	return nil
}

func (s *Store) Close() error {
	if s.backend != nil {
		return s.backend.Close()
	}
	return nil
}

func (s *Store) BackendName() string {
	if s.backend != nil {
		return s.backend.Name()
	}
	return "local"
}

// ValidateSnapshot checks that an on-disk Nelvi state can be consumed by this
// binary before it is seeded into another backend. It performs no mutations.
func ValidateSnapshot(raw []byte) error {
	var candidate state
	if err := json.Unmarshal(raw, &candidate); err != nil {
		return fmt.Errorf("decode state: %w", err)
	}
	if candidate.Version != stateVersion {
		return fmt.Errorf("unsupported Nelvi state version %d; Nelvi 1.0 RC1 requires state baseline v%d", candidate.Version, stateVersion)
	}
	if err := validateGroupGraph(candidate.Groups); err != nil {
		return err
	}
	return validateEditionState(candidate)
}

func SupportedStateVersion() int { return stateVersion }
