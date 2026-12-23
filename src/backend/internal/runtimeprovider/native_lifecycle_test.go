package runtimeprovider

import (
	"context"
	"errors"
	"testing"
)

func TestNativeRegistryLifecycleLock(t *testing.T) {
	r := NewLocal()
	ctx := context.Background()
	unlock, err := r.LockNativeLifecycle(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.LockNativeLifecycle(ctx); !errors.Is(err, ErrLifecycleBusy) {
		t.Fatal(err)
	}
	unlock()
	unlock, err = r.LockNativeLifecycle(ctx)
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = r.LockNativeLifecycle(cancelled); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
