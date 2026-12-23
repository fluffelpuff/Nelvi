package store

import (
	"context"
	"errors"
	"nelvi/internal/statebackend"
	"testing"
)

// A valid lookup may legitimately return an empty result. It must not turn a
// failed authority check into that result, even if the revision is unchanged.
func TestS1fSystemReadContracts(t *testing.T) {
	ctx := context.Background()
	backend := &coordinatedMemoryBackend{}
	s, _, err := OpenWithBackend(backend, "", "admin", "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	org := DefaultOrganizationID
	user, ok, err := s.Authenticate(ctx, "admin", "0123456789abcdef")
	if err != nil || !ok {
		t.Fatalf("authentication: %v", err)
	}
	tests := []struct {
		name string
		read func(context.Context) error
	}{
		{"ListAddonAudit", func(c context.Context) error { _, e := s.ListAddonAudit(c, 10); return e }},
		{"ListAddonAuditForOrganization", func(c context.Context) error { _, e := s.ListAddonAuditForOrganization(c, org, 10); return e }},
		{"AddonAuditCount", func(c context.Context) error { _, e := s.AddonAuditCount(c); return e }},
		{"AddonAuditCountForOrganization", func(c context.Context) error { _, e := s.AddonAuditCountForOrganization(c, org); return e }},
		{"ListBundleAudit", func(c context.Context) error { _, e := s.ListBundleAudit(c, 10); return e }},
		{"ListBundleAuditForOrganization", func(c context.Context) error { _, e := s.ListBundleAuditForOrganization(c, org, 10); return e }},
		{"BundleAuditCount", func(c context.Context) error { _, e := s.BundleAuditCount(c); return e }},
		{"BundleAuditCountForOrganization", func(c context.Context) error { _, e := s.BundleAuditCountForOrganization(c, org); return e }},
		{"ListCommandAudit", func(c context.Context) error { _, e := s.ListCommandAudit(c, 10); return e }},
		{"ListCommandAuditForOrganization", func(c context.Context) error { _, e := s.ListCommandAuditForOrganization(c, org, 10); return e }},
		{"CommandAuditCount", func(c context.Context) error { _, e := s.CommandAuditCount(c); return e }},
		{"CommandAuditCountForOrganization", func(c context.Context) error { _, e := s.CommandAuditCountForOrganization(c, org); return e }},
		{"ListNetworkAudit", func(c context.Context) error { _, e := s.ListNetworkAudit(c, 10); return e }},
		{"ListNetworkAuditForOrganization", func(c context.Context) error { _, e := s.ListNetworkAuditForOrganization(c, org, 10); return e }},
		{"NetworkAuditCount", func(c context.Context) error { _, e := s.NetworkAuditCount(c); return e }},
		{"NetworkAuditCountForOrganization", func(c context.Context) error { _, e := s.NetworkAuditCountForOrganization(c, org); return e }},
		{"ListComposeDomains", func(c context.Context) error { _, e := s.ListComposeDomains(c, org, "missing"); return e }},
		{"ResolveComposeHost", func(c context.Context) error { _, _, e := s.ResolveComposeHost(c, "example.org"); return e }},
		{"PublicComposePageByHost", func(c context.Context) error { _, _, e := s.PublicComposePageByHost(c, "example.org", "/"); return e }},
		{"ResolvePublishedComposeApp", func(c context.Context) error {
			_, _, _, e := s.ResolvePublishedComposeApp(c, "example.org", "/", "0")
			return e
		}},
		{"ResolvePublishedComposeAppPolicy", func(c context.Context) error {
			_, _, _, _, e := s.ResolvePublishedComposeAppPolicy(c, "example.org", "/", "0")
			return e
		}},
		{"ResolvePublishedComposeAppAdmission", func(c context.Context) error {
			_, _, _, _, _, e := s.ResolvePublishedComposeAppAdmission(c, "example.org", "/", "0")
			return e
		}},
		{"ListComposeSites", func(c context.Context) error { _, e := s.ListComposeSites(c, org); return e }},
		{"ComposeSiteByID", func(c context.Context) error { _, _, e := s.ComposeSiteByID(c, "missing"); return e }},
		{"ListComposePages", func(c context.Context) error { _, e := s.ListComposePages(c, org, "missing"); return e }},
		{"ComposePageByID", func(c context.Context) error { _, _, e := s.ComposePageByID(c, org, "missing", "missing"); return e }},
		{"ListComposePageRevisions", func(c context.Context) error {
			_, e := s.ListComposePageRevisions(c, org, "missing", "missing")
			return e
		}},
		{"ListComposeTemplateLibraries", func(c context.Context) error { _, e := s.ListComposeTemplateLibraries(c, org); return e }},
		{"Entity", func(c context.Context) error { _, _, e := s.Entity(c, "example.item", "missing"); return e }},
		{"EntityForOrganization", func(c context.Context) error {
			_, _, e := s.EntityForOrganization(c, org, "example.item", "missing")
			return e
		}},
		{"ListEntities", func(c context.Context) error { _, e := s.ListEntities(c, "example.item"); return e }},
		{"ListEntitiesForOrganization", func(c context.Context) error { _, e := s.ListEntitiesForOrganization(c, org, "example.item"); return e }},
		{"EntityCounts", func(c context.Context) error { _, e := s.EntityCounts(c); return e }},
		{"ListNotifications", func(c context.Context) error { _, e := s.ListNotifications(c, user.ID, org, 10, false); return e }},
		{"NotificationsEnabled", func(c context.Context) error { _, e := s.NotificationsEnabled(c, user.ID, "example.bundle"); return e }},
		{"ListNotificationPreferences", func(c context.Context) error { _, e := s.ListNotificationPreferences(c, user.ID); return e }},
		{"ListNotificationPage", func(c context.Context) error {
			_, _, _, e := s.ListNotificationPage(c, user.ID, org, 10, false, "")
			return e
		}},
		{"PendingOutbox", func(c context.Context) error { _, e := s.PendingOutbox(c, 10); return e }},
		{"ReliabilityCounts", func(c context.Context) error { _, _, e := s.ReliabilityCounts(c); return e }},
		{"WorkerJob", func(c context.Context) error { _, _, e := s.WorkerJob(c, "missing"); return e }},
		{"WorkerJobForOrganization", func(c context.Context) error { _, _, e := s.WorkerJobForOrganization(c, org, "missing"); return e }},
		{"ListWorkerJobs", func(c context.Context) error { _, e := s.ListWorkerJobs(c, 10, ""); return e }},
		{"ListWorkerJobsForOrganization", func(c context.Context) error { _, e := s.ListWorkerJobsForOrganization(c, org, 10, ""); return e }},
		{"WorkerCounts", func(c context.Context) error { _, e := s.WorkerCounts(c); return e }},
		{"Setting", func(c context.Context) error {
			_, _, e := s.Setting(c, SettingScopeUser, user.ID, "ui", "theme")
			return e
		}},
		{"ListSettings", func(c context.Context) error { _, e := s.ListSettings(c, SettingScopeUser, user.ID, "ui"); return e }},
		{"Settings", func(c context.Context) error { _, e := s.Settings(c, user.ID); return e }},
		{"SettingsWithDefaults", func(c context.Context) error {
			_, e := s.SettingsWithDefaults(c, user.ID, "system", "#3157c8")
			return e
		}},
		{"WorkerCountsForOrganization", func(c context.Context) error { _, e := s.WorkerCountsForOrganization(c, org); return e }},
	}
	rev := backend.rev
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if e := tc.read(ctx); e != nil {
				t.Fatalf("initial: %v", e)
			}
			backend.failRead = true
			e := tc.read(ctx)
			backend.failRead = false
			if !errors.Is(e, statebackend.ErrUnavailable) {
				t.Fatalf("authority failure: %v", e)
			}
			if e := tc.read(ctx); e != nil {
				t.Fatalf("recovery: %v", e)
			}
			canceled, cancel := context.WithCancel(ctx)
			cancel()
			if e := tc.read(canceled); !errors.Is(e, context.Canceled) {
				t.Fatalf("cancel: %v", e)
			}
			if backend.rev != rev {
				t.Fatal("read modified durable revision")
			}
		})
	}
}
