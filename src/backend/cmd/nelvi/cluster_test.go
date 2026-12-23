package main

import (
	"reflect"
	"testing"

	"nelvi/internal/cluster"
)

func TestNormalizedNodeKindPreservesFileService(t *testing.T) {
	if got := normalizedNodeKind(" FILE-SERVICE "); got != cluster.NodeFileService {
		t.Fatalf("normalizedNodeKind(file-service) = %q", got)
	}
}

func TestFileServiceCapabilitiesAreDataPlaneOnly(t *testing.T) {
	want := []string{"file-data-plane"}
	if got := nodeCapabilities(cluster.NodeFileService); !reflect.DeepEqual(got, want) {
		t.Fatalf("file-service capabilities = %#v, want %#v", got, want)
	}
}

func TestCoreCapabilitiesDoNotClaimFileDataPlane(t *testing.T) {
	for _, capability := range nodeCapabilities(cluster.NodeCore) {
		if capability == "file-data-plane" {
			t.Fatal("core must not advertise file-data-plane after RC6 split")
		}
	}
}
