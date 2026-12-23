package server

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"strings"

	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

const maxOrganizationLogoBytes int64 = 128 * 1024

const (
	organizationBrandingNamespace = "branding"
	organizationLogoKey           = "logofileid"
	organizationAccentKey         = "accentcolor"
	organizationBackgroundKey     = "backgroundcolor"
)

type organizationBranding struct {
	LogoFileID      string `json:"-"`
	LogoPresent     bool   `json:"logoPresent"`
	AccentColor     string `json:"accentColor"`
	BackgroundColor string `json:"backgroundColor"`
}

func (s *Server) organizationBranding(ctx context.Context, organizationID string) (organizationBranding, error) {
	organizationID = strings.TrimSpace(organizationID)
	if organizationID == "" {
		return organizationBranding{}, nil
	}
	items, err := s.store.ListSettings(ctx, store.SettingScopeOrganization, organizationID, organizationBrandingNamespace)
	if err != nil {
		return organizationBranding{}, err
	}
	result := organizationBranding{}
	for _, item := range items {
		switch item.Key {
		case organizationLogoKey:
			result.LogoFileID, _ = item.Value.(string)
			result.LogoFileID = strings.TrimSpace(result.LogoFileID)
			result.LogoPresent = result.LogoFileID != ""
		case organizationAccentKey:
			result.AccentColor, _ = item.Value.(string)
			result.AccentColor = strings.ToLower(strings.TrimSpace(result.AccentColor))
		case organizationBackgroundKey:
			result.BackgroundColor, _ = item.Value.(string)
			result.BackgroundColor = strings.ToLower(strings.TrimSpace(result.BackgroundColor))
		}
	}
	return result, nil
}

func (s *Server) organizationBrandingPayload(ctx context.Context, organizationID string) (OrganizationBrandingView, error) {
	branding, err := s.organizationBranding(ctx, organizationID)
	if err != nil {
		return OrganizationBrandingView{}, err
	}
	return OrganizationBrandingView{LogoPresent: branding.LogoPresent, AccentColor: branding.AccentColor, BackgroundColor: branding.BackgroundColor}, nil
}

func (s *Server) organizationLogoDataURL(ctx context.Context, fileID string) (string, error) {
	fileID = strings.TrimSpace(fileID)
	if fileID == "" {
		return "", nil
	}
	item, ok, storageReadErr1 := s.store.FileByID(ctx, fileID)
	if storageReadErr1 != nil {
		return "", storageReadErr1
	}

	if !ok || item.Kind != store.FileKindFile || item.Size <= 0 || item.Size > maxOrganizationLogoBytes || !organizationBrandingImageMIME(item.MIME) {
		return "", nil
	}
	blob, err := s.fileBlobs.Open(item.BlobKey)
	if err != nil {
		return "", nil
	}
	defer blob.Close()
	raw, err := io.ReadAll(io.LimitReader(blob, maxOrganizationLogoBytes+1))
	if err != nil || int64(len(raw)) > maxOrganizationLogoBytes {
		return "", nil
	}
	return "data:" + item.MIME + ";base64," + base64.StdEncoding.EncodeToString(raw), nil
}

func organizationBrandingImageMIME(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "image/png", "image/jpeg", "image/webp":
		return true
	default:
		return false
	}
}

func normalizeOptionalBrandingColor(value string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return "", nil
	}
	if !validHexColor(value) {
		return "", fmt.Errorf("Farbe muss leer sein oder dem Format #RRGGBB entsprechen")
	}
	return value, nil
}

func (s *Server) updateOrganizationBranding(ctx context.Context, request protocol.Request, user store.PublicUser, accentColor, backgroundColor, logoFileID string, clearLogo bool) (OrganizationBrandingView, error) {
	orgID := strings.TrimSpace(user.OrganizationID)
	if orgID == "" {
		return OrganizationBrandingView{}, fmt.Errorf("Organisation ist erforderlich")
	}
	accentColor, err := normalizeOptionalBrandingColor(accentColor)
	if err != nil {
		return OrganizationBrandingView{}, err
	}
	backgroundColor, err = normalizeOptionalBrandingColor(backgroundColor)
	if err != nil {
		return OrganizationBrandingView{}, err
	}

	current, err := s.organizationBranding(ctx, orgID)
	if err != nil {
		return OrganizationBrandingView{}, err
	}
	nextLogoID := current.LogoFileID
	logoFileID = strings.TrimSpace(logoFileID)
	if logoFileID != "" {
		item, ok, storageReadErr1 := s.store.FileByID(ctx, logoFileID)
		if storageReadErr1 != nil {
			return OrganizationBrandingView{}, storageReadErr1
		}

		if !ok || item.Kind != store.FileKindFile {
			return OrganizationBrandingView{}, fmt.Errorf("Organisationslogo wurde nicht gefunden")
		}
		var fileCondition1 bool
		var fileReadErr1 error
		fileCondition1, fileReadErr1 = s.canReadFile(ctx, request, user, item)
		if fileReadErr1 != nil {
			return OrganizationBrandingView{}, fileReadErr1
		}
		fileCondition1 = !fileCondition1
		if fileCondition1 {
			return OrganizationBrandingView{}, fmt.Errorf("Organisationslogo darf nicht gelesen werden")
		}
		if item.OrganizationID != orgID {
			return OrganizationBrandingView{}, fmt.Errorf("Organisationslogo gehört zu einer anderen Organisation")
		}
		if item.Size <= 0 || item.Size > maxOrganizationLogoBytes {
			return OrganizationBrandingView{}, fmt.Errorf("Organisationslogo darf maximal %d KiB groß sein", maxOrganizationLogoBytes/1024)
		}
		if !organizationBrandingImageMIME(item.MIME) {
			return OrganizationBrandingView{}, fmt.Errorf("Organisationslogo muss PNG, JPEG oder WebP sein")
		}
		promoted, err := s.store.PromoteFile(ctx, logoFileID, store.FileScopeShared)
		if err != nil {
			return OrganizationBrandingView{}, fmt.Errorf("Organisationslogo konnte nicht übernommen werden: %w", err)
		}
		nextLogoID = promoted.ID
		clearLogo = false
	}
	if clearLogo {
		nextLogoID = ""
	}

	if accentColor == "" {
		if err := s.store.DeleteSetting(ctx, store.SettingScopeOrganization, orgID, organizationBrandingNamespace, organizationAccentKey); err != nil {
			return OrganizationBrandingView{}, err
		}
	} else if _, err := s.store.SetSetting(ctx, store.SettingScopeOrganization, orgID, organizationBrandingNamespace, organizationAccentKey, accentColor); err != nil {
		return OrganizationBrandingView{}, err
	}
	if backgroundColor == "" {
		if err := s.store.DeleteSetting(ctx, store.SettingScopeOrganization, orgID, organizationBrandingNamespace, organizationBackgroundKey); err != nil {
			return OrganizationBrandingView{}, err
		}
	} else if _, err := s.store.SetSetting(ctx, store.SettingScopeOrganization, orgID, organizationBrandingNamespace, organizationBackgroundKey, backgroundColor); err != nil {
		return OrganizationBrandingView{}, err
	}
	if nextLogoID == "" {
		if err := s.store.DeleteSetting(ctx, store.SettingScopeOrganization, orgID, organizationBrandingNamespace, organizationLogoKey); err != nil {
			return OrganizationBrandingView{}, err
		}
	} else if _, err := s.store.SetSetting(ctx, store.SettingScopeOrganization, orgID, organizationBrandingNamespace, organizationLogoKey, nextLogoID); err != nil {
		return OrganizationBrandingView{}, err
	}

	if current.LogoFileID != "" && current.LogoFileID != nextLogoID {
		_, _ = s.store.DeleteFileTree(ctx, current.LogoFileID)
	}
	result, err := s.organizationBrandingPayload(ctx, orgID)
	if err != nil {
		return OrganizationBrandingView{}, err
	}
	s.broadcast("nelvi.organization.branding.updated", map[string]any{"organizationId": orgID, "branding": result})
	return result, nil
}

func (s *Server) effectiveBranding(ctx context.Context, user store.PublicUser) (map[string]any, error) {
	accent := s.distributionManifest.Branding.AccentColor
	background := s.distributionManifest.Defaults.BackgroundColor
	organizationName := ""
	organizationLogoURL := ""
	if orgID := strings.TrimSpace(user.OrganizationID); orgID != "" {
		org, ok, err := s.store.OrganizationByID(ctx, orgID)
		if err != nil {
			return nil, err
		}
		if ok {
			organizationName = org.Name
		}
		overlay, err := s.organizationBranding(ctx, orgID)
		if err != nil {
			return nil, err
		}
		if overlay.AccentColor != "" {
			accent = overlay.AccentColor
		}
		if overlay.BackgroundColor != "" {
			background = overlay.BackgroundColor
		}
		if overlay.LogoFileID != "" {
			organizationLogoURL, err = s.organizationLogoDataURL(ctx, overlay.LogoFileID)
			if err != nil {
				return nil, err
			}
		}
	}
	return map[string]any{
		"productName":            s.distributionManifest.Branding.ProductName,
		"organizationName":       organizationName,
		"organizationLogoUrl":    organizationLogoURL,
		"accentColor":            accent,
		"logoUrl":                distributionAssetPrefix + s.distributionManifest.Branding.Logo,
		"iconUrl":                distributionAssetPrefix + s.distributionManifest.Branding.Icon,
		"defaultTheme":           s.distributionManifest.Defaults.Theme,
		"defaultBackgroundColor": background,
		"defaultWallpaperId":     s.distributionDefaultWallpaper(),
	}, nil
}

func (s *Server) distributionBranding() map[string]any {
	return map[string]any{
		"productName":            s.distributionManifest.Branding.ProductName,
		"organizationName":       "",
		"organizationLogoUrl":    "",
		"accentColor":            s.distributionManifest.Branding.AccentColor,
		"logoUrl":                distributionAssetPrefix + s.distributionManifest.Branding.Logo,
		"iconUrl":                distributionAssetPrefix + s.distributionManifest.Branding.Icon,
		"defaultTheme":           s.distributionManifest.Defaults.Theme,
		"defaultBackgroundColor": s.distributionManifest.Defaults.BackgroundColor,
		"defaultWallpaperId":     s.distributionDefaultWallpaper(),
	}
}
