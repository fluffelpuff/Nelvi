package sandbox

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
)

// ProviderIdentity is physical execution ownership from the canonical Core
// session. It is not a grant, a second registry, or a revision resolver.
type ProviderIdentity struct {
	ProviderID     string `json:"providerId"`
	SessionID      string `json:"sessionId"`
	OrganizationID string `json:"organizationId"`
	UserID         string `json:"userId"`
	AppID          string `json:"appId"`
	ArtifactSHA256 string `json:"artifactSha256"`
	Image          string `json:"image,omitempty"`
	RevisionSHA256 string `json:"revisionSha256"`
}

func sameProviderIdentity(a, b *ProviderIdentity) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// Profile identity is stable across signed app revisions within the instance.
type profileOwner struct{ Organization, User, App string }

func profileOwnerFor(p *ProviderIdentity) profileOwner {
	if p == nil {
		return profileOwner{}
	}
	return profileOwner{p.OrganizationID, p.UserID, p.AppID}
}
func (p profileOwner) key() string {
	b, _ := json.Marshal([]string{p.Organization, p.User, p.App})
	return fmt.Sprintf("%x", sha256.Sum256(b))
}
func profileDir(root string, p profileOwner) string { return filepath.Join(root, "profiles", p.key()) }
func profileMountPath(p *ProviderIdentity) string {
	return filepath.Join(profileDir(managedRoot, profileOwnerFor(p)), "data")
}
