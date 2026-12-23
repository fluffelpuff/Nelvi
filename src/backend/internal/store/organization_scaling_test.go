package store

import (
	"context"
	"fmt"
	"math/rand"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// This is the pre-optimization behavior kept only as a reference oracle.
// In particular, disabled intermediate nodes do not break ancestry, and
// depth/name ordering must not depend on the original slice order.
func legacyUserOrganizations(t testing.TB, s *Store, userID string) []Organization {
	if err := s.mu.AcquireRead(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer s.mu.RUnlock()
	assignment, ok := s.organizationAssignmentLocked(userID)
	if !ok || !assignment.Enabled {
		return nil
	}
	var out []Organization
	for _, org := range s.data.Organizations {
		if org.Enabled && s.organizationInSubtreeLocked(org.ID, assignment.OrganizationID) {
			out = append(out, org)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		di, dj := organizationDepthLocked(s.data.Organizations, out[i].ID), organizationDepthLocked(s.data.Organizations, out[j].ID)
		if di == dj {
			return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
		}
		return di < dj
	})
	return out
}

func seededOrganizations(t testing.TB, size int, pattern string) *Store {
	t.Helper()
	s, _, err := Open(t.TempDir(), "admin", "AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewSource(1024))
	orgs := make([]Organization, 0, size+3)
	// Insert in intentionally non-topological order below.
	for i := 0; i < size; i++ {
		parent := DefaultOrganizationID
		switch pattern {
		case "deep":
			if i > 0 {
				parent = fmt.Sprintf("org-%05d", i-1)
			}
		case "wide":
			if i > 0 {
				parent = fmt.Sprintf("org-%05d", (i-1)/5)
			}
		case "mixed":
			if i > 0 {
				parent = fmt.Sprintf("org-%05d", rng.Intn(i))
			}
		}
		orgs = append(orgs, Organization{ID: fmt.Sprintf("org-%05d", i), Name: fmt.Sprintf("Org %05d", size-i), ParentOrganizationID: parent, Enabled: i%29 != 0})
	}
	rng.Shuffle(len(orgs), func(i, j int) { orgs[i], orgs[j] = orgs[j], orgs[i] })
	if err := s.mu.AcquireWrite(context.Background()); err != nil {
		panic(err)
	}
	s.data.Organizations = append(s.data.Organizations, orgs...)
	s.data.OrganizationAssignments = []OrganizationAssignment{{UserID: "load-user", OrganizationID: DefaultOrganizationID, Enabled: true}}
	s.mu.Unlock()
	return s
}

func TestOrganizationIndexMatchesLegacyRulesAtScale(t *testing.T) {
	for _, size := range []int{1, 48, 180} {
		for _, pattern := range []string{"deep", "wide", "mixed"} {
			t.Run(fmt.Sprintf("%s-%d", pattern, size), func(t *testing.T) {
				s := seededOrganizations(t, size, pattern)
				want := legacyUserOrganizations(t, s, "load-user")
				got := mustListUserOrganizationsRead(t, s, "load-user")
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("access/order regression: got %d orgs, want %d", len(got), len(want))
				}
				if gotCount := mustOrganizationDescendantCountRead(t, s, DefaultOrganizationID); gotCount != size {
					t.Fatalf("descendants=%d, want %d", gotCount, size)
				}
				// Tenant isolation and disabled filtering also hold for large trees.
				if err := s.mu.AcquireWrite(context.Background()); err != nil {
					panic(err)
				}
				s.data.OrganizationAssignments[0].OrganizationID = "org-00001"
				s.mu.Unlock()
				got = mustListUserOrganizationsRead(t, s, "load-user")
				want = legacyUserOrganizations(t, s, "load-user")
				if !reflect.DeepEqual(got, want) {
					t.Fatal("subtree isolation/order differs after reassignment")
				}
			})
		}
	}
}

func TestOrganizationIndexLegacyCorruptionHandling(t *testing.T) {
	orgs := []Organization{
		{ID: "a", ParentOrganizationID: "b", Enabled: true, Name: "A"},
		{ID: "b", ParentOrganizationID: "a", Enabled: true, Name: "B"},
		{ID: "c", ParentOrganizationID: "missing", Enabled: true, Name: "C"},
		{ID: "d", ParentOrganizationID: "c", Enabled: true, Name: "D"},
	}
	h := newOrganizationHierarchy(orgs)
	for _, org := range orgs {
		if got, want := h.depth(org.ID), organizationDepthLocked(orgs, org.ID); got != want {
			t.Fatalf("%s: depth %d != %d", org.ID, got, want)
		}
	}
	s := seededOrganizations(t, 3, "wide")
	if err := s.mu.AcquireWrite(context.Background()); err != nil {
		panic(err)
	}
	s.data.Organizations = orgs
	s.data.OrganizationAssignments[0].OrganizationID = "missing"
	s.mu.Unlock()
	if got, want := mustListUserOrganizationsRead(t, s, "load-user"), legacyUserOrganizations(t, s, "load-user"); !reflect.DeepEqual(got, want) {
		t.Fatalf("missing ancestor behavior mismatch: got=%+v want=%+v", got, want)
	}
	if got := mustOrganizationDescendantCountRead(t, s, "missing"); got != 2 {
		t.Fatalf("missing ancestor count=%d want 2", got)
	}
	if err := s.mu.AcquireWrite(context.Background()); err != nil {
		panic(err)
	}
	s.data.OrganizationAssignments[0].OrganizationID = "a"
	s.mu.Unlock()
	if got, want := mustListUserOrganizationsRead(t, s, "load-user"), legacyUserOrganizations(t, s, "load-user"); !reflect.DeepEqual(got, want) {
		t.Fatalf("cycle ancestry mismatch: got=%+v want=%+v", got, want)
	}
}

func BenchmarkOrganizationList(b *testing.B) {
	for _, size := range []int{100, 1000, 3000} {
		for _, pattern := range []string{"deep", "wide"} {
			b.Run(fmt.Sprintf("%s/%d/optimized", pattern, size), func(b *testing.B) {
				s := seededOrganizations(b, size, pattern)
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					_ = mustListUserOrganizationsRead(b, s, "load-user")
				}
			})
			// Bound the very expensive old baseline to 1000 entities for predictable CI.
			if size <= 100 {
				b.Run(fmt.Sprintf("%s/%d/legacy", pattern, size), func(b *testing.B) {
					s := seededOrganizations(b, size, pattern)
					b.ReportAllocs()
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						_ = legacyUserOrganizations(b, s, "load-user")
					}
				})
			}
		}
	}
}
