package runtimeprovider

import (
	"context"
	"fmt"
	"net/http"
)

const NativeInventoryCapability = "session.native.inventory"

type NativeContainerIdentity struct {
	SessionID      string `json:"sessionId"`
	OrganizationID string `json:"organizationId"`
	UserID         string `json:"userId"`
	AppID          string `json:"appId"`
	ArtifactSHA256 string `json:"artifactSha256"`
	Image          string `json:"image,omitempty"`
	RevisionSHA256 string `json:"revisionSha256,omitempty"`
}

func (c Client) NativeInventory(ctx context.Context, provider Provider) ([]NativeContainerIdentity, error) {
	if !HasCapabilities(provider, []string{NativeInventoryCapability}) {
		return nil, fmt.Errorf("native inventory unavailable")
	}
	out, err := c.do(ctx, provider, http.MethodPost, "/_nelvi/runtime/v1/sessions/inventory", struct{}{})
	if err != nil {
		return nil, err
	}
	if out.NativeInventory == nil {
		return nil, fmt.Errorf("missing native inventory")
	}
	return *out.NativeInventory, nil
}
