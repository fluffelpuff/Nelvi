package server

import "testing"

func TestSafeModeMethodAllowlist(t *testing.T) {
	for _, method := range []string{"system.info", "system.recovery", "organizations.list", "files.list", "secrets.list"} {
		if !safeModeMethodAllowed(method) {
			t.Fatalf("expected %s allowed", method)
		}
	}
	for _, method := range []string{"users.create", "files.delete", "secrets.rotate", "bundles.install", "jobs.retry"} {
		if safeModeMethodAllowed(method) {
			t.Fatalf("expected %s blocked", method)
		}
	}
}
