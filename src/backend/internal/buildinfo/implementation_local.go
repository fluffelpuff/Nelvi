//go:build !nelvi_release

package buildinfo

// Untagged developer builds retain the baseline identity; published binaries
// additionally require the selected implementation tag at artifact admission.
const Implementation = "v1"
