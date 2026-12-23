package server

import (
	"context"
	"errors"
	"strings"
	"time"

	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

type notificationCreateContext struct {
	OrganizationID string
	UserID         string
	BundleID       string
	ComponentID    string
	Title          string
	Body           string
	Tone           string
}

func (s *Server) createNotifications(ctx context.Context, input notificationCreateContext) ([]store.NotificationRecord, error) {
	recipients := []struct{ userID, organizationID string }{}
	seen := map[string]bool{}
	add := func(userID, orgID string) error {
		userID, orgID = strings.TrimSpace(userID), strings.TrimSpace(orgID)
		if userID == "" || seen[userID+"\x00"+orgID] {
			return nil
		}
		user, ok, err := s.store.UserByID(ctx, userID)
		if err != nil {
			return err
		}
		if !ok || !user.Enabled {
			return nil
		}
		seen[userID+"\x00"+orgID] = true
		recipients = append(recipients, struct{ userID, organizationID string }{userID, orgID})
		return nil
	}
	if strings.TrimSpace(input.UserID) != "" {
		if err := add(input.UserID, input.OrganizationID); err != nil {
			return nil, err
		}
	} else if strings.TrimSpace(input.OrganizationID) != "" {
		memberships, err := s.store.ListOrganizationAssignments(ctx, input.OrganizationID)
		if err != nil {
			return nil, err
		}
		for _, membership := range memberships {
			if membership.Enabled {
				if err := add(membership.UserID, input.OrganizationID); err != nil {
					return nil, err
				}
			}
		}
	} else {
		users, err := s.store.ListUsers(ctx)
		if err != nil {
			return nil, err
		}
		for _, user := range users {
			if user.Enabled {
				if err := add(user.ID, ""); err != nil {
					return nil, err
				}
			}
		}
	}
	if len(recipients) == 0 {
		return nil, errors.New("notification has no eligible recipients")
	}
	out := make([]store.NotificationRecord, 0, len(recipients))
	for _, recipient := range recipients {
		item, err := s.store.CreateNotification(ctx, store.CreateNotificationInput{OrganizationID: recipient.organizationID, UserID: recipient.userID, BundleID: input.BundleID, ComponentID: input.ComponentID, Title: input.Title, Body: input.Body, Tone: input.Tone})
		if errors.Is(err, store.ErrNotificationDisabled) {
			continue
		}
		if err != nil {
			return nil, err
		}
		data := notificationView(item)
		if _, err := s.publishEventContext(ctx, "notification-event-"+item.ID, "nelvi.notification.created", recipient.organizationID, data); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, nil
}

func notificationView(item store.NotificationRecord) map[string]any {
	out := map[string]any{"id": item.ID, "userId": item.UserID, "title": item.Title, "body": item.Body, "tone": item.Tone, "createdAt": item.CreatedAt}
	if item.OrganizationID != "" {
		out["organizationId"] = item.OrganizationID
	}
	if item.BundleID != "" {
		out["bundleId"] = item.BundleID
	}
	if item.ComponentID != "" {
		out["componentId"] = item.ComponentID
	}
	if !item.ReadAt.IsZero() {
		out["readAt"] = item.ReadAt
	}
	return out
}

func (s *Server) dispatchNotifications(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	request := rc.request
	switch request.Method {
	case "notifications.list":
		var input struct {
			Limit      int    `json:"limit"`
			UnreadOnly bool   `json:"unreadOnly"`
			Before     string `json:"before"`
		}
		if len(request.Params) > 0 {
			if err := decode(request.Params, &input); err != nil {
				return immediate(invalidParams(request.ID, err)), true
			}
		}
		items, nextCursor, unread, err := s.store.ListNotificationPage(rc, user.ID, user.OrganizationID, input.Limit, input.UnreadOnly, input.Before)
		if err != nil {
			return immediate(stateFailure(request.ID, err)), true
		}
		views := make([]map[string]any, 0, len(items))
		for _, item := range items {
			views = append(views, notificationView(item))
		}
		return immediate(protocol.OK(request.ID, map[string]any{"notifications": views, "unread": unread, "nextCursor": nextCursor})), true
	case "notifications.preferences.list":
		preferences, err := s.store.ListNotificationPreferences(rc, user.ID)
		if err != nil {
			return immediate(stateFailure(request.ID, err)), true
		}
		return immediate(protocol.OK(request.ID, map[string]any{"preferences": preferences})), true
	case "notifications.preferences.set":
		var input struct {
			BundleID string `json:"bundleId"`
			Enabled  *bool  `json:"enabled"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		if input.Enabled == nil {
			return immediate(invalidParams(request.ID, errors.New("enabled is required"))), true
		}
		if err := s.store.SetNotificationPreference(rc.Context, user.ID, input.BundleID, *input.Enabled); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		return immediate(protocol.OK(request.ID, map[string]any{"bundleId": input.BundleID, "enabled": *input.Enabled})), true
	case "notifications.read":
		var input struct {
			ID string `json:"id"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		item, err := s.store.MarkNotificationRead(rc.Context, input.ID, user.ID, time.Now().UTC())
		if err != nil {
			return immediate(notFound(request.ID, "NOTIFICATION_NOT_FOUND", "Benachrichtigung wurde nicht gefunden.")), true
		}
		return immediate(protocol.OK(request.ID, map[string]any{"notification": notificationView(item)})), true
	case "notifications.read-all":
		count, err := s.store.MarkAllNotificationsRead(rc.Context, user.ID, user.OrganizationID, time.Now().UTC())
		if err != nil {
			return immediate(applicationError(request.ID, "NOTIFICATIONS_UPDATE_FAILED", err)), true
		}
		return immediate(protocol.OK(request.ID, map[string]any{"updated": count})), true
	case "notifications.dismiss":
		var input struct {
			ID string `json:"id"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		if err := s.store.DismissNotification(rc.Context, input.ID, user.ID); err != nil {
			return immediate(notFound(request.ID, "NOTIFICATION_NOT_FOUND", "Benachrichtigung wurde nicht gefunden.")), true
		}
		return immediate(protocol.OK(request.ID, map[string]any{"dismissed": true})), true
	}
	return dispatchResult{}, false
}
