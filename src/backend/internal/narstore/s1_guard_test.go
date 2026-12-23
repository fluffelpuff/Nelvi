package narstore

import (
	"context"
	"errors"
	"nelvi/internal/lockservice"
	"testing"
	"time"
)

func TestS1FinalLostGuardCannotPublishNAR(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := "com.example.s1guard"
	first, err := s.InstallManualWithPrecondition(context.Background(), "test.napp", encodedManualApp(t, id, "1.0.0"), false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	lost := errors.New("test lost installation authority")
	guard := lockservice.NewGuard(context.Background(), func() {}, time.Hour, func(context.Context) error { return lost })
	defer guard.Release()
	if _, err := s.InstallManualWithPrecondition(guard.Context(), "test.napp", encodedManualApp(t, id, "2.0.0"), false, &first.SHA256, nil); !errors.Is(err, lost) {
		t.Fatalf("unexpected result after losing guard: %v", err)
	}
	current, ok, err := s.Get(id)
	if err != nil || !ok || current.SHA256 != first.SHA256 {
		t.Fatalf("lost guard changed current installation: %+v %v", current, err)
	}
}
