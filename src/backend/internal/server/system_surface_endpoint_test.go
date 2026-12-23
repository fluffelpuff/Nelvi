package server

import "testing"

func TestPrivateSystemSurfaceURLCannotBecomeArbitraryProxy(t *testing.T) {
	valid, ok := privateSystemSurfaceURL("nelvi-service-editor-abc123", "nelvi-svc-net-editor-abc123", 8080)
	if !ok || valid.String() != "http://nelvi-service-editor-abc123:8080" {
		t.Fatalf("managed service route rejected: %v %v", valid, ok)
	}
	for _, test := range []struct {
		name, network string
		port          uint64
	}{
		{"127.0.0.1", "nelvi-svc-net-editor", 8080},
		{"example.org", "nelvi-svc-net-editor", 8080},
		{"nelvi-service-editor.attacker.example", "wrong-network", 8080},
		{"nelvi-service-editor", "nelvi-svc-net-editor", 80},
		{"nelvi-service-editor", "nelvi-svc-net-editor", 65536},
		{"nelvi-service-editor@evil", "nelvi-svc-net-editor", 8080},
	} {
		if _, ok := privateSystemSurfaceURL(test.name, test.network, test.port); ok {
			t.Errorf("unsafe target allowed: %+v", test)
		}
	}
}
