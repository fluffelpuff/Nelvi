package update

import (
	"errors"
	"syscall"
)

func retentionHostMountpoints() ([]string, error) {
	n, err := syscall.Getfsstat(nil, 2) // MNT_NOWAIT
	if err != nil {
		return nil, err
	}
	if n < 1 || n > 65536 {
		return nil, errors.New("RETENTION_HOST_MOUNTINFO_INVALID")
	}
	stats := make([]syscall.Statfs_t, n+16)
	n, err = syscall.Getfsstat(stats, 2)
	if err != nil {
		return nil, err
	}
	if n < 1 || n >= len(stats) {
		return nil, errors.New("RETENTION_HOST_MOUNTINFO_CHANGED")
	}
	out := make([]string, 0, n)
	for _, stat := range stats[:n] {
		var name []byte
		for _, c := range stat.Mntonname {
			if c == 0 {
				break
			}
			name = append(name, byte(c))
		}
		if len(name) == 0 || name[0] != '/' {
			return nil, errors.New("RETENTION_HOST_MOUNTINFO_INVALID")
		}
		out = append(out, string(name))
	}
	return out, nil
}
