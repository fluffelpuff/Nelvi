//go:build !linux

package composepage

const hasMemoryLimit = false

// denyNetwork has no counterpart on development systems; Nelvi runs on Linux.
func denyNetwork() error { return nil }
