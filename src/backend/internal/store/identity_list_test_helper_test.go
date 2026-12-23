package store

import (
	"context"
	"testing"
)

func mustListUsers(t testing.TB, repo interface {
	ListUsers(context.Context) ([]PublicUser, error)
}) []PublicUser {
	t.Helper()
	users, err := repo.ListUsers(context.Background())
	if err != nil {
		t.Fatalf("ListUsers: %v", err)
	}
	return users
}
