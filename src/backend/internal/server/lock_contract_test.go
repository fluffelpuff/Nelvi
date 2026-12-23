package server

import (
	"context"
	"errors"
	"nelvi/internal/lockservice"
	"nelvi/internal/protocol"
	"nelvi/internal/store"
	"testing"
)

type failingCoordinationLock struct{}

func (failingCoordinationLock) Acquire(context.Context, string) (lockservice.Guard, error) {
	return nil, errors.New("lock unavailable")
}
func TestCoreModelLockFailureReturnsRetryableRPCError(t *testing.T) {
	s := &Server{locks: failingCoordinationLock{}}
	rc := &requestContext{Context: context.Background(), request: protocol.Request{ID: "test", Method: "registry.reload"}}
	result, handled := s.dispatchCoreModel(rc, store.PublicUser{})
	if !handled || result.response.OK || result.response.Error == nil || result.response.Error.Code != "LOCK_UNAVAILABLE" || !result.response.Error.Retryable {
		t.Fatalf("unexpected result: %+v", result.response)
	}
}
