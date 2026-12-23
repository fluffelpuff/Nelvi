package redisclient

import "testing"

func TestParseURL(t *testing.T) {
	h, p, u, pw, db, err := ParseURL("redis://user:pass@example.test:6380/3")
	if err != nil {
		t.Fatal(err)
	}
	if h != "example.test" || p != 6380 || u != "user" || pw != "pass" || db != 3 {
		t.Fatalf("unexpected parse: %s %d %s %s %d", h, p, u, pw, db)
	}
}
func TestRejectTLSUntilSupported(t *testing.T) {
	if _, _, _, _, _, err := ParseURL("rediss://example.test:6380/0"); err == nil {
		t.Fatal("expected rediss rejection")
	}
}
