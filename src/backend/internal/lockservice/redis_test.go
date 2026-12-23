package lockservice

import "testing"

func TestRandomLockTokensDiffer(t *testing.T) {
	a, err := randomLockToken()
	if err != nil {
		t.Fatal(err)
	}
	b, err := randomLockToken()
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Fatal("lock tokens must be unique")
	}
}
