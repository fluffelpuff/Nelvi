//go:build linux

package servicecontroller

import (
	"context"
	"errors"
	"os"
	"syscall"
)

// LockManagedNativeImages uses the existing stable, root-owned host egress
// directory bind. flock works on a read-only directory descriptor, including
// the outer-to-inner DinD bind. No new mount or writable shared store is needed.
// This deliberately serializes even different managed engines on one host.
func LockManagedNativeImages(ctx context.Context) (func(), error) {
	return lockNativeImageDirectory(ctx, managedEgressDir)
}

func lockNativeImageDirectory(ctx context.Context, path string) (func(), error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || st.Uid != 0 || info.Mode().Perm() != 0750 {
		f.Close()
		return nil, errors.New("native image coordination directory invalid")
	}
	if err := ctx.Err(); err != nil {
		f.Close()
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errNativeImageCoordinationBusy
	}
	current, err := os.Lstat(path)
	if err != nil || !os.SameFile(info, current) {
		f.Close()
		return nil, errors.New("native image coordination directory replaced")
	}
	return func() { _ = f.Close() }, nil
}

// DinD installs use a root-owned, read-only bind in their own engine namespace.
func LockNativeImages(ctx context.Context) (func(), error) {
	return lockNativeImageDirectory(ctx, "/run/nelvi-native-images")
}
