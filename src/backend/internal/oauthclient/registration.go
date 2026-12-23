package oauthclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type ClientRegistration struct {
	ClientID                string `json:"client_id"`
	ClientSecret            string `json:"client_secret"`
	TokenEndpointAuthMethod string `json:"token_endpoint_auth_method"`
}

func validateRegistrationEndpoint(p Provider, endpoint string) error {
	if err := checkURL(endpoint, true); err != nil {
		return err
	}
	destination, _ := url.Parse(endpoint)
	if destination.RawQuery != "" || destination.User != nil {
		return errors.New("registration endpoint cannot contain a query or credentials")
	}
	// Require the registration service to belong to the trusted identity
	// provider origin; never let provider metadata create a generic URL fetch.
	auth, err := url.Parse(p.AuthorizationEndpoint)
	if err != nil || !strings.EqualFold(destination.Host, auth.Host) {
		return errors.New("registration endpoint must match the authorization origin")
	}
	redirect, err := url.Parse(p.RedirectURI)
	if err != nil || redirect.Path != "/_nelvi/oauth/callback" {
		return errors.New("registration requires the Nelvi OAuth callback")
	}
	return nil
}

// Register performs RFC 7591 registration for a platform-configured provider.
// PublicNetworkClient returns an HTTP client that resolves and pins public IP
// destinations at dial time. It is shared by dynamic registration, token
// exchange and API requests for app-managed providers. Custom transports are
// preserved for hermetic tests only; production clients use the default one.
func PublicNetworkClient(client *http.Client) *http.Client {
	if client == nil {
		client = http.DefaultClient
	}
	hc := *client
	if hc.Transport == nil {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.Proxy = nil
		transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			if len(addrs) == 0 {
				return nil, errors.New("OAuth destination unavailable")
			}
			for _, addr := range addrs {
				ip := addr.IP
				if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
					return nil, errors.New("OAuth destination resolves to a restricted network")
				}
			}
			dialer := net.Dialer{Timeout: 5 * time.Second}
			return dialer.DialContext(ctx, network, net.JoinHostPort(addrs[0].IP.String(), port))
		}
		hc.Transport = transport
	}
	hc.Timeout = 10 * time.Second
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &hc
}

func Register(ctx context.Context, client *http.Client, p Provider, endpoint string) (ClientRegistration, error) {
	if p.Kind != "connection" || p.ClientID != "" {
		return ClientRegistration{}, errors.New("dynamic registration only accepts a new connection provider")
	}
	if err := validateRegistrationEndpoint(p, endpoint); err != nil {
		return ClientRegistration{}, err
	}
	requestBody, err := json.Marshal(map[string]any{
		"client_name":                p.Name,
		"redirect_uris":              []string{p.RedirectURI},
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none", // Public PKCE client; no credentials needed.
		"scope":                      strings.Join(p.Scopes, " "),
	})
	if err != nil {
		return ClientRegistration{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(requestBody)))
	if err != nil {
		return ClientRegistration{}, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	// Reuse the same public-network guard used for other NAR-managed OAuth
	// requests. Never allow a registration URL to reach private addresses.
	hc := PublicNetworkClient(client)
	response, err := hc.Do(request)
	if err != nil {
		return ClientRegistration{}, errors.New("registration server unavailable")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusCreated && response.StatusCode != http.StatusOK {
		return ClientRegistration{}, fmt.Errorf("registration server returned HTTP %d", response.StatusCode)
	}
	var registered ClientRegistration
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&registered); err != nil {
		return ClientRegistration{}, errors.New("invalid registration server response")
	}
	if registered.ClientID == "" || len(registered.ClientID) > 4096 || len(registered.ClientSecret) > 4096 {
		return ClientRegistration{}, errors.New("registration returned invalid client credentials")
	}
	if registered.TokenEndpointAuthMethod != "" && registered.TokenEndpointAuthMethod != "none" && registered.TokenEndpointAuthMethod != "client_secret_post" {
		return ClientRegistration{}, errors.New("registration requires unsupported token authentication method")
	}
	if registered.TokenEndpointAuthMethod == "client_secret_post" && registered.ClientSecret == "" {
		return ClientRegistration{}, errors.New("registration requires missing client secret")
	}
	return registered, nil
}

// ErrRegistrationUnsupported means the provider does not advertise RFC 7591
// registration. In particular, a provider-specific authorization-time client
// issuance protocol must not be mistaken for RFC 7591.
var ErrRegistrationUnsupported = errors.New("OAuth provider does not advertise RFC 7591 client registration")

// DiscoverClientRegistration resolves the registration endpoint from pinned
// OIDC discovery metadata. It reuses the canonical RFC 7591 Register path;
// no new client registry, grant flow or credential store is introduced.
func DiscoverClientRegistration(ctx context.Context, client *http.Client, p Provider) (endpoint, jwks string, err error) {
	if !p.DiscoverRegistration || p.Issuer == "" || p.Kind != "connection" || p.ClientID != "" {
		return "", "", errors.New("client registration discovery not enabled")
	}
	if err := checkURL(p.Issuer, true); err != nil {
		return "", "", err
	}
	path := strings.TrimRight(p.Issuer, "/") + "/.well-known/openid-configuration"
	var metadata struct {
		Issuer                string `json:"issuer"`
		AuthorizationEndpoint string `json:"authorization_endpoint"`
		TokenEndpoint         string `json:"token_endpoint"`
		JWKSURI               string `json:"jwks_uri"`
		RegistrationEndpoint  string `json:"registration_endpoint"`
	}
	if err := getJSON(ctx, PublicNetworkClient(client), path, &metadata); err != nil {
		return "", "", err
	}
	if metadata.Issuer != p.Issuer || metadata.AuthorizationEndpoint != p.AuthorizationEndpoint || metadata.TokenEndpoint != p.TokenEndpoint {
		return "", "", errors.New("issuer discovery differs from pinned OAuth endpoints")
	}
	if metadata.JWKSURI == "" || (p.JWKSURI != "" && p.JWKSURI != metadata.JWKSURI) {
		return "", "", errors.New("issuer discovery has no matching JWKS endpoint")
	}
	if err := checkURL(metadata.JWKSURI, true); err != nil {
		return "", "", err
	}
	if metadata.RegistrationEndpoint == "" {
		return "", "", ErrRegistrationUnsupported
	}
	if err := validateRegistrationEndpoint(p, metadata.RegistrationEndpoint); err != nil {
		return "", "", err
	}
	return metadata.RegistrationEndpoint, metadata.JWKSURI, nil
}
