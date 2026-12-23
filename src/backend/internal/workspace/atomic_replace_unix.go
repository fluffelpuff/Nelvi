//go:build !windows

package workspace

import "os"

func atomicReplace(oldPath, newPath string) error {
	return os.Rename(oldPath, newPath)
}
