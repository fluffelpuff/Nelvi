// Package registry defines the Core-owned app IDs independently of generated
// assets, allowing the source compiler to use the exact same ownership set.
package registry

var entries = []string{"nelvi.admin-center", "nelvi.files", "nelvi.settings", "nelvi.terminal"}

func IDs() []string { return append([]string(nil), entries...) }

func Owns(id string) bool {
	for _, known := range entries {
		if known == id {
			return true
		}
	}
	return false
}
