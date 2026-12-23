package server

import (
	"encoding/base64"
	"fmt"
	"strings"
	"unicode/utf8"

	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

// JSON WebSocket frames are bounded by the existing transport (2 MiB).
// Text resources preserve the previous Workspace document size limit.
const maxWSAppTextBytes = 512 * 1024
const maxWSAppBinaryBytes = 1024 * 1024

type appResourceRequest struct {
	AppID      string `json:"appId"`
	ResourceID string `json:"resourceId"`
}

func (s *Server) dispatchAppResources(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	request := rc.request
	if request.Method != "apps.resources.manifest" && request.Method != "apps.resources.get" {
		return dispatchResult{}, false
	}
	// These are internal Workspace-shell methods, not app-callable APIs.
	// Compose guests and arbitrary app contexts may not query other app source.
	if user.Kind == store.PrincipalComposeVisitor || request.Context != nil &&
		(strings.TrimSpace(request.Context.AppID) != "" || strings.TrimSpace(request.Context.ComposeGrant) != "") {
		return immediate(permissionDenied(request.ID, "workspace.app.resources")), true
	}
	var input appResourceRequest
	if err := decode(request.Params, &input); err != nil {
		return immediate(invalidParams(request.ID, err)), true
	}
	appID := strings.TrimSpace(input.AppID)
	if appID == "" || len(appID) > 256 {
		return immediate(notFound(request.ID, "APP_NOT_FOUND", "App nicht verfügbar.")), true
	}
	allowed, readErr := s.appResourceAuthorizedForUser(rc.Context, user, appID)
	if readErr != nil {
		return immediate(stateFailure(request.ID, readErr)), true
	}
	if !allowed {
		return immediate(notFound(request.ID, "APP_NOT_FOUND", "App nicht verfügbar.")), true
	}
	resolved, err := s.narStore.AppComponent(appID, true)
	if err != nil || resolved.Document == nil || resolved.Document.App == nil {
		return immediate(notFound(request.ID, "APP_NOT_FOUND", "NAR-App nicht verfügbar.")), true
	}
	doc := resolved.Document
	versionMarker := resolved.BundleVersion
	if request.Method == "apps.resources.manifest" {
		resources := make([]map[string]any, 0, len(doc.Resources))
		for _, resource := range doc.Resources {
			if !narBrowserResourceAllowed(doc, resource) {
				continue
			}
			resources = append(resources, map[string]any{
				"id": resource.ID, "type": resource.Type, "mediaType": resource.MediaType,
				"sha256": resource.SHA256Hex(), "size": len(resource.Content),
			})
		}
		locales, fallback := narLocaleInfo(doc)
		result := map[string]any{"appId": appID, "version": doc.Version, "bundleVersion": versionMarker, "resources": resources, "localeResources": locales, "defaultLocale": fallback}
		return immediate(protocol.OK(request.ID, result)), true
	}
	resourceID := strings.TrimSpace(input.ResourceID)
	if resourceID == "" || len(resourceID) > 256 {
		return immediate(invalidParams(request.ID, fmt.Errorf("resourceId must be a nonempty resource ID"))), true
	}
	resource, exists := doc.Resource(resourceID)
	if !exists || !narBrowserResourceAllowed(doc, resource) {
		return immediate(notFound(request.ID, "APP_RESOURCE_NOT_FOUND", "App-Ressource nicht verfügbar.")), true
	}
	payload := map[string]any{
		"appId": appID, "version": doc.Version, "bundleVersion": versionMarker,
		"resourceId": resource.ID, "type": resource.Type, "mediaType": resource.MediaType,
		"sha256": resource.SHA256Hex(), "size": len(resource.Content),
	}
	if resource.Type == "locale" || resource.Type == "svg" {
		if !utf8.Valid(resource.Content) {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "APP_RESOURCE_ENCODING_INVALID", Message: "Textressource ist kein gültiges UTF-8.", Category: "validation"})), true
		}
		if len(resource.Content) > maxWSAppTextBytes {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "APP_RESOURCE_SIZE_INVALID", Message: "Textressource überschreitet das direkte WebSocket-Limit.", Category: "validation"})), true
		}
		payload["encoding"] = "utf8"
		payload["content"] = string(resource.Content)
	} else {
		// Never exceed the existing 2 MiB frame limit after base64 expansion.
		if len(resource.Content) > maxWSAppBinaryBytes {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "APP_RESOURCE_SIZE_INVALID", Message: "Binärressource überschreitet das WebSocket-Limit.", Category: "validation"})), true
		}
		payload["encoding"] = "base64"
		payload["content"] = base64.StdEncoding.EncodeToString(resource.Content)
	}
	return immediate(protocol.OK(request.ID, payload)), true
}
