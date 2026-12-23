package store

import (
	"context"
	"errors"
	"nelvi/internal/statebackend"
	"testing"
)

func TestOrganizationReadContractsRecoverAfterAuthorityLoss(t *testing.T) {
	ctx := context.Background()
	backend := &coordinatedMemoryBackend{}
	s, _, err := OpenWithBackend(backend, "", "admin", "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	admin, ok, err := s.Authenticate(ctx, "admin", "0123456789abcdef")
	if err != nil || !ok {
		t.Fatalf("admin: %v", err)
	}
	root := DefaultOrganizationID
	admin, ok, err = s.ContextualUser(ctx, admin.ID, root)
	if err != nil || !ok {
		t.Fatalf("admin context: %v", err)
	}
	child, err := s.CreateOrganizationUnder(context.Background(), "Child", "child", root)
	if err != nil {
		t.Fatal(err)
	}
	domain, err := s.EnsureInstallationWorkspaceDomain(context.Background(), "workspace.example.org")
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.AssignOrganizationBundle(context.Background(), root, "installation-test", "test.bundle", true)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		read func(context.Context) (bool, error)
	}{
		{"workspace host", func(c context.Context) (bool, error) {
			v, ok, e := s.WorkspaceDomainByHost(c, domain.Hostname)
			return ok && v.ID == domain.ID, e
		}},
		{"managed host", func(c context.Context) (bool, error) {
			v, ok, e := s.ManagedDomainByHost(c, domain.Hostname)
			return ok && v.ID == domain.ID, e
		}},
		{"domain ID", func(c context.Context) (bool, error) {
			v, ok, e := s.WorkspaceDomainByID(c, domain.ID)
			return ok && v.ID == domain.ID, e
		}},
		{"domains", func(c context.Context) (bool, error) { v, e := s.ListWorkspaceDomains(c); return len(v) == 1, e }},
		{"login domains", func(c context.Context) (bool, error) { v, e := s.ListWorkspaceLoginDomains(c); return len(v) == 1, e }},
		{"delegations", func(c context.Context) (bool, error) {
			v, e := s.ListWorkspaceDomainDelegations(c)
			return len(v) == 0, e
		}},
		{"effective delegation", func(c context.Context) (bool, error) {
			v, e := s.DomainDelegationEffective(c, root)
			return v.OrganizationID == root, e
		}},
		{"compose domains", func(c context.Context) (bool, error) {
			_, e := s.ListComposeAvailableDomains(c, admin.ID, root)
			return true, e
		}},
		{"managed domain availability", func(c context.Context) (bool, error) {
			_, e := s.ManagedDomainAvailableToOrganization(c, domain.ID, root)
			return true, e
		}},
		{"domain allows", func(c context.Context) (bool, error) { return s.WorkspaceDomainAllowsOrganization(c, domain, root) }},
		{"last root domain", func(c context.Context) (bool, error) {
			v, e := s.CanDisableLastRootDomain(c, domain.ID, nil)
			return !v, e
		}},
		{"organization by id", func(c context.Context) (bool, error) {
			v, ok, e := s.OrganizationByID(c, child.ID)
			return ok && v.ID == child.ID, e
		}},
		{"organization subtree", func(c context.Context) (bool, error) { return s.OrganizationInSubtree(c, child.ID, root) }},
		{"organization assignment", func(c context.Context) (bool, error) {
			v, ok, e := s.OrganizationAssignment(c, admin.ID)
			return ok && v.OrganizationID == root, e
		}},
		{"organization access", func(c context.Context) (bool, error) {
			v, ok, e := s.CanAccessOrganization(c, admin.ID, child.ID)
			return ok && v.OrganizationID == root, e
		}},
		{"bundle allowed", func(c context.Context) (bool, error) { return s.OrganizationBundleAllowed(c, root, "test.bundle") }},
		{"app audience", func(c context.Context) (bool, error) { return s.OrganizationAppAllowedForUser(c, admin, "test.bundle") }},
		{"children", func(c context.Context) (bool, error) {
			v, e := s.ListOrganizationChildren(c, root)
			return len(v) == 1 && v[0].ID == child.ID, e
		}},
		{"migration report", func(c context.Context) (bool, error) { _, e := s.OrganizationMigrationReport(c); return true, e }},
		{"user organizations", func(c context.Context) (bool, error) {
			v, e := s.ListUserOrganizations(c, admin.ID)
			return len(v) > 0, e
		}},
		{"contextual user", func(c context.Context) (bool, error) {
			v, ok, e := s.ContextualUser(c, admin.ID, root)
			return ok && v.ID == admin.ID, e
		}},
		{"organizations", func(c context.Context) (bool, error) { v, e := s.ListOrganizations(c); return len(v) >= 2, e }},
		{"path", func(c context.Context) (bool, error) {
			v, e := s.OrganizationPath(c, child.ID)
			return len(v) == 2 && v[1].ID == child.ID, e
		}},
		{"descendants", func(c context.Context) (bool, error) {
			v, e := s.OrganizationDescendantCount(c, root)
			return v == 1, e
		}},
		{"assignments", func(c context.Context) (bool, error) {
			v, e := s.ListOrganizationAssignments(c, root)
			return len(v) > 0, e
		}},
		{"groups", func(c context.Context) (bool, error) { _, e := s.ListOrganizationGroups(c, root); return true, e }},
		{"bundles", func(c context.Context) (bool, error) {
			v, e := s.ListOrganizationBundles(c, root)
			return len(v) == 1, e
		}},
		{"all bundles", func(c context.Context) (bool, error) { v, e := s.ListAllOrganizationBundles(c); return len(v) == 1, e }},
	}
	revision := backend.rev
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if valid, e := tc.read(ctx); e != nil || !valid {
				t.Fatalf("initial: valid=%v err=%v", valid, e)
			}
			backend.failRead = true
			_, e := tc.read(ctx)
			backend.failRead = false
			if !errors.Is(e, statebackend.ErrUnavailable) {
				t.Fatalf("failure not propagated: %v", e)
			}
			if valid, e := tc.read(ctx); e != nil || !valid {
				t.Fatalf("recovery: valid=%v err=%v", valid, e)
			}
			cancelled, cancel := context.WithCancel(ctx)
			cancel()
			if _, e := tc.read(cancelled); !errors.Is(e, context.Canceled) {
				t.Fatalf("cancellation: %v", e)
			}
			if backend.rev != revision {
				t.Fatal("read modified durable state")
			}
		})
	}
}
