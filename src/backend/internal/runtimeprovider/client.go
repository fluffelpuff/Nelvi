package runtimeprovider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Client struct {
	Token string
	HTTP  *http.Client
}

type ActionRequest struct {
	Action        string                   `json:"action"`
	Payload       map[string]any           `json:"payload,omitempty"`
	NativeSession *Session                 `json:"nativeSession,omitempty"`
	NativeOrphan  *NativeContainerIdentity `json:"nativeOrphan,omitempty"`
}

type ProviderResponse struct {
	NativeInventory     *[]NativeContainerIdentity `json:"nativeInventory,omitempty"`
	ResourceObservation *ResourceObservation       `json:"resourceObservation,omitempty"`
	NativeDiagnostic    *NativeDiagnosticEvidence  `json:"nativeDiagnostic,omitempty"`
	State               string                     `json:"state,omitempty"`
	Attachment          map[string]any             `json:"attachment,omitempty"`
	Error               string                     `json:"error,omitempty"`
}

func (c Client) Create(ctx context.Context, provider Provider, session Session) (ProviderResponse, error) {
	return c.do(ctx, provider, http.MethodPost, "/_nelvi/runtime/v1/sessions", session)
}

func (c Client) Action(ctx context.Context, provider Provider, sessionID, action string, payload map[string]any) (ProviderResponse, error) {
	if strings.TrimSpace(sessionID) == "" {
		return ProviderResponse{}, fmt.Errorf("session id is required")
	}
	return c.do(ctx, provider, http.MethodPost, "/_nelvi/runtime/v1/sessions/"+url.PathEscape(sessionID)+"/actions", ActionRequest{Action: strings.ToLower(strings.TrimSpace(action)), Payload: payload})
}

const NativeEgressActivationAction = "activate-native-egress"
const NativePublicInternetCapability = "network.native.public-internet"
const NativeImageBuildCapability = "image.native.build"
const NativeSessionStatusCapability = "session.native.status"
const NativeSessionStatusAction = "native-status"
const NativeStartupStatusAction = "native-startup-status"

// Only Core calls this after its canonical session has committed Running.
func (c Client) ActivateNativeEgress(ctx context.Context, provider Provider, session Session) (ProviderResponse, error) {
	if !ValidNativeStreamID(session.ID) || session.ProviderID != provider.ID || session.State != SessionRunning || session.Native == nil || session.Native.Spec.Network != "public-internet" {
		return ProviderResponse{}, fmt.Errorf("invalid native egress activation")
	}
	return c.do(ctx, provider, http.MethodPost, "/_nelvi/runtime/v1/sessions/"+url.PathEscape(session.ID)+"/actions", ActionRequest{Action: NativeEgressActivationAction, NativeSession: &session})
}

func (c Client) do(ctx context.Context, provider Provider, method, path string, payload any) (ProviderResponse, error) {
	endpoint := strings.TrimRight(strings.TrimSpace(provider.Endpoint), "/")
	if endpoint == "" {
		return ProviderResponse{}, fmt.Errorf("runtime provider %s has no endpoint", provider.ID)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return ProviderResponse{}, err
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint+path, bytes.NewReader(raw))
	if err != nil {
		return ProviderResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "NelviService "+strings.TrimSpace(c.Token))
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return ProviderResponse{}, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out ProviderResponse
	if len(body) > 0 {
		_ = json.Unmarshal(body, &out)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(out.Error)
		if msg == "" {
			msg = strings.TrimSpace(string(body))
		}
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		return ProviderResponse{}, fmt.Errorf("runtime provider %s: HTTP %d: %s", provider.ID, resp.StatusCode, msg)
	}
	return out, nil
}
