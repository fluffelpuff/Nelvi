package server

import (
	"nelvi/internal/authz"

	"context"
	"encoding/json"
	"errors"
	"strings"

	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

const maxSettingValueBytes = 64 * 1024

type settingRequest struct {
	Scope                        string    `json:"scope"`
	OwnerID                      string    `json:"ownerId"`
	Namespace                    string    `json:"namespace"`
	Key                          string    `json:"key"`
	Value                        any       `json:"value"`
	Theme                        string    `json:"theme"`
	BackgroundColor              string    `json:"backgroundColor"`
	AccentColor                  string    `json:"accentColor"`
	WallpaperAccentColor         string    `json:"wallpaperAccentColor"`
	WallpaperAngle               *int      `json:"wallpaperAngle"`
	GlassClarity                 *int      `json:"glassClarity"`
	GlassContrast                *bool     `json:"glassContrast"`
	WallpaperID                  string    `json:"wallpaperId"`
	WallpaperSource              string    `json:"wallpaperSource"`
	Locale                       string    `json:"locale"`
	OrganizationLocale           string    `json:"organizationLocale"`
	InstanceLocale               string    `json:"instanceLocale"`
	WorkspaceMode                string    `json:"workspaceMode"`
	WorkspaceDashboardWidgets    *[]string `json:"workspaceDashboardWidgets"`
	OrganizationWorkspaceDefault string    `json:"organizationWorkspaceDefault"`
	OrganizationWorkspaceAllowed string    `json:"organizationWorkspaceAllowed"`
	OrganizationSingleAppId      *string   `json:"organizationSingleAppId"`
}

func (s *Server) dispatchSettings(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	request := rc.request
	if request.Method != "settings.get" && request.Method != "settings.update" {
		return dispatchResult{}, false
	}
	var input settingRequest
	if len(request.Params) > 0 && string(request.Params) != "null" {
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
	}
	if s.isConsumerWorkspace(rc.Context) && (input.OrganizationLocale != "" || input.InstanceLocale != "" || input.OrganizationWorkspaceDefault != "" || input.OrganizationWorkspaceAllowed != "" || input.OrganizationSingleAppId != nil) {
		return immediate(consumerWorkspaceDenied(request.ID)), true
	}
	// Compatibility contract used by bootstrap, the topbar and the existing
	// Settings system app. It now reads/writes the scoped settings store.
	if strings.TrimSpace(input.Scope) == "" && strings.TrimSpace(input.Namespace) == "" && strings.TrimSpace(input.Key) == "" {
		if request.Method == "settings.get" {
			permissionAuthority1, permissionAuthorityErr1 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
			if permissionAuthorityErr1 != nil {
				return immediate(stateFailure(rc.request.ID, permissionAuthorityErr1)), true
			}
			if !permissionAuthority1.Found {
				return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
			}
			user = permissionAuthority1.User
			if !authz.DecideSnapshot(permissionAuthority1, "nelvi.settings.read").Allowed {
				return immediate(permissionDenied(request.ID, "nelvi.settings.read")), true
			}
			settings, readErr := s.userSettingsFor(rc.Context, user)
			if readErr != nil {
				return immediate(stateFailure(request.ID, readErr)), true
			}
			resolvedLocale, localeSource, readErr := s.resolveLocaleWithSource(rc.Context, user, requestLocale(request))
			if readErr != nil {
				return immediate(stateFailure(request.ID, readErr)), true
			}
			settings.ResolvedLocale = resolvedLocale
			payload, readErr := s.settingsPayloadForUser(rc.Context, user, settings, localeSource)
			if readErr != nil {
				return immediate(stateFailure(request.ID, readErr)), true
			}
			return immediate(protocol.OK(request.ID, payload)), true
		}
		permissionAuthority2, permissionAuthorityErr2 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr2 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr2)), true
		}
		if !permissionAuthority2.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority2.User
		if !authz.DecideSnapshot(permissionAuthority2, "nelvi.settings.write").Allowed {
			return immediate(permissionDenied(request.ID, "nelvi.settings.write")), true
		}
		// Authorize *all* requested scopes before writing any user setting. A
		// rejected instance/organization locale change must be side-effect free.
		if strings.TrimSpace(input.OrganizationLocale) != "" && !organizationAdmin(user) {
			return immediate(permissionDenied(request.ID, "nelvi.settings.manage")), true
		}
		if strings.TrimSpace(input.InstanceLocale) != "" && !platformRootAdmin(user) {
			return immediate(permissionDenied(request.ID, "nelvi.platform.manage")), true
		}
		// Validate workspace policy before other user settings are modified.
		policyChange := input.OrganizationWorkspaceDefault != "" || input.OrganizationWorkspaceAllowed != "" || input.OrganizationSingleAppId != nil
		policy, readErr := s.workspacePolicyFor(rc.Context, user)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		if policyChange {
			if !organizationAdmin(user) || user.OrganizationID == "" {
				return immediate(permissionDenied(request.ID, "nelvi.organizations.manage")), true
			}
			if input.OrganizationWorkspaceDefault != "" {
				policy.DefaultMode = input.OrganizationWorkspaceDefault
			}
			if input.OrganizationWorkspaceAllowed != "" {
				policy.AllowedModes = parseWorkspaceAllowedModes(input.OrganizationWorkspaceAllowed)
			}
			if input.OrganizationSingleAppId != nil {
				policy.SingleAppID = strings.TrimSpace(*input.OrganizationSingleAppId)
			}
			if err := validateWorkspacePolicy(policy); err != nil {
				return immediate(failureResponse(request.ID, protocol.Error{Code: "WORKSPACE_POLICY_INVALID", Message: err.Error(), Category: "validation"}, err)), true
			}
		}
		// Do not allow a failed unrelated setting to leave an organization
		// policy partially applied (or the reverse).
		if policyChange && (input.Theme != "" || input.AccentColor != "" || input.BackgroundColor != "" || input.Locale != "" || input.WallpaperID != "" || input.WallpaperSource != "" || input.GlassClarity != nil || input.GlassContrast != nil || input.WorkspaceMode != "" || input.InstanceLocale != "" || input.OrganizationLocale != "") {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "WORKSPACE_POLICY_INVALID", Message: "organization workspace policy must be saved in a separate request", Category: "validation"})), true
		}
		// Dashboard widgets are fixed built-ins, never supplied as executable markup or URLs.
		// Validate before writing any other user settings.
		if input.WorkspaceDashboardWidgets != nil {
			if err := validateDashboardWidgetIDs(*input.WorkspaceDashboardWidgets); err != nil {
				return immediate(failureResponse(request.ID, protocol.Error{Code: "WORKSPACE_DASHBOARD_INVALID", Message: err.Error(), Category: "validation"}, err)), true
			}
			if policyChange || input.WorkspaceMode != "" || input.Theme != "" || input.AccentColor != "" || input.Locale != "" || input.WallpaperID != "" || input.WallpaperSource != "" || input.BackgroundColor != "" || input.WallpaperAccentColor != "" || input.WallpaperAngle != nil || input.GlassClarity != nil || input.GlassContrast != nil || input.OrganizationLocale != "" || input.InstanceLocale != "" {
				return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "WORKSPACE_DASHBOARD_INVALID", Message: "dashboard layout must be saved separately", Category: "validation"})), true
			}
		}
		if input.WorkspaceMode != "" && (!validWorkspaceMode(input.WorkspaceMode) || !modeAllowed(policy, input.WorkspaceMode)) {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "WORKSPACE_MODE_DENIED", Message: "workspace mode is not enabled for your organization", Category: "permission"})), true
		}
		// Fixed UI palette. An unchanged legacy color is accepted so upgrades do not
		// silently replace an existing preference when the form is saved.
		currentSettings, readErr := s.userSettingsFor(rc.Context, user)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		if input.BackgroundColor != "" && !validUserBackgroundChoice(input.BackgroundColor, currentSettings.BackgroundColor) {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "VALIDATION_FAILED", Message: "backgroundColor must be one of the supported Nelvi colors", Category: "validation"})), true
		}
		if input.AccentColor != "" && !validUserAccentChoice(input.AccentColor, currentSettings.AccentColor) {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "VALIDATION_FAILED", Message: "accentColor must be one of the supported Nelvi colors", Category: "validation"})), true
		}
		if input.GlassClarity != nil && (*input.GlassClarity < 0 || *input.GlassClarity > 100) {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "VALIDATION_FAILED", Message: "glassClarity must be between 0 and 100", Category: "validation"})), true
		}
		settings, err := s.updateUserSettingsFor(rc.Context, user, input.Theme, input.BackgroundColor, input.WallpaperID)
		if err == nil && strings.TrimSpace(input.WallpaperSource) != "" {
			source := strings.ToLower(strings.TrimSpace(input.WallpaperSource))
			if source != "nelvi" && source != "unsplash" {
				err = errors.New("wallpaperSource must be nelvi or unsplash")
			} else if source == "unsplash" && settings.WallpaperExternal == nil {
				err = errors.New("an Unsplash wallpaper must be selected first")
			} else if _, setErr := s.store.SetSetting(rc.Context, store.SettingScopeUser, user.ID, "ui", "wallpapersource", source); setErr != nil {
				err = setErr
			} else {
				settings.WallpaperSource = source
				if source == "nelvi" {
					_ = s.store.DeleteSetting(rc.Context, store.SettingScopeUser, user.ID, "ui", "wallpaperexternal")
					settings.WallpaperExternal = nil
				}
			}
		}
		if err == nil && input.AccentColor != "" {
			color := strings.ToLower(input.AccentColor)
			if _, setErr := s.store.SetSetting(rc.Context, store.SettingScopeUser, user.ID, "ui", "accentcolor", color); setErr != nil {
				err = setErr
			} else {
				settings.AccentColor = color
			}
		}
		if err == nil && strings.TrimSpace(input.WallpaperAccentColor) != "" {
			if !validHexColor(input.WallpaperAccentColor) {
				err = errors.New("wallpaperAccentColor must be a #RRGGBB color")
			} else if _, setErr := s.store.SetSetting(rc.Context, store.SettingScopeUser, user.ID, "ui", "wallpaperaccentcolor", strings.ToLower(input.WallpaperAccentColor)); setErr != nil {
				err = setErr
			} else {
				settings.WallpaperAccentColor = strings.ToLower(input.WallpaperAccentColor)
			}
		}
		if err == nil && input.WallpaperAngle != nil {
			if *input.WallpaperAngle < 0 || *input.WallpaperAngle > 359 {
				err = errors.New("wallpaperAngle must be between 0 and 359")
			} else if _, setErr := s.store.SetSetting(rc.Context, store.SettingScopeUser, user.ID, "ui", "wallpaperangle", *input.WallpaperAngle); setErr != nil {
				err = setErr
			} else {
				settings.WallpaperAngle = *input.WallpaperAngle
			}
		}
		if err == nil && input.GlassClarity != nil {
			if *input.GlassClarity < 0 || *input.GlassClarity > 100 {
				err = errors.New("glassClarity must be between 0 and 100")
			} else if _, setErr := s.store.SetSetting(rc.Context, store.SettingScopeUser, user.ID, "ui", "glassclarity", *input.GlassClarity); setErr != nil {
				err = setErr
			} else {
				settings.GlassClarity = *input.GlassClarity
			}
		}
		if err == nil && input.GlassContrast != nil {
			if _, setErr := s.store.SetSetting(rc.Context, store.SettingScopeUser, user.ID, "ui", "glasscontrast", *input.GlassContrast); setErr != nil {
				err = setErr
			} else {
				settings.GlassContrast = *input.GlassContrast
			}
		}
		if err == nil && strings.TrimSpace(input.Locale) != "" {
			locale := normalizeLocalePreference(input.Locale)
			if !validLocalePreference(locale) {
				err = errors.New("locale must be auto, de-DE or en-US")
			} else if _, setErr := s.store.SetSetting(rc.Context, store.SettingScopeUser, user.ID, "ui", "locale", locale); setErr != nil {
				err = setErr
			} else {
				settings.Locale = locale
			}
		}
		if err == nil && strings.TrimSpace(input.OrganizationLocale) != "" {
			if !organizationAdmin(user) {
				return immediate(permissionDenied(request.ID, "nelvi.settings.manage")), true
			}
			err = s.setLocaleDefault(rc.Context, store.SettingScopeOrganization, user.OrganizationID, input.OrganizationLocale)
		}
		if err == nil && strings.TrimSpace(input.InstanceLocale) != "" {
			if !platformRootAdmin(user) {
				return immediate(permissionDenied(request.ID, "nelvi.platform.manage")), true
			}
			err = s.setLocaleDefault(rc.Context, store.SettingScopeSystem, "", input.InstanceLocale)
		}
		if err == nil && policyChange {
			err = s.setWorkspacePolicyFor(rc.Context, user, policy)
		}
		if err == nil && input.WorkspaceDashboardWidgets != nil {
			_, err = s.store.SetSetting(rc.Context, store.SettingScopeUser, user.ID, "workspace", "dashboardwidgets", *input.WorkspaceDashboardWidgets)
		}
		if err == nil && input.WorkspaceMode != "" {
			_, err = s.store.SetSetting(rc.Context, store.SettingScopeUser, user.ID, "workspace", "mode", input.WorkspaceMode)
		}
		if err != nil {
			if response, ok := persistenceResponse(request.ID, err); ok {
				return immediate(response), true
			}
			messageKey := ""
			code := "VALIDATION_FAILED"
			if strings.Contains(err.Error(), "locale must be") {
				messageKey = "errors.localeInvalid"
				code = "LOCALE_INVALID"
			}
			return immediate(failureResponse(request.ID, protocol.Error{Code: code, Message: err.Error(), MessageKey: messageKey, Category: "validation", Retryable: false}, err)), true
		}
		if policyChange || input.WorkspaceMode != "" {
			data := map[string]any{"organizationId": user.OrganizationID}
			if !policyChange {
				data["userId"] = user.ID
			}
			if _, eventErr := s.publishEvent("", "nelvi.workspace.policy.updated", user.OrganizationID, data); eventErr != nil {
				s.logger.Error("workspace.policy.event_failed", map[string]any{"error": eventErr.Error()})
			}
		}
		resolvedLocale, localeSource, readErr := s.resolveLocaleWithSource(rc.Context, user, requestLocale(request))
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		settings.ResolvedLocale = resolvedLocale
		payload, readErr := s.settingsPayloadForUser(rc.Context, user, settings, localeSource)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		return immediate(protocol.OK(request.ID, payload)), true
	}

	permissionAuthority3, permissionAuthorityErr3 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
	if permissionAuthorityErr3 != nil {
		return immediate(stateFailure(rc.request.ID, permissionAuthorityErr3)), true
	}
	if !permissionAuthority3.Found {
		return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
	}
	user = permissionAuthority3.User
	scope, ownerID, err := s.resolveSettingOwner(request, user, input.Scope, input.OwnerID)
	if err != nil {
		if response, ok := persistenceResponse(request.ID, err); ok {
			return immediate(response), true
		}
		return immediate(failureResponse(request.ID, protocol.Error{Code: "SETTINGS_SCOPE_INVALID", Message: err.Error(), Category: "validation", Retryable: false}, err)), true
	}
	if s.isConsumerWorkspace(rc.Context) && (scope == store.SettingScopeSystem || scope == store.SettingScopeOrganization || !s.settingOwnerIsSelf(request, user, scope, ownerID)) {
		return immediate(consumerWorkspaceDenied(request.ID)), true
	}
	if scope == store.SettingScopeSystem && !platformRootAdmin(user) {
		return immediate(permissionDenied(request.ID, "nelvi.settings.platformManage")), true
	}
	permission := "nelvi.settings.read"
	if request.Method == "settings.update" {
		permission = "nelvi.settings.write"
	}
	if !s.settingOwnerIsSelf(request, user, scope, ownerID) {
		permission = "nelvi.settings.manage"
	}
	if !authz.DecideSnapshot(permissionAuthority3, permission).Allowed {
		return immediate(permissionDenied(request.ID, permission)), true
	}

	namespace := strings.ToLower(strings.TrimSpace(input.Namespace))
	key := strings.ToLower(strings.TrimSpace(input.Key))
	if strings.HasPrefix(namespace, serviceConfigNamespacePrefix) || strings.HasPrefix(namespace, serviceSecretNamespacePrefix) {
		return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "RESERVED_SETTING", Message: "NService-Konfiguration und Secret-Bindings müssen über die Service-Verwaltung geändert werden.", Category: "permission", Retryable: false})), true
	}
	if request.Method == "settings.get" {
		if key == "" {
			if namespace == "" {
				return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "VALIDATION_FAILED", Message: "namespace ist erforderlich, wenn key fehlt.", Category: "validation", Retryable: false})), true
			}
			items, readErr := s.store.ListSettings(rc.Context, scope, ownerID, namespace)
			if readErr != nil {
				return immediate(stateFailure(request.ID, readErr)), true
			}
			return immediate(protocol.OK(request.ID, SettingListView{Items: items})), true
		}
		item, ok, readErr := s.store.Setting(rc.Context, scope, ownerID, namespace, key)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		if !ok {
			return immediate(notFound(request.ID, "SETTING_NOT_FOUND", "Einstellung wurde nicht gefunden.")), true
		}
		return immediate(protocol.OK(request.ID, item)), true
	}

	if namespace == "" || key == "" {
		return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "VALIDATION_FAILED", Message: "namespace und key sind erforderlich.", Category: "validation", Retryable: false})), true
	}
	// workspace.policy and workspace.mode are controlled exclusively by the
	// validated compatibility endpoint. The generic scoped settings route must
	// not bypass allowed modes or the organization admin boundary.
	if namespace == "workspace" {
		return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "RESERVED_SETTING", Message: "workspace settings require the managed workspace policy API", Category: "permission"})), true
	}
	if namespace == "ui" && key == "theme" {
		theme, ok := input.Value.(string)
		if !ok || (theme != "system" && theme != "light" && theme != "dark") {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "VALIDATION_FAILED", Message: "ui.theme muss system, light oder dark sein.", Category: "validation", Retryable: false})), true
		}
	}
	var currentColors store.UserSettings
	if namespace == "ui" && (key == "backgroundcolor" || key == "accentcolor") && scope == store.SettingScopeUser {
		var readErr error
		currentColors, readErr = s.store.SettingsWithDefaults(rc.Context, ownerID, s.distributionManifest.Defaults.Theme, s.distributionManifest.Defaults.BackgroundColor)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
	}
	if namespace == "ui" && key == "backgroundcolor" {
		color, ok := input.Value.(string)
		if !ok || (scope == store.SettingScopeUser && !validUserBackgroundChoice(color, currentColors.BackgroundColor)) || (scope != store.SettingScopeUser && !validHexColor(color)) {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "VALIDATION_FAILED", Message: "ui.backgroundColor muss eine Farbe im Format #RRGGBB sein.", Category: "validation", Retryable: false})), true
		}
	}
	if namespace == "ui" && key == "accentcolor" {
		color, ok := input.Value.(string)
		if !ok || (scope == store.SettingScopeUser && !validUserAccentChoice(color, currentColors.AccentColor)) || (scope != store.SettingScopeUser && !validHexColor(color)) {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "VALIDATION_FAILED", Message: "ui.accentColor must be a supported Nelvi accent color.", Category: "validation"})), true
		}
		input.Value = strings.ToLower(color)
	}
	if namespace == "ui" && key == "wallpaperaccentcolor" {
		color, ok := input.Value.(string)
		if !ok || !validHexColor(color) {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "VALIDATION_FAILED", Message: "ui.wallpaperAccentColor must be a #RRGGBB color.", Category: "validation", Retryable: false})), true
		}
		input.Value = strings.ToLower(color)
	}
	if namespace == "ui" && key == "wallpaperangle" {
		angle, ok := numericJSONInt(input.Value)
		if !ok || angle < 0 || angle > 359 {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "VALIDATION_FAILED", Message: "ui.wallpaperAngle must be between 0 and 359.", Category: "validation", Retryable: false})), true
		}
		input.Value = angle
	}
	if namespace == "ui" && key == "glassclarity" {
		n, ok := numericJSONInt(input.Value)
		if !ok || n < 0 || n > 100 {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "VALIDATION_FAILED", Message: "ui.glassClarity must be between 0 and 100.", Category: "validation"})), true
		}
		input.Value = n
	}
	if namespace == "ui" && key == "glasscontrast" {
		if _, ok := input.Value.(bool); !ok {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "VALIDATION_FAILED", Message: "ui.glassContrast must be a boolean.", Category: "validation"})), true
		}
	}
	if namespace == "ui" && key == "wallpapersource" {
		source, ok := input.Value.(string)
		if !ok || (source != "nelvi" && source != "unsplash") {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "VALIDATION_FAILED", Message: "ui.wallpaperSource must be nelvi or unsplash.", Category: "validation", Retryable: false})), true
		}
		if source == "unsplash" {
			settings, readErr := s.userSettingsFor(rc.Context, user)
			if readErr != nil {
				return immediate(stateFailure(request.ID, readErr)), true
			}
			if settings.WallpaperExternal == nil {
				return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "VALIDATION_FAILED", Message: "an Unsplash wallpaper must be selected first", Category: "validation", Retryable: false})), true
			}
		}
	}
	if namespace == "ui" && key == "wallpaperexternal" {
		return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "VALIDATION_FAILED", Message: "ui.wallpaperExternal is managed by wallpapers.unsplash.select", Category: "validation", Retryable: false})), true
	}
	if namespace == "ui" && key == "wallpaper" {
		wallpaper, ok := input.Value.(string)
		if !ok || !validWallpaperID(wallpaper) {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "VALIDATION_FAILED", Message: "ui.wallpaper ist ungültig.", Category: "validation", Retryable: false})), true
		}
	}
	if namespace == "ui" && key == "locale" {
		locale, ok := input.Value.(string)
		if !ok || !validLocalePreference(normalizeLocalePreference(locale)) {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "LOCALE_INVALID", Message: "ui.locale must be auto, de-DE or en-US.", MessageKey: "errors.localeInvalid", Category: "validation", Retryable: false})), true
		}
		input.Value = normalizeLocalePreference(locale)
	}
	raw, err := json.Marshal(input.Value)
	if err != nil || len(raw) > maxSettingValueBytes {
		if err == nil {
			err = errors.New("Settings-Wert überschreitet 64 KiB")
		}
		return immediate(failureResponse(request.ID, protocol.Error{Code: "VALIDATION_FAILED", Message: err.Error(), Category: "validation", Retryable: false}, err)), true
	}
	item, err := s.store.SetSetting(rc.Context, scope, ownerID, namespace, key, input.Value)
	if err != nil {
		return immediate(failureResponse(request.ID, protocol.Error{Code: "VALIDATION_FAILED", Message: err.Error(), Category: "validation", Retryable: false}, err)), true
	}
	return immediate(protocol.OK(request.ID, item)), true
}

func (s *Server) setLocaleDefault(ctx context.Context, scope, ownerID, value string) error {
	locale := normalizeLocalePreference(value)
	if !validLocalePreference(locale) {
		return errors.New("locale must be auto, de-DE or en-US")
	}
	if scope == store.SettingScopeOrganization && strings.TrimSpace(ownerID) == "" {
		return errors.New("an active organization is required")
	}
	if locale == "auto" {
		return s.store.DeleteSetting(ctx, scope, ownerID, "ui", "locale")
	}
	_, err := s.store.SetSetting(ctx, scope, ownerID, "ui", "locale", locale)
	return err
}

func (s *Server) localeDefault(ctx context.Context, scope, ownerID string) (string, error) {
	if value, ok, err := s.store.Setting(ctx, scope, ownerID, "ui", "locale"); err != nil {
		return "", err
	} else if ok {
		if raw, ok := value.Value.(string); ok {
			if normalized := normalizeSupportedLocale(raw); normalized != "" {
				return normalized, nil
			}
		}
	}
	return "auto", nil
}

func (s *Server) settingsPayloadForUser(ctx context.Context, user store.PublicUser, settings store.UserSettings, localeSource string) (SettingsView, error) {
	var err error
	payload := settingsPayload(settings, localeSource)
	payload.OrganizationLocale = "auto"
	if user.OrganizationID != "" {
		payload.OrganizationLocale, err = s.localeDefault(ctx, store.SettingScopeOrganization, user.OrganizationID)
		if err != nil {
			return SettingsView{}, err
		}
	}
	payload.InstanceLocale, err = s.localeDefault(ctx, store.SettingScopeSystem, "")
	if err != nil {
		return SettingsView{}, err
	}
	payload.CanManageOrganizationLocale = user.OrganizationID != "" && organizationAdmin(user)
	payload.CanManageInstanceLocale = platformRootAdmin(user)
	policy, err := s.workspacePolicyFor(ctx, user)
	if err != nil {
		return SettingsView{}, err
	}
	payload.WorkspaceMode, err = s.resolvedWorkspaceMode(ctx, user, policy)
	if err != nil {
		return SettingsView{}, err
	}
	payload.WorkspaceDashboardWidgets, err = s.dashboardWidgetsFor(ctx, user)
	if err != nil {
		return SettingsView{}, err
	}
	payload.WorkspaceAllowedModes = policy.AllowedModes
	payload.WorkspaceSingleAppID = policy.SingleAppID
	payload.OrganizationWorkspaceDefault = policy.DefaultMode
	payload.OrganizationWorkspaceAllowed = strings.Join(policy.AllowedModes, ",")
	payload.OrganizationSingleAppID = policy.SingleAppID
	payload.CanManageOrganizationWorkspace = user.OrganizationID != "" && organizationAdmin(user)
	return payload, nil
}

func localeDisplayName(locale string) string {
	switch normalizeSupportedLocale(locale) {
	case "de-DE":
		return "Deutsch"
	default:
		return "English"
	}
}

func settingsPayload(settings store.UserSettings, localeSource string) SettingsView {
	return SettingsView{
		Theme:                settings.Theme,
		BackgroundColor:      settings.BackgroundColor,
		AccentColor:          settings.AccentColor,
		WallpaperAccentColor: settings.WallpaperAccentColor,
		WallpaperAngle:       settings.WallpaperAngle,
		GlassClarity:         settings.GlassClarity,
		GlassContrast:        settings.GlassContrast,
		WallpaperID:          settings.WallpaperID,
		WallpaperSource:      settings.WallpaperSource,
		WallpaperExternal:    settings.WallpaperExternal,
		Locale:               settings.Locale,
		ResolvedLocale:       settings.ResolvedLocale,
		ResolvedLocaleName:   localeDisplayName(settings.ResolvedLocale),
		LocaleSource:         localeSource,
		AvailableLocales:     append([]string(nil), supportedLocales...),
		FallbackLocale:       "en-US",
		FallbackLocaleName:   localeDisplayName("en-US"),
	}
}

func numericJSONInt(value any) (int, bool) {
	switch typed := value.(type) {
	case int:
		return typed, true
	case float64:
		if typed != float64(int(typed)) {
			return 0, false
		}
		return int(typed), true
	default:
		return 0, false
	}
}

func validUserBackgroundChoice(value, current string) bool {
	value = strings.ToLower(value)
	if value == strings.ToLower(current) && validHexColor(value) {
		return true
	}
	switch value {
	case "#344b70", "#26394f", "#566b85", "#63705e", "#84667b", "#93765e":
		return true
	}
	return false
}

func validUserAccentChoice(value, current string) bool {
	value = strings.ToLower(value)
	if value == strings.ToLower(current) && validHexColor(value) {
		return true
	}
	switch value {
	case "#645ec1", "#267bca", "#269e89", "#cd813f", "#c34f7e", "#7d8491":
		return true
	}
	return false
}

func validHexColor(value string) bool {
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

func validWallpaperID(value string) bool {
	switch strings.TrimSpace(value) {
	case "silk", "mesh", "halo", "prism", "ribbons", "waves", "orbit", "facets", "grid", "strata", "comet", "dunes", "horizon", "pulse", "lattice", "nebula", "folds", "studio",
		"collection-aurora-glas", "collection-blaue-seide", "collection-lichtbrise", "collection-violette-facetten", "collection-fliessende-wellen", "collection-sommerwiese", "collection-sanfte-huegel", "collection-morgenlicht", "collection-herbstgold", "collection-fruehlingsblumen", "collection-kuestenblick", "collection-fjordmorgen", "collection-bergsee", "collection-mondwiese", "collection-violette-daemmerung", "collection-sternennacht":
		return true
	default:
		return false
	}
}

func (s *Server) resolveSettingOwner(request protocol.Request, user store.PublicUser, scope, ownerID string) (string, string, error) {
	scope = strings.ToLower(strings.TrimSpace(scope))
	ownerID = strings.TrimSpace(ownerID)
	if scope == "" {
		scope = store.SettingScopeUser
	}
	switch scope {
	case store.SettingScopeSystem:
		return scope, "", nil
	case store.SettingScopeUser:
		if ownerID == "" {
			ownerID = user.ID
		}
		// A branch administrator may manage users only inside the assigned
		// organization subtree, including settings of those users.
		var orgCondition1 bool
		var orgReadErr1 error
		orgCondition1 = ownerID != user.ID
		if orgCondition1 {
			orgCondition1, orgReadErr1 = s.principalScopeAllowed(context.Background(), user, ownerID)
			if orgReadErr1 != nil {
				return "", "", orgReadErr1
			}
			orgCondition1 = !orgCondition1
		}
		if orgCondition1 {
			return "", "", errors.New("Benutzer liegt außerhalb des eigenen Organisationsbaums")
		}
		return scope, ownerID, nil
	case store.SettingScopeOrganization:
		if user.OrganizationID == "" {
			return "", "", errors.New("aktive Organisation ist erforderlich")
		}
		if ownerID == "" {
			ownerID = user.OrganizationID
		}
		var orgCondition2 bool
		var orgReadErr2 error
		orgCondition2, orgReadErr2 = s.organizationScopeAllowed(context.Background(), user, ownerID)
		if orgReadErr2 != nil {
			return "", "", orgReadErr2
		}
		orgCondition2 = !orgCondition2
		if orgCondition2 {
			return "", "", errors.New("Organisation liegt außerhalb des eigenen Organisationsbaums")
		}
		return scope, ownerID, nil
	case store.SettingScopeApp:
		if ownerID == "" && request.Context != nil {
			ownerID = strings.TrimSpace(request.Context.AppID)
		}
		if ownerID == "" {
			return "", "", errors.New("ownerId oder App-Kontext ist für app-Settings erforderlich")
		}
		if user.OrganizationID != "" {
			ownerID = user.OrganizationID + ":" + ownerID
		}
		return scope, ownerID, nil
	default:
		return "", "", errors.New("scope muss system, organization, user oder app sein")
	}
}

func (s *Server) settingOwnerIsSelf(request protocol.Request, user store.PublicUser, scope, ownerID string) bool {
	if scope == store.SettingScopeUser {
		return ownerID == user.ID
	}
	if scope == store.SettingScopeOrganization {
		return ownerID == user.OrganizationID && user.OrganizationRole == "admin"
	}
	if scope == store.SettingScopeApp && request.Context != nil {
		expected := strings.TrimSpace(request.Context.AppID)
		if user.OrganizationID != "" {
			expected = user.OrganizationID + ":" + expected
		}
		return ownerID == expected
	}
	return false
}
