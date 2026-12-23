//go:build linux

package servicecontroller

import (
	"context"
	"os"
	"testing"
)

func TestNativeImageHostDirectoryLock(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("managed host lock requires root-owned directory")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0750); err != nil {
		t.Fatal(err)
	}
	release, err := lockNativeImageDirectory(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if second, err := lockNativeImageDirectory(context.Background(), dir); err == nil {
		second()
		release()
		t.Fatal("second controller acquired same host lock")
	}
	release()
	release, err = lockNativeImageDirectory(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	release()
	if err := os.Chmod(dir, 0777); err != nil {
		t.Fatal(err)
	}
	if release, err := lockNativeImageDirectory(context.Background(), dir); err == nil {
		release()
		t.Fatal("insecure host directory accepted")
	}
}
