// Package oauthclient provides a provider-neutral OAuth2 authorization-code +
// PKCE client for Nelvi. The frontend never receives provider access tokens.
package oauthclient

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

type Provider struct {
	ID                    string   `json:"id"`
	Name                  string   `json:"name"`
	Kind                  string   `json:"kind"` // "login" for OIDC, "connection" for external OAuth2
	Issuer                string   `json:"issuer,omitempty"`
	AuthorizationEndpoint string   `json:"authorizationEndpoint,omitempty"`
	TokenEndpoint         string   `json:"tokenEndpoint,omitempty"`
	JWKSURI               string   `json:"jwksUri,omitempty"`
	RegistrationEndpoint  string   `json:"registrationEndpoint,omitempty"`
	DiscoverRegistration  bool     `json:"discoverRegistration,omitempty"`
	ClientID              string   `json:"clientId"`
	ClientSecret          string   `json:"clientSecret,omitempty"`
	RedirectURI           string   `json:"redirectUri"`
	Scopes                []string `json:"scopes,omitempty"`
	// External subjects are mapped to immutable, existing Nelvi user IDs.
	// Email addresses and user names are never trusted for auto-linking.
	SubjectUserIDs map[string]string `json:"subjectUserIds,omitempty"`
	// Connections can only proxy to these exact HTTPS origins.
	AllowedOrigins []string `json:"allowedOrigins,omitempty"`
	// AppManaged marks a provider created from an approved, installed NAR.
	// Its outbound OAuth/API connections must use the public-network guard.
	AppManaged bool `json:"appManaged,omitempty"`
}

type Token struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	IDToken      string    `json:"id_token"`
	TokenType    string    `json:"token_type"`
	ExpiresIn    int64     `json:"expires_in"`
	ExpiresAt    time.Time `json:"-"`
	Scope        string    `json:"scope"`
}

func ValidateProvider(p Provider) error {
	if len(p.ID) < 1 || len(p.ID) > 48 {
		return errors.New("OAuth provider ID must be 1..48 characters")
	}
	for _, r := range p.ID {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return errors.New("OAuth provider IDs must use lowercase ASCII letters, numbers, _ or -")
		}
	}
	if p.Kind != "login" && p.Kind != "connection" {
		return errors.New("provider kind must be login or connection")
	}
	if p.ClientID == "" && p.Kind != "connection" {
		return errors.New("OAuth clientId is required")
	}
	if p.ClientID == "" && p.ClientSecret != "" {
		return errors.New("OAuth client secret requires a clientId")
	}
	if p.DiscoverRegistration && (p.Kind != "connection" || p.Issuer == "") {
		return errors.New("client registration discovery requires a connection and an issuer")
	}
	if p.RegistrationEndpoint != "" {
		if p.Kind != "connection" {
			return errors.New("dynamic registration requires a connection provider")
		}
		if err := validateRegistrationEndpoint(p, p.RegistrationEndpoint); err != nil {
			return err
		}
	}
	if err := checkURL(p.RedirectURI, true); err != nil {
		return fmt.Errorf("redirectUri: %w", err)
	}
	u, _ := url.Parse(p.RedirectURI)
	if u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return errors.New("redirectUri cannot contain credentials, query or fragment")
	}
	if p.Kind == "login" || (slices.Contains(p.Scopes, "openid") && p.Issuer != "") {
		if err := checkURL(p.Issuer, true); err != nil {
			return fmt.Errorf("issuer: %w", err)
		}
		if strings.HasSuffix(p.Issuer, "/") {
			return errors.New("issuer must not end with /")
		}
	}
	for _, raw := range []string{p.AuthorizationEndpoint, p.TokenEndpoint, p.JWKSURI} {
		if raw != "" {
			if err := checkURL(raw, true); err != nil {
				return err
			}
		}
	}
	if p.Kind == "connection" {
		if p.AuthorizationEndpoint == "" || p.TokenEndpoint == "" {
			return errors.New("connection requires authorizationEndpoint and tokenEndpoint")
		}
		if len(p.AllowedOrigins) == 0 {
			return errors.New("connection requires allowedOrigins")
		}
	}
	for _, raw := range p.AllowedOrigins {
		if err := checkURL(raw, true); err != nil {
			return err
		}
		u, _ := url.Parse(raw)
		if u.Path != "" && u.Path != "/" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
			return errors.New("allowedOrigins must contain only HTTPS origins")
		}
	}
	return nil
}
func checkURL(raw string, https bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" || u.Scheme != "https" {
		return errors.New("OAuth endpoints must be absolute HTTPS URLs without fragments or credentials")
	}
	return nil
}
func Random() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
func Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}
func AuthorizationURL(p Provider, endpoint, state, nonce, verifier string) (string, error) {
	if err := checkURL(endpoint, true); err != nil {
		return "", err
	}
	u, _ := url.Parse(endpoint)
	q := u.Query()
	q.Set("client_id", p.ClientID)
	q.Set("redirect_uri", p.RedirectURI)
	q.Set("response_type", "code")
	q.Set("state", state)
	q.Set("code_challenge_method", "S256")
	q.Set("code_challenge", Challenge(verifier))
	scopes := p.Scopes
	if p.Kind == "login" {
		scopes = append([]string{"openid"}, scopes...)
	}
	if nonce != "" {
		q.Set("nonce", nonce)
	}
	q.Set("scope", strings.Join(scopes, " "))
	u.RawQuery = q.Encode()
	return u.String(), nil
}
func Exchange(ctx context.Context, hc *http.Client, p Provider, endpoint, code, verifier string) (Token, error) {
	if code == "" || verifier == "" {
		return Token{}, errors.New("missing code or verifier")
	}
	return requestToken(ctx, hc, p, endpoint, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "code_verifier": {verifier}, "redirect_uri": {p.RedirectURI}})
}
func Refresh(ctx context.Context, hc *http.Client, p Provider, endpoint string, token Token) (Token, error) {
	if token.RefreshToken == "" {
		return Token{}, errors.New("refresh token unavailable")
	}
	next, err := requestToken(ctx, hc, p, endpoint, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {token.RefreshToken}})
	if err != nil {
		return Token{}, err
	}
	if next.RefreshToken == "" {
		next.RefreshToken = token.RefreshToken
	}
	if next.Scope == "" {
		next.Scope = token.Scope
	}
	return next, nil
}
func requestToken(ctx context.Context, hc *http.Client, p Provider, endpoint string, form url.Values) (Token, error) {
	if err := checkURL(endpoint, true); err != nil {
		return Token{}, err
	}
	form.Set("client_id", p.ClientID)
	if p.ClientSecret != "" {
		form.Set("client_secret", p.ClientSecret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return Token{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return Token{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return Token{}, fmt.Errorf("token endpoint returned HTTP %d", resp.StatusCode)
	}
	var token Token
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&token); err != nil {
		return Token{}, fmt.Errorf("invalid token response: %w", err)
	}
	if token.AccessToken == "" || !strings.EqualFold(token.TokenType, "Bearer") {
		return Token{}, errors.New("token endpoint did not return a bearer access token")
	}
	if token.ExpiresIn > 0 {
		if token.ExpiresIn > 86400*365 {
			return Token{}, errors.New("unreasonable token expiration")
		}
		token.ExpiresAt = time.Now().Add(time.Duration(token.ExpiresIn) * time.Second)
	}
	return token, nil
}
func LoadJSON(data []byte) ([]Provider, error) {
	var doc struct {
		Providers []Provider `json:"providers"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, p := range doc.Providers {
		if err := ValidateProvider(p); err != nil {
			return nil, fmt.Errorf("provider %q: %w", p.ID, err)
		}
		if seen[p.ID] {
			return nil, fmt.Errorf("duplicate provider %q", p.ID)
		}
		seen[p.ID] = true
	}
	return doc.Providers, nil
}
