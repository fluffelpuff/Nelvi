package server

import (
	"nelvi/internal/authz"

	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

const unsplashUTMSource = "nelvi_workspace"

type unsplashPhoto struct {
	ID             string `json:"id"`
	Width          int    `json:"width"`
	Height         int    `json:"height"`
	Color          string `json:"color"`
	Description    string `json:"description"`
	AltDescription string `json:"alt_description"`
	URLs           struct {
		Regular string `json:"regular"`
		Small   string `json:"small"`
		Thumb   string `json:"thumb"`
	} `json:"urls"`
	Links struct {
		HTML             string `json:"html"`
		DownloadLocation string `json:"download_location"`
	} `json:"links"`
	User struct {
		Name  string `json:"name"`
		Links struct {
			HTML string `json:"html"`
		} `json:"links"`
	} `json:"user"`
}

type unsplashSearchResponse struct {
	Total      int             `json:"total"`
	TotalPages int             `json:"total_pages"`
	Results    []unsplashPhoto `json:"results"`
}

func (s *Server) dispatchUnsplashWallpapers(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	request := rc.request
	switch request.Method {
	case "wallpapers.unsplash.status":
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
		return immediate(protocol.OK(request.ID, map[string]any{"enabled": strings.TrimSpace(s.cfg.UnsplashAccessKey) != ""})), true
	case "wallpapers.unsplash.search":
		permissionAuthority2, permissionAuthorityErr2 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr2 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr2)), true
		}
		if !permissionAuthority2.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority2.User
		if !authz.DecideSnapshot(permissionAuthority2, "nelvi.settings.read").Allowed {
			return immediate(permissionDenied(request.ID, "nelvi.settings.read")), true
		}
		var input struct {
			Query   string `json:"query"`
			Page    int    `json:"page"`
			PerPage int    `json:"perPage"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		if input.Page <= 0 {
			input.Page = 1
		}
		if input.Page > 50 {
			input.Page = 50
		}
		if input.PerPage <= 0 {
			input.PerPage = 18
		}
		if input.PerPage > 24 {
			input.PerPage = 24
		}
		photos, total, totalPages, err := s.unsplashSearch(rc.Context, strings.TrimSpace(input.Query), input.Page, input.PerPage)
		if err != nil {
			return immediate(applicationError(request.ID, "UNSPLASH_UNAVAILABLE", err)), true
		}
		items := make([]map[string]any, 0, len(photos))
		for _, photo := range photos {
			items = append(items, unsplashPhotoPayload(photo))
		}
		return immediate(protocol.OK(request.ID, map[string]any{"items": items, "total": total, "totalPages": totalPages, "page": input.Page})), true
	case "wallpapers.unsplash.select":
		permissionAuthority3, permissionAuthorityErr3 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr3 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr3)), true
		}
		if !permissionAuthority3.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority3.User
		if !authz.DecideSnapshot(permissionAuthority3, "nelvi.settings.write").Allowed {
			return immediate(permissionDenied(request.ID, "nelvi.settings.write")), true
		}
		var input struct {
			PhotoID string `json:"photoId"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		photoID := strings.TrimSpace(input.PhotoID)
		if photoID == "" || len(photoID) > 128 {
			return immediate(invalidParams(request.ID, errors.New("photoId is required"))), true
		}
		photo, err := s.unsplashPhoto(rc.Context, photoID)
		if err != nil {
			return immediate(applicationError(request.ID, "UNSPLASH_PHOTO_FAILED", err)), true
		}
		if err := s.unsplashTrackDownload(rc.Context, photo.Links.DownloadLocation); err != nil {
			return immediate(applicationError(request.ID, "UNSPLASH_TRACKING_FAILED", err)), true
		}
		external := externalWallpaperFromUnsplash(photo)
		if _, err := s.store.SetSetting(rc.Context, store.SettingScopeUser, user.ID, "ui", "wallpaperexternal", external); err != nil {
			return immediate(applicationError(request.ID, "SETTINGS_WRITE_FAILED", err)), true
		}
		if _, err := s.store.SetSetting(rc.Context, store.SettingScopeUser, user.ID, "ui", "wallpapersource", "unsplash"); err != nil {
			return immediate(applicationError(request.ID, "SETTINGS_WRITE_FAILED", err)), true
		}
		settings, readErr := s.userSettingsFor(rc.Context, user)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		resolved, source, readErr := s.resolveLocaleWithSource(rc.Context, user, requestLocale(request))
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		settings.ResolvedLocale = resolved
		payload, readErr := s.settingsPayloadForUser(rc.Context, user, settings, source)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		return immediate(protocol.OK(request.ID, payload)), true
	default:
		return dispatchResult{}, false
	}
}

func (s *Server) unsplashSearch(ctx context.Context, query string, page, perPage int) ([]unsplashPhoto, int, int, error) {
	if strings.TrimSpace(s.cfg.UnsplashAccessKey) == "" {
		return nil, 0, 0, errors.New("Unsplash is not configured")
	}
	values := url.Values{"page": {strconv.Itoa(page)}, "per_page": {strconv.Itoa(perPage)}, "orientation": {"landscape"}, "content_filter": {"high"}}
	if query == "" {
		values.Set("order_by", "popular")
		var photos []unsplashPhoto
		if err := s.unsplashGet(ctx, "/photos?"+values.Encode(), &photos); err != nil {
			return nil, 0, 0, err
		}
		return photos, len(photos), 1, nil
	}
	values.Set("query", query)
	values.Set("order_by", "relevant")
	var result unsplashSearchResponse
	if err := s.unsplashGet(ctx, "/search/photos?"+values.Encode(), &result); err != nil {
		return nil, 0, 0, err
	}
	return result.Results, result.Total, result.TotalPages, nil
}

func (s *Server) unsplashPhoto(ctx context.Context, id string) (unsplashPhoto, error) {
	var photo unsplashPhoto
	err := s.unsplashGet(ctx, "/photos/"+url.PathEscape(id), &photo)
	return photo, err
}

func (s *Server) unsplashTrackDownload(ctx context.Context, endpoint string) error {
	u, err := url.Parse(strings.TrimSpace(endpoint))
	base, baseErr := url.Parse(strings.TrimSpace(s.cfg.UnsplashAPIURL))
	if err != nil || baseErr != nil || u.Scheme == "" || u.Host == "" || u.Scheme != base.Scheme || !strings.EqualFold(u.Host, base.Host) {
		return errors.New("invalid Unsplash download location")
	}
	return s.unsplashGet(ctx, u.String(), nil)
}

func (s *Server) unsplashGet(ctx context.Context, endpoint string, out any) error {
	if strings.TrimSpace(s.cfg.UnsplashAccessKey) == "" {
		return errors.New("Unsplash is not configured")
	}
	base := strings.TrimRight(strings.TrimSpace(s.cfg.UnsplashAPIURL), "/")
	target := endpoint
	if !strings.HasPrefix(endpoint, "https://") && !strings.HasPrefix(endpoint, "http://") {
		target = base + endpoint
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Client-ID "+s.cfg.UnsplashAccessKey)
	req.Header.Set("Accept-Version", "v1")
	req.Header.Set("User-Agent", "Nelvi/"+version)
	client := &http.Client{Timeout: s.cfg.UnsplashRequestTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("Unsplash API returned %s", resp.Status)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func unsplashPhotoPayload(photo unsplashPhoto) map[string]any {
	description := strings.TrimSpace(photo.AltDescription)
	if description == "" {
		description = strings.TrimSpace(photo.Description)
	}
	return map[string]any{"id": photo.ID, "width": photo.Width, "height": photo.Height, "color": photo.Color, "description": description, "imageUrl": photo.URLs.Regular, "previewUrl": photo.URLs.Small, "thumbUrl": photo.URLs.Thumb, "photographerName": photo.User.Name, "photographerUrl": withUnsplashUTM(photo.User.Links.HTML), "sourceUrl": withUnsplashUTM(photo.Links.HTML)}
}

func externalWallpaperFromUnsplash(photo unsplashPhoto) store.ExternalWallpaper {
	p := unsplashPhotoPayload(photo)
	return store.ExternalWallpaper{Source: "unsplash", PhotoID: photo.ID, ImageURL: p["imageUrl"].(string), PreviewURL: p["previewUrl"].(string), Color: photo.Color, Description: p["description"].(string), PhotographerName: photo.User.Name, PhotographerURL: p["photographerUrl"].(string), SourceURL: p["sourceUrl"].(string)}
}

func withUnsplashUTM(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" {
		return ""
	}
	q := u.Query()
	q.Set("utm_source", unsplashUTMSource)
	q.Set("utm_medium", "referral")
	u.RawQuery = q.Encode()
	return u.String()
}
