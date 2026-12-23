package persistence_test

import (
	"testing"

	"nelvi/internal/persistence"
	"nelvi/internal/store"
)

func TestLocalStoreImplementsRepository(t *testing.T) {
	var _ persistence.Repository = (*store.Store)(nil)
}
