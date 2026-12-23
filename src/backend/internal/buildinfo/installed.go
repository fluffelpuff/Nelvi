package buildinfo

// InstalledVersion is the version of the running Core binary. Managed updates
// replace this binary in the existing container without rebuilding its image,
// so NELVI_INSTALLED_VERSION from the image cannot identify the active release.
func InstalledVersion() string {
	return Version
}
