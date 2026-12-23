// Package coreapps holds immutable NAPP artifacts compiled into the Nelvi Core.
// The registry is expandable: adding a new system app requires a new signed Core
// build, not changing a distribution or placing files in a runtime app folder.
package coreapps

import (
	"embed"
	"fmt"

	"nelvi/internal/coreapps/registry"
)

//go:embed assets/*.napp
var embedded embed.FS

// IDs and Owns share the source compiler’s registry.
func IDs() []string       { return registry.IDs() }
func Owns(id string) bool { return registry.Owns(id) }

func Artifact(id string) ([]byte, error) {
	if !Owns(id) {
		return nil, fmt.Errorf("not a core app: %s", id)
	}
	raw, err := embedded.ReadFile("assets/" + id + ".napp")
	if err != nil {
		return nil, fmt.Errorf("embedded core app %s: %w", id, err)
	}
	return raw, nil
}
