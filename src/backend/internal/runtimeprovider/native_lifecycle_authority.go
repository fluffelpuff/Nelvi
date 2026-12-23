package runtimeprovider

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

const NativeLifecycleAuthorizationPath = "/_nelvi/internal/runtime/sessions/native-lifecycle/authorize"

// NativeLifecycleAuthorization binds a physical operation to the current
// registry row revision and to the controller incarnation executing it.
// Orphan cleanup is the only operation without a live canonical row.
type NativeLifecycleAuthorization struct {
	ProviderID string                   `json:"providerId"`
	SessionID  string                   `json:"sessionId"`
	Action     string                   `json:"action"`
	Generation NativeLifecycle          `json:"generation"`
	Expected   *Session                 `json:"expected,omitempty"`
	Orphan     *NativeContainerIdentity `json:"orphan,omitempty"`
}

func NativeActionSnapshot(p Provider, s Session) Session {
	generation := NativeProviderLifecycle(p)
	generation.RecoveryTarget = s.NativeLifecycle.RecoveryTarget
	s.NativeLifecycle = generation
	return s
}

func (c Client) NativeAction(ctx context.Context, p Provider, s Session, action string, payload map[string]any) (ProviderResponse, error) {
	if !NativeProviderLifecycle(p).Known() {
		return c.Action(ctx, p, s.ID, action, payload)
	}
	if s.Native == nil || s.ProviderID != p.ID || !ValidNativeStreamID(s.ID) {
		return ProviderResponse{}, fmt.Errorf("invalid native lifecycle binding")
	}
	expected := NativeActionSnapshot(p, s)
	return c.do(ctx, p, http.MethodPost, "/_nelvi/runtime/v1/sessions/"+url.PathEscape(s.ID)+"/actions", ActionRequest{Action: action, Payload: payload, NativeSession: &expected})
}

func (c Client) NativeOrphanAction(ctx context.Context, p Provider, item NativeContainerIdentity) (ProviderResponse, error) {
	if !NativeProviderLifecycle(p).Known() {
		return c.Action(ctx, p, item.SessionID, "terminate", nil)
	}
	if !ValidNativeStreamID(item.SessionID) {
		return ProviderResponse{}, fmt.Errorf("invalid native orphan identity")
	}
	return c.do(ctx, p, http.MethodPost, "/_nelvi/runtime/v1/sessions/"+url.PathEscape(item.SessionID)+"/actions", ActionRequest{Action: "terminate", NativeOrphan: &item})
}

func (c ControllerClient) AuthorizeNativeLifecycle(ctx context.Context, proof NativeLifecycleAuthorization) error {
	if !ValidNativeStreamID(proof.SessionID) || !proof.Generation.Known() {
		return fmt.Errorf("invalid native lifecycle proof")
	}
	client := http.Client{Timeout: 2 * time.Second}
	if c.HTTP != nil {
		client = *c.HTTP
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	c.HTTP = &client
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var result struct {
		Authorized bool `json:"authorized"`
	}
	if err := c.post(ctx, NativeLifecycleAuthorizationPath, proof, &result); err != nil || !result.Authorized || ctx.Err() != nil {
		return fmt.Errorf("native lifecycle authority denied")
	}
	return nil
}

func NativeInventoryMatches(item NativeContainerIdentity, s Session) bool {
	return s.Native != nil && item.SessionID == s.ID && item.OrganizationID == s.OrganizationID && item.UserID == s.UserID && item.AppID == s.AppID && item.ArtifactSHA256 == s.Native.ArtifactSHA256 && item.Image == s.Native.Spec.Image && item.RevisionSHA256 == s.Native.RevisionSHA256
}
