package main

import (
	"net/http/httptest"
	"testing"
	"time"

	"nelvi/internal/systemmetrics"
)

func TestAuthorizedRequiresNelviServiceScheme(t *testing.T) {
	const token = "top-secret"
	cases := []struct {
		name   string
		header string
		want   bool
	}{
		{"valid", "NelviService top-secret", true},
		{"bare token", "top-secret", false},
		{"wrong scheme", "Bearer top-secret", false},
		{"wrong token", "NelviService nope", false},
		{"empty", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/v1/snapshot", nil)
			if tc.header != "" {
				req.Header.Set("Authorization", tc.header)
			}
			if got := authorized(req, token); got != tc.want {
				t.Fatalf("authorized()=%v want %v", got, tc.want)
			}
		})
	}
}

func TestSnapshotWithFreshAgesRecomputesCachedAgeWithoutMutatingCache(t *testing.T) {
	now := time.Date(2026, 10, 4, 3, 10, 2, 0, time.UTC)
	original := systemmetrics.Snapshot{
		Available:  true,
		SampledAt:  now.Add(-750 * time.Millisecond),
		Containers: []systemmetrics.Container{{ID: "redis", SampledAt: now.Add(-1250 * time.Millisecond)}},
	}
	got := snapshotWithFreshAges(original, now)
	if got.SampleAgeMs != 750 {
		t.Fatalf("snapshot age=%d want 750", got.SampleAgeMs)
	}
	if len(got.Containers) != 1 || got.Containers[0].SampleAgeMs != 1250 {
		t.Fatalf("container age=%v want 1250", got.Containers)
	}
	if original.SampleAgeMs != 0 || original.Containers[0].SampleAgeMs != 0 {
		t.Fatal("age refresh mutated cached snapshot")
	}
}

func TestStampSnapshotPublishesRuntimeIdentity(t *testing.T) {
	snapshot := systemmetrics.Snapshot{Available: true}
	stampSnapshot(&snapshot)
	if snapshot.SchemaVersion != metricsSchemaVersion {
		t.Fatalf("schemaVersion=%d want %d", snapshot.SchemaVersion, metricsSchemaVersion)
	}
	if snapshot.AgentVersion == "" || snapshot.AgentBuild == "" {
		t.Fatalf("runtime identity missing: version=%q build=%q", snapshot.AgentVersion, snapshot.AgentBuild)
	}
}
