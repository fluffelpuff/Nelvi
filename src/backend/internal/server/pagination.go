package server

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
)

const (
	defaultListLimit = 100
	maxListLimit     = 500
)

type listQuery struct {
	Limit          int    `json:"limit"`
	Cursor         string `json:"cursor"`
	Query          string `json:"query"`
	OrganizationID string `json:"organizationId"`
}

type pageInfo struct {
	NextCursor string `json:"nextCursor,omitempty"`
	HasMore    bool   `json:"hasMore"`
}

type listPage[T any] struct {
	Items []T      `json:"items"`
	Page  pageInfo `json:"page"`
}

type cursorPayload struct {
	Version int `json:"v"`
	Offset  int `json:"o"`
}

func paginate[T any](items []T, limit int, cursor string) (listPage[T], error) {
	if limit == 0 {
		limit = defaultListLimit
	}
	if limit < 1 || limit > maxListLimit {
		return listPage[T]{}, fmt.Errorf("limit muss zwischen 1 und %d liegen", maxListLimit)
	}
	offset, err := decodeListCursor(cursor)
	if err != nil {
		return listPage[T]{}, err
	}
	if offset > len(items) {
		return listPage[T]{}, fmt.Errorf("cursor liegt außerhalb der aktuellen Ergebnismenge")
	}
	end := offset + limit
	if end > len(items) {
		end = len(items)
	}
	page := listPage[T]{Items: append([]T(nil), items[offset:end]...)}
	if end < len(items) {
		page.Page.HasMore = true
		page.Page.NextCursor = encodeListCursor(end)
	}
	return page, nil
}

func encodeListCursor(offset int) string {
	payload, _ := json.Marshal(cursorPayload{Version: 1, Offset: offset})
	return base64.RawURLEncoding.EncodeToString(payload)
}

func decodeListCursor(cursor string) (int, error) {
	cursor = strings.TrimSpace(cursor)
	if cursor == "" {
		return 0, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return 0, fmt.Errorf("cursor ist ungültig")
	}
	var payload cursorPayload
	if err := json.Unmarshal(raw, &payload); err != nil || payload.Version != 1 || payload.Offset < 0 {
		return 0, fmt.Errorf("cursor ist ungültig")
	}
	return payload.Offset, nil
}

func matchesListQuery(query string, values ...string) bool {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return true
	}
	for _, value := range values {
		if strings.Contains(strings.ToLower(value), query) {
			return true
		}
	}
	return false
}
