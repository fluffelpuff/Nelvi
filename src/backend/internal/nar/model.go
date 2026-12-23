package nar

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"nelvi/internal/oauthclient"
)

const FormatVersion uint64 = 1

const (
	FormatApp     = "nelvi.app"
	FormatService = "nelvi.service"
	FormatAddon   = "nelvi.addon"
	FormatBundle  = "nelvi.bundle"
)

const (
	ExtensionApp     = ".napp"
	ExtensionService = ".nservice"
	ExtensionAddon   = ".naddon"
	ExtensionBundle  = ".nbundle"
)

const (
	MaxArtifactBytes = 256 * 1024 * 1024
	MaxResourceBytes = 64 * 1024 * 1024
	MaxResources     = 4096
	// ResourceTypeNexa is a compiled Nexa program (NXBF). It is a window UI and logic in one.
	ResourceTypeNexa    = "nexa"
	MaxNexaProgramBytes = 1024 * 1024 // stays below the WebSocket binary resource limit
	MaxComponents       = 1024
)

var (
	identifierPattern           = regexp.MustCompile(`^[a-z][a-z0-9]*(?:[._-][a-z0-9]+)*$`)
	versionPattern              = regexp.MustCompile(`^(?:[0-9]+(?:\.[0-9]+){0,2}(?:[-+][A-Za-z0-9.-]+)?|[0-9]{2}\.(?:0[1-9]|1[0-2])\.(?:0|[1-9][0-9]{0,2})\.[0-9]{6}[1-9][0-9]*)$`)
	handlerPattern              = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]*$`)
	serviceContainerPathPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)
	permissionPattern           = regexp.MustCompile(`^[a-z][A-Za-z0-9]*(?:[._-][A-Za-z0-9]+)*$`)
)

type Metadata struct {
	Name         string
	Description  string
	Publisher    string
	IconResource string
}

type Resource struct {
	ID        string
	Type      string
	MediaType string
	Content   []byte
	SHA256    []byte
}

func NewResource(id, typ, mediaType string, content []byte) Resource {
	sum := sha256.Sum256(content)
	return Resource{
		ID:        strings.TrimSpace(id),
		Type:      strings.TrimSpace(typ),
		MediaType: strings.TrimSpace(mediaType),
		Content:   append([]byte(nil), content...),
		SHA256:    append([]byte(nil), sum[:]...),
	}
}

func (r Resource) SHA256Hex() string { return hex.EncodeToString(r.SHA256) }

type Signature struct {
	Algorithm string
	KeyID     string
	PublicKey []byte
	Value     []byte
}

type RetryPolicy struct {
	MaxAttempts uint64 `json:"maxAttempts,omitempty"`
	Strategy    string `json:"strategy,omitempty"`
}

type WorkerDefinition struct {
	ID         string      `json:"id"`
	Runtime    string      `json:"runtime"`
	Entry      string      `json:"entry"`
	Idempotent bool        `json:"idempotent,omitempty"`
	TimeoutMs  uint64      `json:"timeoutMs,omitempty"`
	Priority   int64       `json:"priority,omitempty"`
	Retry      RetryPolicy `json:"retry,omitempty"`
}

// WorkerSchedule starts a durable worker on a backend-controlled schedule.
// Exactly one of EveryMs or Cron is set. Cron uses five UTC fields
// (minute, hour, day-of-month, month, day-of-week).
type WorkerSchedule struct {
	ID       string `json:"id"`
	WorkerID string `json:"workerId"`
	Scope    string `json:"scope"`
	EveryMs  uint64 `json:"everyMs,omitempty"`
	Cron     string `json:"cron,omitempty"`
}

// WorkerEventSubscription turns a durable Nelvi event into a durable worker job.
type WorkerEventSubscription struct {
	Event    string `json:"event"`
	WorkerID string `json:"workerId"`
	Scope    string `json:"scope"`
}

type WindowDefinition struct {
	ID            string
	Title         string
	UI            string
	Initial       bool
	Singleton     bool
	Width         uint64
	Height        uint64
	MinWidth      uint64
	MinHeight     uint64
	Resizable     *bool
	AllowMaximize *bool
	Controls      string
	ResizeWidth   *bool
	ResizeHeight  *bool
	Fixed         *bool
}

// FileAssociation declares file types that may be opened by an app. It does not
// grant file access; normal file and app authorization remains authoritative.
type FileAssociation struct {
	MIMETypes  []string `json:"mimeTypes,omitempty"`
	Extensions []string `json:"extensions,omitempty"`
}

// ServiceDependency declares a service API that an app or container service
// is allowed to invoke. It is a dependency/routing contract; the Core checks
// the caller and target permissions for every invocation.
type ServiceDependency struct {
	ServiceID string   `json:"serviceId"`
	Version   string   `json:"version,omitempty"`
	Methods   []string `json:"methods"`
}

// OAuthProviderRegistration is an optional, non-secret provider descriptor.
// An app publisher supplies protocol metadata once; administrators never enter
// client IDs or providers manually for a server supporting RFC 7591 registration.
// The installed NAR is the canonical authorization record for these settings.
type OAuthProviderRegistration struct {
	Name                  string `json:"name"`
	Issuer                string `json:"issuer,omitempty"`
	AuthorizationEndpoint string `json:"authorizationEndpoint"`
	TokenEndpoint         string `json:"tokenEndpoint"`
	JWKSURI               string `json:"jwksUri,omitempty"`
	RegistrationEndpoint  string `json:"registrationEndpoint"`
	// DiscoverRegistration resolves RFC 7591 registration from the issuer's
	// verified OIDC metadata. It is not an alternate token or OAuth flow.
	DiscoverRegistration bool     `json:"discoverRegistration,omitempty"`
	AllowedOrigins       []string `json:"allowedOrigins"`
}

// OAuthIntegration declares the personal connection and scopes an app needs.
type OAuthIntegration struct {
	Provider     string                     `json:"provider"`
	Scopes       []string                   `json:"scopes"`
	Registration *OAuthProviderRegistration `json:"registration,omitempty"`
}

type AppSpec struct {
	Type              string
	Native            *NativeAppSpec
	NativeInstall     *NativeInstallSpec
	OAuthIntegrations []OAuthIntegration
	// LaunchPermission gates catalog visibility and launch authorization for the app.
	LaunchPermission string
	// GuestAccess is an explicit developer opt-in, never inferred from permissions.
	GuestAccess bool
	// Targets explicitly declares supported execution worlds in the signed NAR.
	// Empty means legacy semantics (both) and preserves previously installed apps.
	// This field never implies authentication or public guest capabilities.
	Targets []string
	// SingleInstance controls whether launching the app reuses one client-side AppInstance.
	// Window-level Singleton remains independent and only limits one window type per instance.
	SingleInstance   bool
	Windows          []WindowDefinition
	FileAssociations []FileAssociation
	// PickFileOnLaunch requests the existing Shell file picker before initial windows are created.
	PickFileOnLaunch    bool
	ServiceDependencies []ServiceDependency
	Workers             []WorkerDefinition
	Schedules           []WorkerSchedule
	WorkerSubscriptions []WorkerEventSubscription
}

type ServiceTimer struct {
	ID      string
	EveryMs uint64
	Handler string
}

type ServiceSubscription struct {
	Event   string
	Handler string
}

// ServiceContainerFile maps an embedded NAR resource to a safe path in the
// future service image. Paths are relative to /app and are never host paths.
type ServiceContainerFile struct {
	Resource   string `json:"resource"`
	Path       string `json:"path"`
	Executable bool   `json:"executable,omitempty"`
}

// ServiceHealthcheck currently supports process-liveness checks only. Network
// healthchecks are intentionally not part of the initial container contract.
type ServiceHealthcheck struct {
	Kind       string `json:"kind"`
	IntervalMs uint64 `json:"intervalMs"`
	TimeoutMs  uint64 `json:"timeoutMs"`
	Retries    uint64 `json:"retries"`
}

// ServiceAPIMethod is a public method exposed by the long-running service API.
// Permission is required so calls always pass through Nelvi's existing
// authorization system instead of treating manifest visibility as security.
type ServiceAPIMethod struct {
	ID         string `json:"id"`
	Permission string `json:"permission"`
}

// ServiceConfigField declares one typed, organization-scoped configuration
// value. Secret material must never be represented by a configuration field.
type ServiceConfigField struct {
	Key         string   `json:"key"`
	Type        string   `json:"type"`
	Description string   `json:"description,omitempty"`
	Required    bool     `json:"required,omitempty"`
	Default     any      `json:"default,omitempty"`
	Enum        []string `json:"enum,omitempty"`
	MaxLength   uint64   `json:"maxLength,omitempty"`
}

// ServiceSecret declares a named secret alias. The actual organization-owned
// secret is bound by an administrator after installation and is never stored
// in the signed NAR artifact.
type ServiceSecret struct {
	ID          string `json:"id"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"`
}

// ServiceContainerSpec is the declarative, portable container contract for a
// long-running service. NetworkPolicy remains core-only by default; individual
// declared capabilities may add only their narrowly scoped Nelvi data-plane peer.
type ServiceContainerSpec struct {
	Protocol      string                 `json:"protocol"`
	NetworkPolicy string                 `json:"networkPolicy"`
	APIPort       uint64                 `json:"apiPort,omitempty"`
	Files         []ServiceContainerFile `json:"files,omitempty"`
	Args          []string               `json:"args,omitempty"`
	Healthcheck   *ServiceHealthcheck    `json:"healthcheck,omitempty"`
}

type ServiceSpec struct {
	// Execution defaults to callback for existing NAR v1 services. Container
	// services are described by the same .nservice artifact but are not run by
	// the legacy callback executor.
	Execution           string                `json:"execution,omitempty"`
	Runtime             string                `json:"runtime"`
	Entry               string                `json:"entry"`
	Container           *ServiceContainerSpec `json:"container,omitempty"`
	APIMethods          []ServiceAPIMethod    `json:"apiMethods,omitempty"`
	ServiceDependencies []ServiceDependency   `json:"serviceDependencies,omitempty"`
	Configuration       []ServiceConfigField  `json:"configuration,omitempty"`
	Secrets             []ServiceSecret       `json:"secrets,omitempty"`
	Scope               string                `json:"scope"`
	Start               string                `json:"start"`
	Restart             string                `json:"restart"`
	MemoryMB            uint64                `json:"memoryMb,omitempty"`
	// CPUMillis is the container CPU quota in millicores. Zero selects the
	// platform default (1000 = one CPU).
	CPUMillis uint64 `json:"cpuMillis,omitempty"`
	// PIDsLimit bounds the number of processes/threads in a service container.
	// Zero selects the platform default (64).
	PIDsLimit           uint64                    `json:"pidsLimit,omitempty"`
	CallbackTimeoutMs   uint64                    `json:"callbackTimeoutMs,omitempty"`
	Timers              []ServiceTimer            `json:"timers,omitempty"`
	Subscriptions       []ServiceSubscription     `json:"subscriptions,omitempty"`
	Workers             []WorkerDefinition        `json:"workers,omitempty"`
	Schedules           []WorkerSchedule          `json:"schedules,omitempty"`
	WorkerSubscriptions []WorkerEventSubscription `json:"workerSubscriptions,omitempty"`
}

type AddonCommand struct {
	ID         string
	Handler    string
	Permission string
}

type AddonAPI struct {
	ID         string
	Handler    string
	Permission string
}

type AddonSubscription struct {
	Event   string
	Handler string
}

type AddonSpec struct {
	Runtime             string
	Entry               string
	Protocol            string
	MemoryMB            uint64
	TimeoutMs           uint64
	Commands            []AddonCommand
	APIs                []AddonAPI
	Subscriptions       []AddonSubscription
	Workers             []WorkerDefinition
	Schedules           []WorkerSchedule
	WorkerSubscriptions []WorkerEventSubscription
}

type EmbeddedComponent struct {
	Kind     string
	ID       string
	SHA256   []byte
	Artifact []byte
}

type BundleSpec struct {
	Components []EmbeddedComponent
}

type Document struct {
	Format        string
	FormatVersion uint64
	ID            string
	Version       string
	Metadata      Metadata
	Permissions   []string
	Resources     []Resource
	App           *AppSpec
	Service       *ServiceSpec
	Addon         *AddonSpec
	Bundle        *BundleSpec
	Signature     *Signature
}

func NewDocument(format, id, version, name string) *Document {
	return &Document{
		Format:        format,
		FormatVersion: FormatVersion,
		ID:            strings.TrimSpace(id),
		Version:       strings.TrimSpace(version),
		Metadata:      Metadata{Name: strings.TrimSpace(name)},
	}
}

func (d *Document) Extension() string {
	switch d.Format {
	case FormatApp:
		return ExtensionApp
	case FormatService:
		return ExtensionService
	case FormatAddon:
		return ExtensionAddon
	case FormatBundle:
		return ExtensionBundle
	default:
		return ""
	}
}

func (d *Document) Resource(id string) (Resource, bool) {
	for _, resource := range d.Resources {
		if resource.ID == id {
			return resource, true
		}
	}
	return Resource{}, false
}

func (d *Document) Validate() error {
	if d == nil {
		return errors.New("NAR document is nil")
	}
	if d.FormatVersion != FormatVersion {
		return fmt.Errorf("formatVersion must be %d", FormatVersion)
	}
	switch d.Format {
	case FormatApp, FormatService, FormatAddon, FormatBundle:
	default:
		return fmt.Errorf("unsupported NAR format %q", d.Format)
	}
	if !ValidIdentifier(d.ID) {
		return fmt.Errorf("invalid component id %q", d.ID)
	}
	if !ValidVersion(d.Version) {
		return fmt.Errorf("invalid component version %q", d.Version)
	}
	if strings.TrimSpace(d.Metadata.Name) == "" {
		return errors.New("metadata.name is required")
	}
	if d.Metadata.IconResource != "" && !ValidIdentifier(d.Metadata.IconResource) {
		return errors.New("metadata.iconResource must be a resource id")
	}
	if err := validatePermissions(d.Permissions); err != nil {
		return err
	}
	resources, err := validateResources(d.Resources)
	if err != nil {
		return err
	}
	if d.Metadata.IconResource != "" {
		if _, ok := resources[d.Metadata.IconResource]; !ok {
			return fmt.Errorf("metadata.iconResource %q does not exist", d.Metadata.IconResource)
		}
	}

	present := 0
	if d.App != nil {
		present++
	}
	if d.Service != nil {
		present++
	}
	if d.Addon != nil {
		present++
	}
	if d.Bundle != nil {
		present++
	}
	if present != 1 {
		return errors.New("exactly one format payload is required")
	}

	switch d.Format {
	case FormatApp:
		if d.App == nil {
			return errors.New("nelvi.app requires app payload")
		}
		if err := validateApp(*d.App, resources); err != nil {
			return err
		}
		if d.App.Type == AppTypeNativeLinux {
			declared := map[string]bool{}
			for _, p := range d.Permissions {
				declared[p] = true
			}
			if !declared[d.App.LaunchPermission] || !declared["nelvi.runtime.use"] {
				return errors.New("native app must declare launch and runtime permissions")
			}
			if d.Metadata.IconResource != "" {
				if r, ok := resources[d.Metadata.IconResource]; !ok || r.Type != "image" {
					return errors.New("native icon must refer to image")
				}
			}
		}
		if err := ValidateOAuthIntegrations(d.App.OAuthIntegrations, d.Permissions, d.App.LaunchPermission); err != nil {
			return err
		}
	case FormatService:
		if d.Service == nil {
			return errors.New("nelvi.service requires service payload")
		}
		if err := validateService(*d.Service, d.ID, resources); err != nil {
			return err
		}
		for _, permission := range d.Permissions {
			if permission == "nelvi.files.use" && strings.TrimSpace(d.Service.Execution) != "container" {
				return errors.New("nelvi.files.use is only supported by container services")
			}
		}
		declaredPermissions := make(map[string]bool, len(d.Permissions))
		for _, permission := range d.Permissions {
			declaredPermissions[permission] = true
		}
		for _, apiMethod := range d.Service.APIMethods {
			if !declaredPermissions[apiMethod.Permission] {
				return fmt.Errorf("service API method %s permission %s must also be declared by the service", apiMethod.ID, apiMethod.Permission)
			}
		}
		if len(d.Service.ServiceDependencies) > 0 && !declaredPermissions["nelvi.services.invoke"] {
			return errors.New("serviceDependencies require the nelvi.services.invoke capability")
		}
		if strings.TrimSpace(d.Service.Execution) == "container" {
			for _, permission := range d.Permissions {
				if strings.HasPrefix(strings.ToLower(strings.TrimSpace(permission)), "nelvi.network.") {
					return fmt.Errorf("container service may not declare network permissions: %s", permission)
				}
			}
		}
	case FormatAddon:
		if d.Addon == nil {
			return errors.New("nelvi.addon requires addon payload")
		}
		if err := validateAddon(*d.Addon, resources); err != nil {
			return err
		}
	case FormatBundle:
		if d.Bundle == nil {
			return errors.New("nelvi.bundle requires bundle payload")
		}
		if err := validateBundle(*d.Bundle); err != nil {
			return err
		}
	}
	if d.Signature != nil {
		if err := validateSignature(*d.Signature); err != nil {
			return err
		}
	}
	return nil
}

func ValidIdentifier(v string) bool { return identifierPattern.MatchString(strings.TrimSpace(v)) }
func ValidPermissionIdentifier(v string) bool {
	return permissionPattern.MatchString(strings.TrimSpace(v))
}
func ValidVersion(v string) bool { return versionPattern.MatchString(strings.TrimSpace(v)) }

func validatePermissions(values []string) error {
	seen := map[string]bool{}
	for _, permission := range values {
		if !ValidPermissionIdentifier(permission) {
			return fmt.Errorf("invalid permission id %q", permission)
		}
		if seen[permission] {
			return fmt.Errorf("duplicate permission %q", permission)
		}
		seen[permission] = true
	}
	return nil
}

var nexaBinaryMagic = []byte("NXBF")

func validateResources(values []Resource) (map[string]Resource, error) {
	if len(values) > MaxResources {
		return nil, fmt.Errorf("resource count exceeds %d", MaxResources)
	}
	seen := map[string]Resource{}
	for _, resource := range values {
		if !ValidIdentifier(resource.ID) {
			return nil, fmt.Errorf("invalid resource id %q", resource.ID)
		}
		if _, exists := seen[resource.ID]; exists {
			return nil, fmt.Errorf("duplicate resource id %q", resource.ID)
		}
		if !ValidIdentifier(resource.Type) {
			return nil, fmt.Errorf("resource %s has invalid type %q", resource.ID, resource.Type)
		}
		if len(resource.Content) > MaxResourceBytes {
			return nil, fmt.Errorf("resource %s exceeds %d bytes", resource.ID, MaxResourceBytes)
		}
		if len(resource.SHA256) != sha256.Size {
			return nil, fmt.Errorf("resource %s sha256 must contain %d bytes", resource.ID, sha256.Size)
		}
		sum := sha256.Sum256(resource.Content)
		if !equalBytes(sum[:], resource.SHA256) {
			return nil, fmt.Errorf("resource %s sha256 mismatch", resource.ID)
		}
		seen[resource.ID] = resource
	}
	return seen, nil
}

func validateServiceDependencies(owner string, dependencies []ServiceDependency) error {
	if len(dependencies) > 128 {
		return fmt.Errorf("%s.serviceDependencies exceeds 128 entries", owner)
	}
	seenServices := map[string]bool{}
	for i, dependency := range dependencies {
		serviceID := strings.TrimSpace(dependency.ServiceID)
		if !ValidIdentifier(serviceID) {
			return fmt.Errorf("%s serviceDependencies[%d] has invalid service id %q", owner, i, dependency.ServiceID)
		}
		if seenServices[serviceID] {
			return fmt.Errorf("duplicate %s service dependency %q", owner, serviceID)
		}
		seenServices[serviceID] = true
		if dependency.Version != "" && !ValidVersion(dependency.Version) {
			return fmt.Errorf("%s service dependency %s has invalid exact version %q", owner, serviceID, dependency.Version)
		}
		if len(dependency.Methods) == 0 {
			return fmt.Errorf("%s service dependency %s must declare at least one API method", owner, serviceID)
		}
		if len(dependency.Methods) > 128 {
			return fmt.Errorf("%s service dependency %s exceeds 128 API methods", owner, serviceID)
		}
		seenMethods := map[string]bool{}
		for _, method := range dependency.Methods {
			method = strings.TrimSpace(method)
			if !ValidIdentifier(method) {
				return fmt.Errorf("%s service dependency %s has invalid method id %q", owner, serviceID, method)
			}
			if seenMethods[method] {
				return fmt.Errorf("%s service dependency %s repeats method %q", owner, serviceID, method)
			}
			seenMethods[method] = true
		}
	}
	return nil
}

// ValidateOAuthIntegrations is shared by NAR decoding and source manifests.
func ValidateOAuthIntegrations(items []OAuthIntegration, permissions []string, launch string) error {
	if len(items) == 0 {
		return nil
	}
	if len(items) > 16 {
		return errors.New("oauthIntegrations exceeds 16 entries")
	}
	if launch == "nelvi.oauth2.connect" || launch == "nelvi.oauth2.request" {
		return errors.New("OAuth permissions cannot be the launch permission of an app with oauthIntegrations")
	}
	canConnect := false
	for _, permission := range permissions {
		canConnect = canConnect || permission == "nelvi.oauth2.connect"
	}
	if !canConnect {
		return errors.New("oauthIntegrations requires nelvi.oauth2.connect")
	}
	providers := map[string]bool{}
	for _, item := range items {
		if len(item.Provider) == 0 || len(item.Provider) > 48 || strings.Trim(item.Provider, "abcdefghijklmnopqrstuvwxyz0123456789_-") != "" || providers[item.Provider] {
			return fmt.Errorf("invalid or duplicate OAuth provider %q", item.Provider)
		}
		providers[item.Provider] = true
		if len(item.Scopes) == 0 || len(item.Scopes) > 32 {
			return fmt.Errorf("OAuth provider %s requires 1..32 scopes", item.Provider)
		}
		scopes := map[string]bool{}
		for _, scope := range item.Scopes {
			if len(scope) == 0 || len(scope) > 128 || scopes[scope] {
				return fmt.Errorf("invalid or duplicate scope for OAuth provider %s", item.Provider)
			}
			for _, ch := range scope {
				if ch < 0x21 || ch > 0x7e || ch == '"' || ch == 0x5c {
					return fmt.Errorf("invalid scope for OAuth provider %s", item.Provider)
				}
			}
			scopes[scope] = true
		}
		if spec := item.Registration; spec != nil {
			if len(spec.Name) == 0 || len(spec.Name) > 128 {
				return fmt.Errorf("OAuth provider %s registration requires a name of at most 128 characters", item.Provider)
			}
			// Reuse the canonical provider validator; the actual callback host is
			// supplied by the Core during the installation, never by the NAR.
			provider := oauthclient.Provider{ID: item.Provider, Name: spec.Name, Kind: "connection",
				AuthorizationEndpoint: spec.AuthorizationEndpoint, TokenEndpoint: spec.TokenEndpoint,
				RegistrationEndpoint: spec.RegistrationEndpoint, DiscoverRegistration: spec.DiscoverRegistration, Issuer: spec.Issuer, JWKSURI: spec.JWKSURI,
				AllowedOrigins: spec.AllowedOrigins, Scopes: item.Scopes,
				RedirectURI: "https://workspace.example/_nelvi/oauth/callback"}
			if spec.RegistrationEndpoint == "" && !spec.DiscoverRegistration {
				return fmt.Errorf("OAuth provider %s requires a registration endpoint or issuer discovery", item.Provider)
			}
			if spec.DiscoverRegistration && spec.Issuer == "" {
				return fmt.Errorf("OAuth provider %s issuer discovery requires a pinned issuer", item.Provider)
			}
			if err := oauthclient.ValidateProvider(provider); err != nil {
				return fmt.Errorf("OAuth provider %s registration: %w", item.Provider, err)
			}
			// Package-provided metadata must never target an IP, localhost or an
			// internal network name, even when a publisher installs a forged NAR.
			for _, raw := range append([]string{spec.AuthorizationEndpoint, spec.TokenEndpoint, spec.RegistrationEndpoint, spec.Issuer, spec.JWKSURI}, spec.AllowedOrigins...) {
				if raw == "" {
					continue
				}
				u, err := url.Parse(raw)
				if err != nil || u.Hostname() == "" {
					return fmt.Errorf("invalid OAuth registration hostname for %s", item.Provider)
				}
				host := strings.ToLower(u.Hostname())
				if net.ParseIP(host) != nil || !strings.Contains(host, ".") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".test") || strings.HasSuffix(host, ".invalid") {
					return fmt.Errorf("OAuth registration for %s requires public DNS hostnames", item.Provider)
				}
			}
		}
	}
	return nil
}

func validateApp(app AppSpec, resources map[string]Resource) error {
	if app.Type == AppTypeNativeLinux {
		if err := validateNativeApp(app, resources); err != nil {
			return err
		}
	} else if app.Type != "" || app.Native != nil || app.NativeInstall != nil {
		return errors.New("invalid app type or native declaration")
	}
	if err := validateServiceDependencies("app", app.ServiceDependencies); err != nil {
		return err
	}
	if len(app.Targets) > 2 {
		return errors.New("app.targets cannot declare more than two targets")
	}
	seenTargets := map[string]bool{}
	for _, target := range app.Targets {
		if (target != "workspace" && target != "compose") || seenTargets[target] {
			return fmt.Errorf("invalid or repeated app target %q", target)
		}
		seenTargets[target] = true
	}
	if app.LaunchPermission != "" && !ValidPermissionIdentifier(app.LaunchPermission) {
		return fmt.Errorf("invalid app launchPermission %q", app.LaunchPermission)
	}
	if len(app.Windows) == 0 {
		return errors.New("app.windows requires at least one window")
	}
	if app.PickFileOnLaunch && len(app.FileAssociations) == 0 {
		return errors.New("app.pickFileOnLaunch requires declared fileAssociations")
	}
	seen := map[string]bool{}
	initial := 0
	for _, window := range app.Windows {
		if !ValidIdentifier(window.ID) {
			return fmt.Errorf("invalid window id %q", window.ID)
		}
		if seen[window.ID] {
			return fmt.Errorf("duplicate window id %q", window.ID)
		}
		seen[window.ID] = true
		if strings.TrimSpace(window.Title) == "" {
			return fmt.Errorf("window %s title is required", window.ID)
		}
		if window.Controls != "" && window.Controls != "standard" && window.Controls != "close-only" {
			return fmt.Errorf("window %s controls must be standard or close-only", window.ID)
		}
		if app.Type == AppTypeNativeLinux {
			if window.UI != "" {
				return errors.New("native window cannot declare a UI resource")
			}
		} else {
			ui, ok := resources[window.UI]
			if !ok {
				return fmt.Errorf("window %s UI resource %q does not exist", window.ID, window.UI)
			}
			if ui.Type != ResourceTypeNexa {
				return fmt.Errorf("window %s UI resource must have type nexa", window.ID)
			}
			if len(ui.Content) == 0 || len(ui.Content) > MaxNexaProgramBytes {
				return fmt.Errorf("window %s Nexa program must be 1..%d bytes", window.ID, MaxNexaProgramBytes)
			}
			if !bytes.HasPrefix(ui.Content, nexaBinaryMagic) {
				return fmt.Errorf("window %s Nexa resource is not a compiled NXBF binary", window.ID)
			}
		}
		if window.Initial {
			initial++
		}
		if window.Width > 8192 || window.Height > 8192 || window.MinWidth > 8192 || window.MinHeight > 8192 {
			return fmt.Errorf("window %s dimensions exceed 8192", window.ID)
		}
	}
	if initial == 0 {
		return errors.New("app requires at least one initial window")
	}
	for i, association := range app.FileAssociations {
		if len(association.MIMETypes) == 0 && len(association.Extensions) == 0 {
			return fmt.Errorf("file association %d requires MIME types or extensions", i)
		}
		for _, value := range association.MIMETypes {
			value = strings.ToLower(strings.TrimSpace(value))
			if !strings.Contains(value, "/") || strings.ContainsAny(value, " 	\r\n") || strings.HasPrefix(value, "/") || strings.HasSuffix(value, "/") {
				return fmt.Errorf("file association %d has invalid MIME type %q", i, value)
			}
		}
		for _, value := range association.Extensions {
			value = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(value)), ".")
			if value == "" || strings.ContainsAny(value, "/\\ 	\r\n") {
				return fmt.Errorf("file association %d has invalid extension %q", i, value)
			}
		}
	}

	if err := validateWorkers(app.Workers, resources); err != nil {
		return err
	}
	return validateWorkerTriggers(app.Workers, app.Schedules, app.WorkerSubscriptions)
}

func validateWorkers(workers []WorkerDefinition, resources map[string]Resource) error {
	seen := map[string]bool{}
	for _, worker := range workers {
		if !ValidIdentifier(worker.ID) {
			return fmt.Errorf("invalid worker id %q", worker.ID)
		}
		if seen[worker.ID] {
			return fmt.Errorf("duplicate worker id %q", worker.ID)
		}
		seen[worker.ID] = true
		if worker.Runtime != "php" && worker.Runtime != "wasm" {
			return fmt.Errorf("worker %s has unsupported runtime %q", worker.ID, worker.Runtime)
		}
		resource, ok := resources[worker.Entry]
		if !ok {
			return fmt.Errorf("worker %s entry resource %q does not exist", worker.ID, worker.Entry)
		}
		if resource.Type != worker.Runtime {
			return fmt.Errorf("worker %s entry resource type %q does not match runtime %q", worker.ID, resource.Type, worker.Runtime)
		}
		if !worker.Idempotent {
			return fmt.Errorf("worker %s must be idempotent", worker.ID)
		}
		if worker.TimeoutMs > 24*60*60*1000 {
			return fmt.Errorf("worker %s timeout exceeds 24h", worker.ID)
		}
		if worker.Priority < -100 || worker.Priority > 100 {
			return fmt.Errorf("worker %s priority must be between -100 and 100", worker.ID)
		}
		if worker.Retry.MaxAttempts > 100 {
			return fmt.Errorf("worker %s retry.maxAttempts exceeds 100", worker.ID)
		}
		if worker.Retry.Strategy != "" && worker.Retry.Strategy != "fixed" && worker.Retry.Strategy != "exponential" {
			return fmt.Errorf("worker %s retry strategy must be fixed or exponential", worker.ID)
		}
	}
	return nil
}

func validateWorkerTriggers(workers []WorkerDefinition, schedules []WorkerSchedule, subscriptions []WorkerEventSubscription) error {
	known := map[string]bool{}
	for _, worker := range workers {
		known[worker.ID] = true
	}
	validScope := func(scope string) bool {
		return scope == "installation" || scope == "organization" || scope == "user"
	}
	seenSchedules := map[string]bool{}
	for _, schedule := range schedules {
		if !ValidIdentifier(schedule.ID) || seenSchedules[schedule.ID] {
			return fmt.Errorf("invalid or duplicate worker schedule id %q", schedule.ID)
		}
		seenSchedules[schedule.ID] = true
		if !known[schedule.WorkerID] {
			return fmt.Errorf("worker schedule %s references unknown worker %q", schedule.ID, schedule.WorkerID)
		}
		if !validScope(schedule.Scope) {
			return fmt.Errorf("worker schedule %s has invalid scope %q", schedule.ID, schedule.Scope)
		}
		if (schedule.EveryMs == 0) == (strings.TrimSpace(schedule.Cron) == "") {
			return fmt.Errorf("worker schedule %s requires exactly one of everyMs or cron", schedule.ID)
		}
		if schedule.EveryMs > 0 && schedule.EveryMs < 1000 {
			return fmt.Errorf("worker schedule %s everyMs must be at least 1000", schedule.ID)
		}
		if schedule.EveryMs > 30*24*60*60*1000 {
			return fmt.Errorf("worker schedule %s everyMs exceeds 30 days", schedule.ID)
		}
		if schedule.Cron != "" {
			if err := ValidateCron(schedule.Cron); err != nil {
				return fmt.Errorf("worker schedule %s: %w", schedule.ID, err)
			}
		}
	}
	seenSubscriptions := map[string]bool{}
	for _, sub := range subscriptions {
		if !ValidIdentifier(sub.Event) {
			return fmt.Errorf("worker subscription event %q is invalid", sub.Event)
		}
		if !known[sub.WorkerID] {
			return fmt.Errorf("worker subscription for %s references unknown worker %q", sub.Event, sub.WorkerID)
		}
		if !validScope(sub.Scope) {
			return fmt.Errorf("worker subscription for %s has invalid scope %q", sub.Event, sub.Scope)
		}
		key := sub.Event + "\x00" + sub.WorkerID + "\x00" + sub.Scope
		if seenSubscriptions[key] {
			return fmt.Errorf("duplicate worker subscription for %s -> %s", sub.Event, sub.WorkerID)
		}
		seenSubscriptions[key] = true
	}
	return nil
}

// SupportedContainerRuntime is the common NAR/Controller runtime allowlist.
// Never advertise a runtime that the container image builder cannot execute.
func SupportedContainerRuntime(runtime string) bool {
	switch runtime {
	case "go", "node", "python", "php", "binary", "system-image":
		return true
	default:
		return false
	}
}

func validateService(service ServiceSpec, serviceID string, resources map[string]Resource) error {
	execution := strings.TrimSpace(service.Execution)
	if execution == "" {
		execution = "callback"
	}
	if execution != "callback" && execution != "container" {
		return fmt.Errorf("service execution %q is unsupported", execution)
	}
	if err := validateServiceDependencies("service", service.ServiceDependencies); err != nil {
		return err
	}
	if execution != "container" && len(service.ServiceDependencies) > 0 {
		return errors.New("only container services may declare service API dependencies")
	}
	for _, dependency := range service.ServiceDependencies {
		if strings.TrimSpace(dependency.ServiceID) == strings.TrimSpace(serviceID) {
			return errors.New("a service cannot declare itself as a service API dependency")
		}
	}
	apiMethods := map[string]bool{}
	if len(service.APIMethods) > 512 {
		return errors.New("service apiMethods exceeds 512 entries")
	}
	for _, method := range service.APIMethods {
		if execution != "container" {
			return errors.New("only container services may expose the app-callable service API")
		}
		if !ValidIdentifier(method.ID) || apiMethods[method.ID] {
			return fmt.Errorf("invalid or duplicate service API method id %q", method.ID)
		}
		apiMethods[method.ID] = true
		if !ValidPermissionIdentifier(method.Permission) {
			return fmt.Errorf("service API method %s requires a valid permission", method.ID)
		}
	}
	if err := validateServiceConfiguration(service.Configuration); err != nil {
		return err
	}
	if err := validateServiceSecrets(service.Secrets); err != nil {
		return err
	}
	if execution != "container" && (len(service.Configuration) > 0 || len(service.Secrets) > 0) {
		return errors.New("service configuration and secret bindings are only supported for container execution")
	}
	if !ValidIdentifier(service.Runtime) {
		return fmt.Errorf("service runtime %q is invalid", service.Runtime)
	}
	if execution == "container" && !SupportedContainerRuntime(service.Runtime) {
		return fmt.Errorf("unsupported container runtime %q (supported: go, node, python, php, binary, system-image)", service.Runtime)
	}
	entry, ok := resources[service.Entry]
	if !ok {
		return fmt.Errorf("service entry resource %q does not exist", service.Entry)
	}
	if execution == "callback" {
		if service.Container != nil {
			return errors.New("callback services must not declare container metadata")
		}
		if service.Runtime != "php" && service.Runtime != "wasm" {
			return fmt.Errorf("callback service runtime %q is unsupported", service.Runtime)
		}
		if entry.Type != service.Runtime {
			return fmt.Errorf("service entry resource type %q does not match runtime %q", entry.Type, service.Runtime)
		}
	} else {
		if service.Container == nil {
			return errors.New("container services require container metadata")
		}
		if err := validateServiceContainer(*service.Container, service.Entry, resources, service.Runtime == "system-image"); err != nil {
			return err
		}
		if len(service.APIMethods) > 0 && service.Container.APIPort == 0 {
			return errors.New("container service API methods require container.apiPort")
		}
	}
	switch service.Scope {
	case "installation", "organization", "user":
	default:
		return fmt.Errorf("service scope %q is invalid", service.Scope)
	}
	switch service.Start {
	case "automatic", "manual":
	default:
		return fmt.Errorf("service start %q is invalid", service.Start)
	}
	switch service.Restart {
	case "never", "on-failure", "always":
	default:
		return fmt.Errorf("service restart %q is invalid", service.Restart)
	}
	if execution == "container" && (len(service.Timers) > 0 || len(service.Subscriptions) > 0) {
		return errors.New("container services cannot declare Core callback timers or subscriptions; use schedules and workerSubscriptions")
	}
	if execution == "container" && (service.Scope != "organization" || service.Start != "automatic" || service.Restart != "always") {
		return errors.New("container nservice must have organization scope, automatic start and always restart: every enabled organization owns a continuously running instance")
	}
	if service.MemoryMB > 4096 {
		return errors.New("service memoryMb exceeds 4096")
	}
	if service.CPUMillis != 0 && (service.CPUMillis < 100 || service.CPUMillis > 8000) {
		return errors.New("service cpuMillis must be between 100 and 8000")
	}
	if service.PIDsLimit != 0 && (service.PIDsLimit < 16 || service.PIDsLimit > 4096) {
		return errors.New("service pidsLimit must be between 16 and 4096")
	}
	if execution != "container" && (service.CPUMillis != 0 || service.PIDsLimit != 0) {
		return errors.New("service cpuMillis and pidsLimit are only supported for container execution")
	}
	if service.CallbackTimeoutMs > 300000 {
		return errors.New("service callbackTimeoutMs exceeds 300000")
	}
	timers := map[string]bool{}
	for _, timer := range service.Timers {
		if !ValidIdentifier(timer.ID) || timers[timer.ID] {
			return fmt.Errorf("invalid or duplicate service timer id %q", timer.ID)
		}
		timers[timer.ID] = true
		if timer.EveryMs < 1000 {
			return fmt.Errorf("service timer %s everyMs must be at least 1000", timer.ID)
		}
		if !handlerPattern.MatchString(timer.Handler) {
			return fmt.Errorf("service timer %s handler is invalid", timer.ID)
		}
	}
	subscriptions := map[string]bool{}
	for _, sub := range service.Subscriptions {
		key := sub.Event + "\x00" + sub.Handler
		if !ValidIdentifier(sub.Event) {
			return fmt.Errorf("service subscription event %q is invalid", sub.Event)
		}
		if !handlerPattern.MatchString(sub.Handler) {
			return fmt.Errorf("service subscription handler %q is invalid", sub.Handler)
		}
		if subscriptions[key] {
			return fmt.Errorf("duplicate service subscription for %s", sub.Event)
		}
		subscriptions[key] = true
	}
	if err := validateWorkers(service.Workers, resources); err != nil {
		return err
	}
	return validateWorkerTriggers(service.Workers, service.Schedules, service.WorkerSubscriptions)
}

func validateServiceConfiguration(fields []ServiceConfigField) error {
	if len(fields) > 128 {
		return errors.New("service configuration exceeds 128 fields")
	}
	seen := map[string]bool{}
	for _, field := range fields {
		key := strings.TrimSpace(field.Key)
		if key != field.Key || !ValidIdentifier(key) || seen[key] {
			return fmt.Errorf("service configuration key %q is invalid or duplicated", field.Key)
		}
		lowerKey := strings.ToLower(key)
		for _, sensitivePart := range []string{"secret", "password", "passwd", "passphrase", "token", "credential", "private-key", "private_key", "privatekey", "api-key", "api_key", "apikey", "access-key", "access_key", "accesskey", "client-secret", "client_secret", "clientsecret", "secret-key", "secret_key", "secretkey", "authorization"} {
			if strings.Contains(lowerKey, sensitivePart) {
				return fmt.Errorf("service configuration key %q looks sensitive; declare it under service.secrets instead", key)
			}
		}
		seen[key] = true
		switch field.Type {
		case "string", "integer", "number", "boolean":
		default:
			return fmt.Errorf("service configuration field %s has unsupported type %q", key, field.Type)
		}
		if len(field.Description) > 300 {
			return fmt.Errorf("service configuration field %s description exceeds 300 characters", key)
		}
		if field.MaxLength > 4096 || (field.MaxLength > 0 && field.Type != "string") {
			return fmt.Errorf("service configuration field %s maxLength is only valid for strings and must not exceed 4096", key)
		}
		if len(field.Enum) > 128 || (len(field.Enum) > 0 && field.Type != "string") {
			return fmt.Errorf("service configuration field %s enum is only supported for strings and is limited to 128 values", key)
		}
		seenOptions := map[string]bool{}
		for _, option := range field.Enum {
			if option == "" || len(option) > 256 || seenOptions[option] {
				return fmt.Errorf("service configuration field %s has an invalid or duplicate enum value", key)
			}
			seenOptions[option] = true
		}
		if field.Default != nil {
			if _, err := validateServiceConfigValue(field, field.Default); err != nil {
				return fmt.Errorf("service configuration field %s has invalid default: %w", key, err)
			}
		}
	}
	return nil
}

func validateServiceSecrets(values []ServiceSecret) error {
	if len(values) > 64 {
		return errors.New("service secrets exceeds 64 bindings")
	}
	seen := map[string]bool{}
	for _, item := range values {
		id := strings.TrimSpace(item.ID)
		if id != item.ID || !ValidIdentifier(id) || seen[id] {
			return fmt.Errorf("service secret id %q is invalid or duplicated", item.ID)
		}
		seen[id] = true
		if len(item.Description) > 300 {
			return fmt.Errorf("service secret %s description exceeds 300 characters", id)
		}
	}
	return nil
}

// ValidateServiceConfiguration validates and normalizes a complete config
// object. Defaults are applied, unknown keys are rejected, and required fields
// without defaults must be supplied.
func ValidateServiceConfiguration(fields []ServiceConfigField, values map[string]any) (map[string]any, error) {
	if values == nil {
		values = map[string]any{}
	}
	known := make(map[string]ServiceConfigField, len(fields))
	for _, field := range fields {
		known[field.Key] = field
	}
	for key := range values {
		if _, ok := known[key]; !ok {
			return nil, fmt.Errorf("unknown service configuration key %q", key)
		}
	}
	result := make(map[string]any, len(fields))
	for _, field := range fields {
		value, exists := values[field.Key]
		if !exists && field.Default != nil {
			value, exists = field.Default, true
		}
		if !exists {
			if field.Required {
				return nil, fmt.Errorf("required service configuration key %q is missing", field.Key)
			}
			continue
		}
		normalized, err := validateServiceConfigValue(field, value)
		if err != nil {
			return nil, fmt.Errorf("service configuration key %q: %w", field.Key, err)
		}
		result[field.Key] = normalized
	}
	return result, nil
}

func validateServiceConfigValue(field ServiceConfigField, value any) (any, error) {
	switch field.Type {
	case "string":
		text, ok := value.(string)
		if !ok {
			return nil, errors.New("must be a string")
		}
		limit := field.MaxLength
		if limit == 0 {
			limit = 4096
		}
		if uint64(len(text)) > limit {
			return nil, fmt.Errorf("must not exceed %d bytes", limit)
		}
		if len(field.Enum) > 0 {
			allowed := false
			for _, option := range field.Enum {
				if text == option {
					allowed = true
					break
				}
			}
			if !allowed {
				return nil, errors.New("value is not one of the declared options")
			}
		}
		return text, nil
	case "boolean":
		flag, ok := value.(bool)
		if !ok {
			return nil, errors.New("must be a boolean")
		}
		return flag, nil
	case "integer":
		var integer int64
		switch number := value.(type) {
		case int:
			integer = int64(number)
		case int64:
			integer = number
		case uint64:
			if number > uint64(^uint64(0)>>1) {
				return nil, errors.New("integer is out of range")
			}
			integer = int64(number)
		case float64:
			if math.IsNaN(number) || math.IsInf(number, 0) || math.Trunc(number) != number || number < -9223372036854775808.0 || number >= 9223372036854775808.0 {
				return nil, errors.New("must be a finite integer")
			}
			integer = int64(number)
		default:
			return nil, errors.New("must be an integer")
		}
		return integer, nil
	case "number":
		var number float64
		switch typed := value.(type) {
		case int:
			number = float64(typed)
		case int64:
			number = float64(typed)
		case uint64:
			number = float64(typed)
		case float64:
			number = typed
		default:
			return nil, errors.New("must be a number")
		}
		if math.IsNaN(number) || math.IsInf(number, 0) {
			return nil, errors.New("must be finite")
		}
		return number, nil
	default:
		return nil, fmt.Errorf("unsupported type %q", field.Type)
	}
}

func validateServiceContainer(container ServiceContainerSpec, entryID string, resources map[string]Resource, systemImage bool) error {
	if container.Protocol != "nelvi.service/1" {
		return fmt.Errorf("container service protocol must be %q", "nelvi.service/1")
	}
	if container.NetworkPolicy != "core-only" {
		return errors.New("container service networkPolicy must be core-only; external and peer networking are disabled")
	}
	if container.APIPort != 0 && (container.APIPort < 1024 || container.APIPort > 65535) {
		return errors.New("container service apiPort must be between 1024 and 65535")
	}
	if len(container.Files) == 0 && !systemImage {
		return errors.New("container service requires at least one embedded file")
	}
	if len(container.Files) > MaxResources {
		return fmt.Errorf("container service file count exceeds %d", MaxResources)
	}
	seenResources := map[string]bool{}
	seenPaths := map[string]bool{}
	entryIncluded := false
	for _, file := range container.Files {
		if !ValidIdentifier(file.Resource) {
			return fmt.Errorf("container service file resource %q is invalid", file.Resource)
		}
		if _, ok := resources[file.Resource]; !ok {
			return fmt.Errorf("container service file resource %q does not exist", file.Resource)
		}
		if seenResources[file.Resource] {
			return fmt.Errorf("container service resource %q is mapped more than once", file.Resource)
		}
		seenResources[file.Resource] = true
		if !validServiceContainerPath(file.Path) {
			return fmt.Errorf("container service path %q must be a safe relative path under /app", file.Path)
		}
		if seenPaths[file.Path] {
			return fmt.Errorf("container service path %q is duplicated", file.Path)
		}
		seenPaths[file.Path] = true
		if file.Resource == entryID {
			entryIncluded = true
		}
	}
	if !entryIncluded && !systemImage {
		return fmt.Errorf("container service entry %q must be included in container.files", entryID)
	}
	if systemImage && (len(container.Files) != 0 || len(container.Args) != 0) {
		return errors.New("system-image services may not embed files or override image entrypoints/arguments")
	}
	if len(container.Args) > 128 {
		return errors.New("container service args exceeds 128 entries")
	}
	for i, arg := range container.Args {
		if len(arg) > 4096 || strings.IndexByte(arg, 0) >= 0 {
			return fmt.Errorf("container service arg %d is invalid or too long", i)
		}
	}
	if container.Healthcheck == nil {
		return errors.New("container service requires a process healthcheck")
	}
	health := container.Healthcheck
	if (systemImage && health.Kind != "image") || (!systemImage && health.Kind != "process") {
		return fmt.Errorf("container service healthcheck kind %q is unsupported", health.Kind)
	}
	if health.IntervalMs < 1000 || health.IntervalMs > 300000 {
		return errors.New("container service healthcheck intervalMs must be between 1000 and 300000")
	}
	if health.TimeoutMs < 100 || health.TimeoutMs > 60000 {
		return errors.New("container service healthcheck timeoutMs must be between 100 and 60000")
	}
	if health.Retries < 1 || health.Retries > 10 {
		return errors.New("container service healthcheck retries must be between 1 and 10")
	}
	return nil
}

func validServiceContainerPath(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 512 || strings.HasPrefix(value, "/") || strings.ContainsAny(value, "\\:\x00") || !serviceContainerPathPattern.MatchString(value) {
		return false
	}
	for _, part := range strings.Split(value, "/") {
		if part == "" || part == "." || part == ".." || len(part) > 128 {
			return false
		}
	}
	return true
}

func validateAddon(addon AddonSpec, resources map[string]Resource) error {
	if addon.Runtime != "php" && addon.Runtime != "wasm" {
		return fmt.Errorf("addon runtime %q is unsupported", addon.Runtime)
	}
	entry, ok := resources[addon.Entry]
	if !ok {
		return fmt.Errorf("addon entry resource %q does not exist", addon.Entry)
	}
	if entry.Type != addon.Runtime {
		return fmt.Errorf("addon entry resource type %q does not match runtime %q", entry.Type, addon.Runtime)
	}
	if addon.Protocol == "" {
		return errors.New("addon protocol is required")
	}
	if addon.Protocol != "nelvi.naddon/1" {
		return fmt.Errorf("addon protocol %q is unsupported", addon.Protocol)
	}
	if addon.MemoryMB > 4096 {
		return errors.New("addon memoryMb exceeds 4096")
	}
	if addon.TimeoutMs > 300000 {
		return errors.New("addon timeoutMs exceeds 300000")
	}
	if len(addon.Commands) > 512 || len(addon.APIs) > 512 || len(addon.Subscriptions) > 512 {
		return errors.New("addon declarations exceed 512 entries per category")
	}
	validatePermission := func(permission string) error {
		if permission != "" && !ValidIdentifier(permission) {
			return fmt.Errorf("invalid addon permission %q", permission)
		}
		return nil
	}
	commandIDs := map[string]bool{}
	for _, command := range addon.Commands {
		if !ValidIdentifier(command.ID) || commandIDs[command.ID] {
			return fmt.Errorf("invalid or duplicate addon command id %q", command.ID)
		}
		commandIDs[command.ID] = true
		if !handlerPattern.MatchString(command.Handler) {
			return fmt.Errorf("addon command %s handler is invalid", command.ID)
		}
		if err := validatePermission(command.Permission); err != nil {
			return err
		}
	}
	apiIDs := map[string]bool{}
	for _, api := range addon.APIs {
		if !ValidIdentifier(api.ID) || apiIDs[api.ID] {
			return fmt.Errorf("invalid or duplicate addon api id %q", api.ID)
		}
		apiIDs[api.ID] = true
		if !handlerPattern.MatchString(api.Handler) {
			return fmt.Errorf("addon api %s handler is invalid", api.ID)
		}
		if err := validatePermission(api.Permission); err != nil {
			return err
		}
	}
	subscriptions := map[string]bool{}
	for _, sub := range addon.Subscriptions {
		if !ValidIdentifier(sub.Event) {
			return fmt.Errorf("addon subscription event %q is invalid", sub.Event)
		}
		if !handlerPattern.MatchString(sub.Handler) {
			return fmt.Errorf("addon subscription handler %q is invalid", sub.Handler)
		}
		key := sub.Event + "\x00" + sub.Handler
		if subscriptions[key] {
			return fmt.Errorf("duplicate addon subscription for %s", sub.Event)
		}
		subscriptions[key] = true
	}
	if err := validateWorkers(addon.Workers, resources); err != nil {
		return err
	}
	return validateWorkerTriggers(addon.Workers, addon.Schedules, addon.WorkerSubscriptions)
}

func validateBundle(bundle BundleSpec) error {
	if len(bundle.Components) > MaxComponents {
		return fmt.Errorf("component count exceeds %d", MaxComponents)
	}
	seen := map[string]bool{}
	componentsByID := make(map[string]*Document, len(bundle.Components))
	for _, component := range bundle.Components {
		if component.Kind != "app" && component.Kind != "service" && component.Kind != "addon" {
			return fmt.Errorf("embedded component %s has invalid kind %q", component.ID, component.Kind)
		}
		if !ValidIdentifier(component.ID) {
			return fmt.Errorf("embedded component has invalid id %q", component.ID)
		}
		if seen[component.ID] {
			return fmt.Errorf("duplicate embedded component id %q", component.ID)
		}
		seen[component.ID] = true
		if len(component.SHA256) != sha256.Size {
			return fmt.Errorf("embedded component %s sha256 must contain %d bytes", component.ID, sha256.Size)
		}
		sum := sha256.Sum256(component.Artifact)
		if !equalBytes(sum[:], component.SHA256) {
			return fmt.Errorf("embedded component %s sha256 mismatch", component.ID)
		}
		expected := map[string]string{"app": FormatApp, "service": FormatService, "addon": FormatAddon}[component.Kind]
		value, err := DecodeCanonical(component.Artifact)
		if err != nil {
			return fmt.Errorf("embedded component %s: %w", component.ID, err)
		}
		root, ok := value.(map[string]any)
		if !ok {
			return fmt.Errorf("embedded component %s root must be a CBOR map", component.ID)
		}
		format, ok := root["format"].(string)
		if !ok || format != expected {
			return fmt.Errorf("embedded component %s kind %s requires format %s", component.ID, component.Kind, expected)
		}
		nested, err := documentFromMap(root)
		if err != nil {
			return fmt.Errorf("embedded component %s: %w", component.ID, err)
		}
		if err := nested.Validate(); err != nil {
			return fmt.Errorf("embedded component %s: %w", component.ID, err)
		}
		if nested.Signature != nil {
			if err := Verify(nested); err != nil {
				return fmt.Errorf("embedded component %s: %w", component.ID, err)
			}
		}
		if nested.ID != component.ID {
			return fmt.Errorf("embedded component id %s does not match artifact id %s", component.ID, nested.ID)
		}
		componentsByID[nested.ID] = nested
	}
	// Dependencies can point to separately installed services, but when a
	// service is included in this bundle the bundle itself must be internally
	// consistent before any component is installed.
	for _, component := range componentsByID {
		var dependencies []ServiceDependency
		ownerKind := "component"
		if component.App != nil {
			dependencies = component.App.ServiceDependencies
			ownerKind = "app"
		} else if component.Service != nil {
			dependencies = component.Service.ServiceDependencies
			ownerKind = "service"
		}
		for _, dependency := range dependencies {
			if dependency.ServiceID == component.ID {
				return fmt.Errorf("%s %s cannot depend on its own service API", ownerKind, component.ID)
			}
			dependent, included := componentsByID[dependency.ServiceID]
			if !included {
				continue
			}
			if dependent.Format != FormatService || dependent.Service == nil {
				return fmt.Errorf("%s %s service dependency %s collides with a non-service bundle component", ownerKind, component.ID, dependency.ServiceID)
			}
			if dependency.Version != "" && dependency.Version != dependent.Version {
				return fmt.Errorf("%s %s service dependency %s requires version %s but bundle contains %s", ownerKind, component.ID, dependency.ServiceID, dependency.Version, dependent.Version)
			}
			callerPermissions := map[string]bool{}
			for _, permission := range component.Permissions {
				callerPermissions[permission] = true
			}
			targetPermissions := map[string]bool{}
			for _, permission := range dependent.Permissions {
				targetPermissions[permission] = true
			}
			for _, methodID := range dependency.Methods {
				var apiMethod *ServiceAPIMethod
				for i := range dependent.Service.APIMethods {
					if dependent.Service.APIMethods[i].ID == methodID {
						apiMethod = &dependent.Service.APIMethods[i]
						break
					}
				}
				if apiMethod == nil {
					return fmt.Errorf("%s %s requires service method %s.%s which is not exposed by the bundled service", ownerKind, component.ID, dependency.ServiceID, methodID)
				}
				if !callerPermissions[apiMethod.Permission] || !targetPermissions[apiMethod.Permission] {
					return fmt.Errorf("%s %s and service %s must both declare permission %s for method %s", ownerKind, component.ID, dependency.ServiceID, apiMethod.Permission, methodID)
				}
			}
		}
	}
	return nil
}

func validateSignature(signature Signature) error {
	if signature.Algorithm != "ed25519" {
		return fmt.Errorf("signature algorithm %q is unsupported", signature.Algorithm)
	}
	if len(signature.PublicKey) != 32 {
		return errors.New("ed25519 publicKey must contain 32 bytes")
	}
	if len(signature.Value) != 64 {
		return errors.New("ed25519 signature must contain 64 bytes")
	}
	if signature.KeyID != "" && !ValidIdentifier(signature.KeyID) {
		return errors.New("signature keyId is invalid")
	}
	return nil
}

func SortResources(resources []Resource) {
	sort.Slice(resources, func(i, j int) bool { return resources[i].ID < resources[j].ID })
}

func equalBytes(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	var diff byte
	for i := range a {
		diff |= a[i] ^ b[i]
	}
	return diff == 0
}
