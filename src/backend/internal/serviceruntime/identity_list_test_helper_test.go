package serviceruntime

import (
	"context"
	"nelvi/internal/store"
	"testing"
)

func mustListUsers(t testing.TB, repo interface {
	ListUsers(context.Context) ([]store.PublicUser, error)
}) []store.PublicUser {
	t.Helper()
	users, err := repo.ListUsers(context.Background())
	if err != nil {
		t.Fatalf("ListUsers: %v", err)
	}
	return users
}
