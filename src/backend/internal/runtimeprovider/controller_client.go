package runtimeprovider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
)

// ControllerClient is embedded by optional Runtime Provider containers. It is
// deliberately independent from PostgreSQL/Redis; providers only need the Core
// internal endpoint and the shared service credential.
type ControllerClient struct {
	CoreURL              string
	Token                string
	HTTP                 *http.Client
	RegistrationObserved func(Provider)
}

type Heartbeat struct {
	ProviderID string `json:"providerId"`
	State      string `json:"state,omitempty"`
}

type SessionReport struct {
	ProviderID string         `json:"providerId"`
	SessionID  string         `json:"sessionId"`
	State      string         `json:"state"`
	Attachment map[string]any `json:"attachment,omitempty"`
	Error      string         `json:"error,omitempty"`
}

func (c ControllerClient) Register(ctx context.Context, p Provider) (Provider, error) {
	var out Provider
	err := c.post(ctx, "/_nelvi/internal/runtime/providers/register", p, &out)
	return out, err
}

func (c ControllerClient) Heartbeat(ctx context.Context, providerID, state string) (Provider, error) {
	var out Provider
	err := c.post(ctx, "/_nelvi/internal/runtime/providers/heartbeat", Heartbeat{ProviderID: providerID, State: state}, &out)
	return out, err
}

func (c ControllerClient) Unregister(ctx context.Context, providerID string) error {
	return c.post(ctx, "/_nelvi/internal/runtime/providers/unregister", map[string]any{"providerId": providerID}, nil)
}

func (c ControllerClient) ReportSession(ctx context.Context, report SessionReport) (Session, error) {
	var out Session
	err := c.post(ctx, "/_nelvi/internal/runtime/sessions/report", report, &out)
	return out, err
}

func (c ControllerClient) post(ctx context.Context, path string, payload any, out any) error {
	base := strings.TrimRight(strings.TrimSpace(c.CoreURL), "/")
	if base == "" {
		return fmt.Errorf("runtime controller core URL is required")
	}
	if strings.TrimSpace(c.Token) == "" {
		return fmt.Errorf("runtime controller service token is required")
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "NelviService "+strings.TrimSpace(c.Token))
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		message := strings.TrimSpace(string(body))
		if message == "" {
			message = http.StatusText(resp.StatusCode)
		}
		return fmt.Errorf("runtime controller: HTTP %d: %s", resp.StatusCode, message)
	}
	if out != nil && len(body) > 0 {
		if err := json.Unmarshal(body, out); err != nil {
			return fmt.Errorf("runtime controller response: %w", err)
		}
	}
	return nil
}

// RunRegistration owns the provider-side control-plane lifecycle. It keeps
// registration alive across Core restarts, emits heartbeats, switches the
// provider to draining during graceful shutdown and finally unregisters it.
// The loop deliberately needs no database/object-store credentials.
func (c ControllerClient) RunRegistration(ctx context.Context, provider Provider, heartbeatInterval time.Duration, nativeReadiness ...func(context.Context) bool) error {
	v2 := provider.Metadata["nativeRuntimeContract"] == NativeRuntimeV2Contract
	// An APK provider must not advertise admission based on Docker daemon
	// readiness alone. The verified v2 topology/policy/inventory check is
	// mandatory; the existing egress and image readiness hints remain separate.
	if v2 && (len(nativeReadiness) < 3 || nativeReadiness[2] == nil) {
		return fmt.Errorf("P11_NATIVE_V2_REGISTRATION_AUTHORITY_REQUIRED")
	}
	if heartbeatInterval <= 0 {
		heartbeatInterval = 10 * time.Second
	}
	if heartbeatInterval < 100*time.Millisecond {
		heartbeatInterval = 100 * time.Millisecond
	}
	provider.State = ProviderOnline
	registered := false
	registeredInternet := false
	registeredBuild := false
	draining := false
	ticker := time.NewTicker(heartbeatInterval)
	defer ticker.Stop()

	// An image-only provider remains registered when its network guard is not
	// ready. Re-register the same identity when readiness changes, rather than
	// unregistering it (which would fail otherwise healthy offline sessions).
	desired := func() Provider {
		p := provider
		if len(nativeReadiness) >= 1 && nativeReadiness[0] != nil &&
			!nativeReadiness[0](ctx) {
			p.Capabilities = slices.DeleteFunc(slices.Clone(p.Capabilities), func(capability string) bool {
				return capability == NativePublicInternetCapability
			})
		}
		if len(nativeReadiness) >= 2 && nativeReadiness[1] != nil && !nativeReadiness[1](ctx) {
			p.Capabilities = slices.DeleteFunc(slices.Clone(p.Capabilities), func(capability string) bool { return capability == NativeImageBuildCapability })
		}
		return p
	}
	observe := func(p Provider) {
		if c.RegistrationObserved != nil {
			c.RegistrationObserved(p)
		}
	}
	register := func(p Provider) bool {
		stored, err := c.Register(ctx, p)
		if err != nil {
			observe(Provider{})
			return false
		}
		observe(stored)
		registeredInternet = HasCapabilities(stored, []string{NativePublicInternetCapability})
		registeredBuild = HasCapabilities(stored, []string{NativeImageBuildCapability})
		registered = true
		draining = false
		return true
	}
	ready := func() bool { return !v2 || nativeReadiness[2](ctx) }
	if ready() {
		register(desired())
	}

	for {
		select {
		case <-ctx.Done():
			observe(Provider{})
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if registered {
				_, _ = c.Heartbeat(shutdownCtx, provider.ID, ProviderDraining)
				_ = c.Unregister(shutdownCtx, provider.ID)
			}
			return nil
		case <-ticker.C:
			if !ready() {
				observe(Provider{})
				// Preserve canonical session records while denying new admission.
				// Never unregister solely because a dependency is unavailable.
				if registered {
					_, _ = c.Heartbeat(ctx, provider.ID, ProviderDraining)
					draining = true
				}
				continue
			}
			p := desired()
			if !registered || draining || registeredInternet != HasCapabilities(p, []string{NativePublicInternetCapability}) || registeredBuild != HasCapabilities(p, []string{NativeImageBuildCapability}) {
				register(p)
				continue
			}
			if stored, err := c.Heartbeat(ctx, provider.ID, ProviderOnline); err != nil {
				observe(Provider{})
				// A Core restart or lost in-memory registry is recovered by
				// registering again on the next pass.
				registered = false
				register(p)
			} else {
				observe(stored)
			}
		}
	}
}

const NativeEgressAuthorizationPath = "/_nelvi/internal/runtime/sessions/native-egress/authorize"

// AuthorizeNativeEgress checks the immutable binding through Core's existing
// internal service transport. It does not itself authorize any host network.
func (c ControllerClient) AuthorizeNativeEgress(ctx context.Context, expected Session) error {
	denied := fmt.Errorf("native egress authorization denied")
	if ctx == nil || ctx.Err() != nil || !ValidNativeStreamID(expected.ID) || expected.Native == nil || expected.Native.Spec.Network != "public-internet" || expected.State != SessionRunning {
		return denied
	}
	// Only the immutable identity and state are needed, not attachments or diagnostics.
	expected.Attachment = nil
	expected.LastError = ""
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
	if c.post(ctx, NativeEgressAuthorizationPath, expected, &result) != nil || !result.Authorized || ctx.Err() != nil {
		return denied
	}
	return nil
}
