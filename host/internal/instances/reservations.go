package instances

import (
	"fmt"
	"os"
	"path/filepath"

	"nelvi.host/internal/hostpath"
)

// ReservedHostPorts returns the published ports of every other registered
// instance, including stopped and unfinished ones: a free socket does not mean
// that the port is available. Unreadable entries reserve nothing, so that one
// broken instance does not block all others.
func (r Registry) ReservedHostPorts(except string) (map[int]string, error) {
	entries, err := os.ReadDir(filepath.Join(r.Home, "instances"))
	if os.IsNotExist(err) {
		return map[int]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	reserved := map[int]string{}
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == except || hostpath.ValidateID(entry.Name()) != nil {
			continue
		}
		inst, err := r.Read(entry.Name())
		if err != nil || inst.Configuration == nil {
			continue
		}
		for _, publication := range inst.Configuration.OuterPublications() {
			reserved[publication.HostPort] = inst.ID
		}
	}
	return reserved, nil
}

// ReserveHostPorts checks the explicitly requested publications of c against
// other instances and returns the ports that automatic selection must skip.
// Ports already owned by this instance stay usable.
func (c SystemConfiguration) ReserveHostPorts(reserved map[int]string, owned []int) ([]int, error) {
	mine := map[int]bool{}
	for _, port := range owned {
		mine[port] = true
	}
	for _, publication := range c.OuterPublications() {
		if other := reserved[publication.HostPort]; other != "" && !mine[publication.HostPort] {
			return nil, fmt.Errorf("HOST_PORT_RESERVED_BY_INSTANCE: %d is used by %s", publication.HostPort, other)
		}
	}
	skip := []int{}
	for port := range reserved {
		if !mine[port] {
			skip = append(skip, port)
		}
	}
	return skip, nil
}
