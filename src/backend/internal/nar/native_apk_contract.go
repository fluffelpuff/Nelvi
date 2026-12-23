package nar

// NativeInstallDeclaration binds each APK request to the exact component bytes
// of the enclosing NAR. It is derived by the canonical artifact inspector,
// not accepted as a separate unsigned install request.
// This wire contract must not depend on Core persistence.
type NativeInstallDeclaration struct {
	AppID, ArtifactSHA256 string
	Runtime               NativeAppSpec
	Install               NativeInstallSpec
}

// NativeAPKPublication is the trusted controller's publication receipt. The
// Core commits it with the installation (and its rollback slot), never as an
// independent ready flag. It is not accepted from public install input and
// does not replace runtime manager verification of the actual root.
type NativeAPKPublication struct {
	AppID          string `json:"appId"`
	ArtifactSHA256 string `json:"artifactSha256"`
	RevisionSHA256 string `json:"revisionSha256"`
	RootSHA256     string `json:"rootSha256"`
	ProviderID     string `json:"providerId"`
}
