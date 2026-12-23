package server

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"nelvi/internal/authz"
	"nelvi/internal/nar"
	"nelvi/internal/protocol"
	"nelvi/internal/store"
	"nelvi/internal/systemapps"
)

// Shared authorization for the shell-only WebSocket NAR resources.
// Keep organization, audience and launch checks in one place.
func (s *Server) appResourceAuthorizedForUser(ctx context.Context, user store.PublicUser, appID string) (bool, error) {
	if !s.workspaceAppAllowed(ctx, appID) {
		return false, nil
	}
	authority, err := s.actorAuthority(ctx, user)
	if err != nil {
		return false, err
	}
	return s.appResourceAuthorizedForAuthority(authority, appID), nil
}

func (s *Server) appResourceAuthorizedForAuthority(authority store.AuthorizationSnapshot, appID string) bool {
	if !authority.Found || authority.User.Kind == store.PrincipalComposeVisitor {
		return false
	}
	app, ok := s.appAuthorization(appID)
	if !ok || !appAllowsTarget(app.Targets, "workspace") {
		return false
	}
	bundleID := ""
	if app.SourceKind == "nar" {
		bundleID = app.BundleID
		if bundleID == "" {
			return false
		}
	}
	return (bundleID == "" || authority.VisibleBundles[bundleID]) && authz.DecideSnapshot(authority, app.LaunchPermission).Allowed
}

// A single allowlist determines which NAR resources may reach a browser.
// Everything else in a package, such as PHP or WASM code, stays private.
func narBrowserResourceAllowed(doc *nar.Document, resource nar.Resource) bool {
	if doc == nil || doc.App == nil {
		return false
	}
	switch resource.Type {
	case nar.ResourceTypeNexa, "svg", "image", "font", "locale":
		return true
	}
	return false
}

func normalizeAppLocale(value string) string {
	value = strings.TrimSpace(strings.ReplaceAll(value, "_", "-"))
	if value == "" {
		return ""
	}
	parts := strings.Split(value, "-")
	for i, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			return ""
		}
		switch {
		case i == 0:
			parts[i] = strings.ToLower(part)
		case len(part) == 2 || len(part) == 3:
			parts[i] = strings.ToUpper(part)
		default:
			parts[i] = part
		}
	}
	return strings.Join(parts, "-")
}

func narLocaleInfo(doc *nar.Document) (map[string]string, string) {
	resources := map[string]string{}
	defaultLocale := ""
	firstLocale := ""
	if doc == nil {
		return resources, defaultLocale
	}
	for _, resource := range doc.Resources {
		if resource.Type == "localemeta" && resource.ID == "locale.meta" {
			var meta struct {
				DefaultLocale string `json:"defaultLocale"`
			}
			if json.Unmarshal(resource.Content, &meta) == nil {
				defaultLocale = normalizeAppLocale(meta.DefaultLocale)
			}
			continue
		}
		if resource.Type != "locale" || !strings.HasPrefix(resource.ID, "locale.") {
			continue
		}
		suffix := strings.TrimPrefix(resource.ID, "locale.")
		locale := normalizeAppLocale(suffix)
		if locale != "" {
			resources[locale] = resource.ID
			if firstLocale == "" {
				firstLocale = locale
			}
		}
	}
	if defaultLocale == "" || resources[defaultLocale] == "" {
		if _, ok := resources["en-US"]; ok {
			defaultLocale = "en-US"
		} else if _, ok := resources["de-DE"]; ok {
			defaultLocale = "de-DE"
		} else {
			defaultLocale = firstLocale
		}
	}
	return resources, defaultLocale
}

func narTranslations(doc *nar.Document, resources map[string]string, requested, fallback string) map[string]string {
	if doc == nil || len(resources) == 0 {
		return nil
	}
	keys := make([]string, 0, len(resources))
	for locale := range resources {
		keys = append(keys, locale)
	}
	sort.Strings(keys)
	candidates := []string{normalizeAppLocale(requested), normalizeAppLocale(fallback), "en-US", "de-DE"}
	seen := map[string]bool{}
	selectResource := func(locale string) string {
		locale = normalizeAppLocale(locale)
		if locale == "" {
			return ""
		}
		if id := resources[locale]; id != "" {
			return id
		}
		language := strings.Split(strings.ToLower(locale), "-")[0]
		for _, candidate := range keys {
			if strings.Split(strings.ToLower(candidate), "-")[0] == language {
				return resources[candidate]
			}
		}
		return ""
	}
	for _, locale := range candidates {
		if locale == "" || seen[locale] {
			continue
		}
		seen[locale] = true
		resourceID := selectResource(locale)
		if resourceID == "" {
			continue
		}
		resource, ok := doc.Resource(resourceID)
		if !ok {
			continue
		}
		values := map[string]string{}
		if json.Unmarshal(resource.Content, &values) == nil {
			return values
		}
	}
	// Third-party packages may intentionally ship exactly one language that is
	// unrelated to Nelvi's platform UI locales. Use it rather than dropping all
	// translations or pretending that it is English/German.
	for _, locale := range keys {
		resource, ok := doc.Resource(resources[locale])
		if !ok {
			continue
		}
		values := map[string]string{}
		if json.Unmarshal(resource.Content, &values) == nil {
			return values
		}
	}
	return nil
}

func translated(values map[string]string, key, fallback string) string {
	if value := strings.TrimSpace(values[key]); value != "" {
		return value
	}
	return fallback
}

func translatedKeywords(values map[string]string, key string) []string {
	raw := strings.TrimSpace(values[key])
	if raw == "" {
		return nil
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool { return r == '|' || r == ';' || r == '\n' || r == '\r' })
	out := make([]string, 0, len(parts))
	seen := map[string]bool{}
	for _, part := range parts {
		value := strings.TrimSpace(part)
		key := strings.ToLower(value)
		if value == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, value)
	}
	return out
}

// A bundle must be assigned to the active organization, and its optional
// audience must include the caller. Technical administrators can administer
// restricted apps, but they still need the organizational installation.
func (s *Server) organizationAppVisible(ctx context.Context, user store.PublicUser, bundleID string) (bool, error) {
	if user.OrganizationID == "" || bundleID == "" {
		return false, nil
	}
	snapshot, err := s.store.AuthorizationSnapshot(ctx, user.ID, user.OrganizationID, bundleID)
	return snapshot.Found && snapshot.BundleVisible, err
}

func (s *Server) appCatalog(ctx context.Context, user store.PublicUser, browserLocales ...string) (map[string]any, error) {
	authority, err := s.store.AuthorizationSnapshot(ctx, user.ID, user.OrganizationID, "")
	if err != nil {
		return nil, err
	}
	if !authority.Found {
		return nil, fmt.Errorf("invalid app catalog identity")
	}
	user = authority.User
	browserLocale := ""
	if len(browserLocales) > 0 {
		browserLocale = browserLocales[0]
	}
	resolvedLocale, readErr := s.resolveLocale(ctx, user, browserLocale)
	if readErr != nil {
		return nil, readErr
	}
	snapshot := s.currentRegistry().Snapshot()
	items := []map[string]any{}
	capabilities := func(permissions []string) ([]string, []string) {
		declared := map[string]struct{}{}
		for _, permission := range permissions {
			declared[permission] = struct{}{}
		}
		entityTypes := make([]string, 0)
		for _, entity := range snapshot.Entities {
			permission := strings.TrimSpace(entity.Definition.Permissions.Read)
			if permission == "" {
				continue
			}
			if _, ok := declared[permission]; ok && authz.DecideSnapshot(authority, permission).Allowed {
				entityTypes = append(entityTypes, entity.Definition.ID)
			}
		}
		events := make([]string, 0)
		for _, event := range snapshot.Events {
			permission := strings.TrimSpace(event.Definition.Permission)
			if permission == "" {
				continue
			}
			if _, ok := declared[permission]; ok && authz.DecideSnapshot(authority, permission).Allowed {
				events = append(events, event.Definition.ID)
			}
		}
		sort.Strings(entityTypes)
		sort.Strings(events)
		return entityTypes, events
	}
	narApps, err := s.narStore.AppComponents(true)
	if err != nil {
		return nil, fmt.Errorf("read installed NAR app catalog: %w", err)
	}
	for _, resolved := range narApps {
		if !resolved.Managed && !authority.VisibleBundles[resolved.BundleID] {
			continue
		}
		doc := resolved.Document
		if doc != nil && doc.App != nil && doc.App.Type == nar.AppTypeNativeLinux {
			allowed, err := s.installedNativeAuthorized(ctx, user, resolved)
			if err != nil {
				return nil, err
			}
			if !allowed {
				continue
			}
		}
		if doc == nil || doc.App == nil || !s.workspaceAppAllowed(ctx, doc.ID) || !appAllowsTarget(doc.App.Targets, "workspace") {
			continue
		}
		if permission := strings.TrimSpace(doc.App.LaunchPermission); permission != "" && !authz.DecideSnapshot(authority, permission).Allowed {
			continue
		}
		localeResources, defaultLocale := narLocaleInfo(doc)
		translations := narTranslations(doc, localeResources, resolvedLocale, defaultLocale)
		windows := make([]map[string]any, 0, len(doc.App.Windows))
		for _, window := range doc.App.Windows {
			entry := map[string]any{
				"id": window.ID, "title": translated(translations, "window."+window.ID+".title", window.Title), "uiResource": window.UI,
				"initial": window.Initial, "singleton": window.Singleton,
			}
			if window.Width != 0 {
				entry["width"] = window.Width
			}
			if window.Height != 0 {
				entry["height"] = window.Height
			}
			if window.MinWidth != 0 {
				entry["minWidth"] = window.MinWidth
			}
			if window.MinHeight != 0 {
				entry["minHeight"] = window.MinHeight
			}
			if window.Resizable != nil {
				entry["resizable"] = *window.Resizable
			}
			if window.AllowMaximize != nil {
				entry["allowMaximize"] = *window.AllowMaximize
			}
			if window.Controls != "" {
				entry["controls"] = window.Controls
			}
			if window.ResizeWidth != nil {
				entry["resizeWidth"] = *window.ResizeWidth
			}
			if window.ResizeHeight != nil {
				entry["resizeHeight"] = *window.ResizeHeight
			}
			if window.Fixed != nil {
				entry["fixed"] = *window.Fixed
			}
			windows = append(windows, entry)
		}
		icon := "app"
		systemApp := false
		if resolved.Managed {
			if definition, ok := systemapps.Lookup(doc.ID); ok {
				icon = definition.Icon
				systemApp = true
			}
		}
		definition := map[string]any{
			"id": doc.ID, "name": translated(translations, "app.name", doc.Metadata.Name), "description": translated(translations, "app.description", doc.Metadata.Description),
			"keywords": translatedKeywords(translations, "app.keywords"),
			"icon":     icon, "system": systemApp, "permissions": doc.Permissions, "launchPermission": doc.App.LaunchPermission, "singleInstance": doc.App.SingleInstance,
			"windows": windows,
		}
		if doc.App.Type == nar.AppTypeNativeLinux {
			definition["type"] = nar.AppTypeNativeLinux
		}
		if doc.App.PickFileOnLaunch {
			definition["pickFileOnLaunch"] = true
		}
		if len(doc.App.FileAssociations) > 0 {
			associations := make([]map[string]any, 0, len(doc.App.FileAssociations))
			for _, association := range doc.App.FileAssociations {
				entry := map[string]any{}
				if len(association.MIMETypes) > 0 {
					entry["mimeTypes"] = append([]string(nil), association.MIMETypes...)
				}
				if len(association.Extensions) > 0 {
					entry["extensions"] = append([]string(nil), association.Extensions...)
				}
				associations = append(associations, entry)
			}
			definition["fileAssociations"] = associations
		}
		if len(doc.App.ServiceDependencies) > 0 {
			dependencies := make([]map[string]any, 0, len(doc.App.ServiceDependencies))
			for _, dependency := range doc.App.ServiceDependencies {
				dependencies = append(dependencies, map[string]any{
					"serviceId": dependency.ServiceID,
					"version":   dependency.Version,
					"methods":   append([]string(nil), dependency.Methods...),
				})
			}
			definition["serviceDependencies"] = dependencies
		}
		if len(localeResources) > 0 {
			definition["localeResources"] = localeResources
			definition["defaultLocale"] = defaultLocale
		}
		entityTypes, events := capabilities(doc.Permissions)
		items = append(items, map[string]any{
			"app": map[string]any{
				"definition": definition,
				"source":     map[string]any{"kind": "nar", "id": resolved.BundleID, "version": resolved.BundleVersion},
			},
			"entityTypes": entityTypes, "events": events,
		})
	}
	sort.SliceStable(items, func(i, j int) bool {
		name := func(item map[string]any) string {
			app, _ := item["app"].(map[string]any)
			definition, _ := app["definition"].(map[string]any)
			if value, _ := definition["name"].(string); value != "" {
				return value
			}
			return ""
		}
		return name(items[i]) < name(items[j])
	})
	return map[string]any{"generation": snapshot.Generation, "apps": items}, nil
}

// appAllowsTarget never upgrades privileges: an undeclared target retains
// historical behavior for already installed packages, not for new packages.
func appAllowsTarget(targets []string, target string) bool {
	if len(targets) == 0 {
		return true
	} // signed legacy NAR compatibility
	for _, declared := range targets {
		if declared == target {
			return true
		}
	}
	return false
}

type appAuthorizationInfo struct {
	OAuthIntegrations []oauthAppIntegration
	Targets           []string
	Permissions       []string
	LaunchPermission  string
	GuestAccess       bool
	SourceKind        string
	BundleID          string
}

func (s *Server) appAuthorization(appID string) (appAuthorizationInfo, bool) {
	resolved, err := s.narStore.AppComponent(strings.TrimSpace(appID), true)
	if err != nil || resolved.Document == nil || resolved.Document.App == nil {
		return appAuthorizationInfo{}, false
	}
	sourceKind := "nar"
	if resolved.Managed {
		sourceKind = "nar-system"
	}
	integrations := make([]oauthAppIntegration, 0, len(resolved.Document.App.OAuthIntegrations))
	for _, item := range resolved.Document.App.OAuthIntegrations {
		integrations = append(integrations, oauthAppIntegration{OAuthIntegration: item, InstalledAt: resolved.InstalledAt})
	}
	return appAuthorizationInfo{OAuthIntegrations: integrations, Permissions: append([]string(nil), resolved.Document.Permissions...), LaunchPermission: resolved.Document.App.LaunchPermission, GuestAccess: resolved.Document.App.GuestAccess, Targets: append([]string(nil), resolved.Document.App.Targets...), SourceKind: sourceKind, BundleID: resolved.BundleID}, true
}

func (s *Server) authorizeAppContext(ctx context.Context, request protocol.Request, user store.PublicUser) *protocol.Response {
	if request.Context == nil || strings.TrimSpace(request.Context.AppID) == "" {
		return nil
	}
	appID := strings.TrimSpace(request.Context.AppID)
	if !s.workspaceAppAllowed(ctx, appID) {
		response := consumerWorkspaceDenied(request.ID)
		return &response
	}
	reg := s.currentRegistry()
	app, ok := s.appAuthorization(appID)
	if !ok {
		response := protocol.FailWith(request.ID, protocol.Error{Code: "APP_NOT_FOUND", Message: "Die aufrufende Nelvi-App ist nicht registriert oder das NAR-Bundle ist deaktiviert.", Category: "permission", Retryable: false})
		return &response
	}
	world := "workspace"
	if request.Context.ComposeGrant != "" {
		world = "compose"
	}
	if appID == "nelvi.users" && strings.HasPrefix(request.Method, "organizations.") {
		method := request.Method
		allowed := method == "organizations.me" || method == "organizations.assignments.list" || method == "organizations.permissions.list" || strings.HasPrefix(method, "organizations.groups.") || strings.HasPrefix(method, "organizations.users.")
		if !allowed {
			response := protocol.FailWith(request.ID, protocol.Error{Code: "APP_ORGANIZATION_DENIED", Message: "Die Benutzerverwaltung ist auf die aktive Organisation beschränkt.", Category: "permission", Retryable: false})
			return &response
		}
		var params struct {
			OrganizationID string `json:"organizationId"`
		}
		if len(request.Params) > 0 {
			if err := json.Unmarshal(request.Params, &params); err != nil {
				response := invalidParams(request.ID, err)
				return &response
			}
		}
		if params.OrganizationID != "" && params.OrganizationID != user.OrganizationID {
			response := protocol.FailWith(request.ID, protocol.Error{Code: "APP_ORGANIZATION_DENIED", Message: "Die App darf nur die aktive Organisation verwalten.", Category: "permission", Retryable: false})
			return &response
		}
	}
	if !appAllowsTarget(app.Targets, world) {
		response := protocol.FailWith(request.ID, protocol.Error{Code: "APP_TARGET_DENIED", Message: "App nicht für diese Nelvi-Laufzeit freigegeben.", Category: "permission", Retryable: false})
		return &response
	}
	if user.Kind == store.PrincipalComposeVisitor {
		// Visitors cannot enter the Workspace app audience or IAM path.
		var orgCondition4 bool
		var orgReadErr4 error
		orgCondition4 = request.Context.ComposeGrant != "visitor-scoped" || !app.GuestAccess || app.LaunchPermission != ""
		if !orgCondition4 {
			orgCondition4, orgReadErr4 = s.store.OrganizationBundleAllowed(ctx, user.OrganizationID, app.BundleID)
			if orgReadErr4 != nil {
				response := stateFailure(request.ID, orgReadErr4)
				return &response
			}
			orgCondition4 = !orgCondition4
		}
		if orgCondition4 {
			denied := composeGrantDenied(request.ID)
			return &denied
		}
	} else {
		bundleID := ""
		if app.SourceKind == "nar" {
			bundleID = app.BundleID
		}
		decision, visible, err := s.authz.DecideBundle(ctx, user, app.LaunchPermission, bundleID)
		if err != nil {
			response := stateFailure(request.ID, err)
			return &response
		}
		if !visible || (app.SourceKind == "nar" && bundleID == "") {
			response := protocol.FailWith(request.ID, protocol.Error{Code: "APP_ORGANIZATION_DENIED", Message: "Die aufrufende Nelvi-App ist der aktiven Organisation nicht zugeordnet.", Category: "permission", Details: map[string]any{"appId": appID, "bundleId": app.BundleID, "organizationId": user.OrganizationID}})
			return &response
		}
		if !decision.Allowed {
			response := protocol.FailWith(request.ID, protocol.Error{Code: "APP_LAUNCH_DENIED", Message: "Der Benutzer darf diese Nelvi-App nicht starten.", Category: "permission", Details: map[string]any{"appId": appID, "permission": app.LaunchPermission}})
			return &response
		}
	}
	declared := map[string]struct{}{}
	for _, permission := range app.Permissions {
		declared[permission] = struct{}{}
	}
	require := func(permission string) *protocol.Response {
		permission = strings.TrimSpace(permission)
		if permission == "" {
			return nil
		}
		if _, ok := declared[permission]; ok {
			return nil
		}
		response := protocol.FailWith(request.ID, protocol.Error{Code: "APP_PERMISSION_NOT_DECLARED", Message: fmt.Sprintf("App %s hat Permission %s nicht deklariert.", appID, permission), Category: "permission", Retryable: false, Details: map[string]any{"appId": appID, "permission": permission}})
		return &response
	}
	requireAll := func(permissions ...string) *protocol.Response {
		for _, permission := range permissions {
			if denied := require(permission); denied != nil {
				return denied
			}
		}
		return nil
	}
	if definition, ok := coreMethod(request.Method); ok && !definition.Dynamic {
		if denied := requireAll(definition.Permissions...); denied != nil {
			return denied
		}
		return nil
	}

	switch request.Method {
	case "apps.services.prepare":
		if user.Kind == store.PrincipalComposeVisitor || request.Context.ComposeGrant != "" {
			response := protocol.FailWith(request.ID, protocol.Error{Code: "APP_SERVICE_GUEST_DENIED", Message: "Öffentliche Gast-Apps dürfen keine nservice-Container starten.", Category: "permission", Retryable: false})
			return &response
		}
		var input appServicePrepareInput
		if err := json.Unmarshal(request.Params, &input); err != nil {
			response := invalidParams(request.ID, err)
			return &response
		}
		if strings.TrimSpace(input.AppID) != appID {
			response := protocol.FailWith(request.ID, protocol.Error{Code: "APP_SERVICE_PREPARE_DENIED", Message: "Eine App darf nur ihre eigenen Service-Abhängigkeiten vorbereiten.", Category: "permission", Retryable: false})
			return &response
		}
		return nil
	case "apps.services.invoke":
		if user.Kind == store.PrincipalComposeVisitor || request.Context.ComposeGrant != "" {
			response := protocol.FailWith(request.ID, protocol.Error{Code: "APP_SERVICE_GUEST_DENIED", Message: "Öffentliche Gast-Apps dürfen keine nservice-Container aufrufen.", Category: "permission", Retryable: false})
			return &response
		}
		var input struct {
			ServiceID string         `json:"serviceId"`
			Method    string         `json:"method"`
			Params    map[string]any `json:"params"`
		}
		if err := json.Unmarshal(request.Params, &input); err != nil {
			response := invalidParams(request.ID, err)
			return &response
		}
		_, _, apiMethod, err := s.resolveDeclaredServiceAPIMethod(appID, strings.TrimSpace(input.ServiceID), strings.TrimSpace(input.Method))
		if err != nil {
			response := protocol.FailWith(request.ID, protocol.Error{Code: "APP_SERVICE_DEPENDENCY_DENIED", Message: "Die App hat diese Service-API nicht als Abhängigkeit deklariert oder der Dienst stellt sie nicht bereit.", Category: "permission", Retryable: false})
			return &response
		}
		return require(apiMethod.Permission)
	case "nar.addons.command.execute", "nar.addons.api.call":
		var input struct {
			AddonID string `json:"addonId"`
			ID      string `json:"id"`
		}
		if err := json.Unmarshal(request.Params, &input); err != nil {
			response := invalidParams(request.ID, err)
			return &response
		}
		kind := "command"
		if request.Method == "nar.addons.api.call" {
			kind = "api"
		}
		resolved, _, permission, err := s.narAddons.ResolveOperation(strings.TrimSpace(input.AddonID), kind, strings.TrimSpace(input.ID))
		if err != nil {
			response := notFound(request.ID, "NAR_ADDON_OPERATION_NOT_FOUND", "NAR-Addon-Operation wurde nicht gefunden.")
			return &response
		}
		var orgCondition6 bool
		var orgReadErr6 error
		orgCondition6 = user.OrganizationID != ""
		if orgCondition6 {
			orgCondition6, orgReadErr6 = s.store.OrganizationBundleAllowed(ctx, user.OrganizationID, resolved.BundleID)
			if orgReadErr6 != nil {
				response := stateFailure(request.ID, orgReadErr6)
				return &response
			}
			orgCondition6 = !orgCondition6
		}
		if orgCondition6 {
			response := protocol.FailWith(request.ID, protocol.Error{Code: "NAR_ADDON_ORGANIZATION_DENIED", Message: "Das NAR-Addon ist der aktiven Organisation nicht zugeordnet.", Category: "permission", Retryable: false})
			return &response
		}
		return require(permission)
	case "nar.workers.start":
		var input struct {
			ComponentID string `json:"componentId"`
			WorkerID    string `json:"workerId"`
		}
		if err := json.Unmarshal(request.Params, &input); err != nil {
			response := invalidParams(request.ID, err)
			return &response
		}
		componentID := strings.TrimSpace(input.ComponentID)
		if componentID == "" {
			componentID = appID
		}
		if componentID != appID {
			response := protocol.FailWith(request.ID, protocol.Error{Code: "APP_WORKER_COMPONENT_DENIED", Message: "Eine App darf nur eigene NAR-Worker starten.", Category: "permission", Retryable: false})
			return &response
		}
		resolved, err := s.narStore.AppComponent(appID, true)
		if err != nil || resolved.Document == nil || resolved.Document.App == nil {
			response := notFound(request.ID, "NAR_APP_NOT_FOUND", "NAR-App wurde nicht gefunden oder ist deaktiviert.")
			return &response
		}
		if _, ok := findComponentWorker(resolved.Document, strings.TrimSpace(input.WorkerID)); !ok {
			response := notFound(request.ID, "NAR_WORKER_NOT_FOUND", "NAR-Worker wurde nicht gefunden.")
			return &response
		}
		return nil
	case "settings.get", "settings.update":
		var input struct {
			Scope   string `json:"scope"`
			OwnerID string `json:"ownerId"`
		}
		_ = json.Unmarshal(request.Params, &input)
		scope := strings.ToLower(strings.TrimSpace(input.Scope))
		if scope == "" || (scope == store.SettingScopeUser && (strings.TrimSpace(input.OwnerID) == "" || strings.TrimSpace(input.OwnerID) == user.ID)) || (scope == store.SettingScopeApp && (strings.TrimSpace(input.OwnerID) == "" || strings.TrimSpace(input.OwnerID) == appID)) {
			if request.Method == "settings.get" {
				return require("nelvi.settings.read")
			}
			return require("nelvi.settings.write")
		}
		return require("nelvi.settings.manage")
	case "entities.get", "entities.query", "entities.create", "entities.update", "entities.delete":
		var input map[string]any
		if err := json.Unmarshal(request.Params, &input); err != nil {
			response := invalidParams(request.ID, err)
			return &response
		}
		entityType, _ := input["type"].(string)
		entity, ok := reg.Entity(strings.TrimSpace(entityType))
		if !ok {
			response := notFound(request.ID, "ENTITY_TYPE_NOT_FOUND", "Entity-Typ wurde nicht registriert")
			return &response
		}
		permission := entity.Definition.Permissions.Read
		switch request.Method {
		case "entities.create":
			permission = entity.Definition.Permissions.Create
		case "entities.update":
			permission = entity.Definition.Permissions.Update
		case "entities.delete":
			permission = entity.Definition.Permissions.Delete
		}
		return require(permission)
	case "network.request":
		if app.SourceKind == "nar" {
			response := protocol.FailWith(request.ID, protocol.Error{Code: "NETWORK_POLICY_DENIED", Message: "NAR v1 benötigt eine explizite Backend-Network-Policy; direkte Browser-Netzwerkzugriffe sind nicht erlaubt.", Category: "permission", Retryable: false, Details: map[string]any{"appId": appID, "bundleId": app.BundleID}})
			return &response
		}
		policy, ok := reg.NetworkPolicy(app.BundleID)
		if !ok {
			response := protocol.FailWith(request.ID, protocol.Error{Code: "NETWORK_POLICY_DENIED", Message: "Das Bundle der App hat keine Network-Policy deklariert.", Category: "permission", Retryable: false, Details: map[string]any{"appId": appID, "bundleId": app.BundleID}})
			return &response
		}
		return require(policy.Definition.Permission)
	case "jobs.get", "jobs.cancel":
		// Ownership and appId isolation are enforced by dispatchWorkers.
		return nil
	case "files.quota", "files.status", "files.roots", "files.list", "files.shared.children", "files.archive.list", "files.stat", "files.folder.create", "files.upload.create", "files.download.create", "files.delete", "files.move", "files.copy", "files.versions.list", "files.versions.restore":
		return require("nelvi.files.use")
	case "files.shares.targets", "files.shares.set", "files.grants.set":
		return require("nelvi.files.share")
	case "terminal.session.open", "terminal.session.restore", "terminal.session.write", "terminal.session.resize", "terminal.session.close", "terminal.session.action.respond":
		// Reusable native terminal-view: the registered app must declare the
		// dangerous capability and the authenticated user must also hold it.
		// Never allow a public Compose visitor to inherit a Workspace terminal.
		if world != "workspace" || user.Kind == store.PrincipalComposeVisitor {
			response := protocol.FailWith(request.ID, protocol.Error{Code: "APP_TERMINAL_DENIED", Message: "Terminalbefehle sind im öffentlichen Compose-Kontext nicht erlaubt.", Category: "permission", Retryable: false})
			return &response
		}
		return require("nelvi.terminal.execute")
	case "commands.execute":
		var input map[string]any
		if err := json.Unmarshal(request.Params, &input); err != nil {
			response := invalidParams(request.ID, err)
			return &response
		}
		commandID, _ := input["command"].(string)
		command, ok := reg.Command(strings.TrimSpace(commandID))
		if !ok {
			response := notFound(request.ID, "COMMAND_NOT_FOUND", "Command wurde nicht registriert")
			return &response
		}
		return require(command.Definition.Permission)
	default:
		response := protocol.FailWith(request.ID, protocol.Error{Code: "APP_METHOD_NOT_ALLOWED", Message: "Diese Core-Methode ist für sandboxed Apps nicht freigegeben.", Category: "permission", Retryable: false, Details: map[string]any{"appId": appID, "method": request.Method}})
		return &response
	}
}
