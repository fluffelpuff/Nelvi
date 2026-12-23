package oauthclient

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func jsonB64(v any) string { b, _ := json.Marshal(v); return base64.RawURLEncoding.EncodeToString(b) }
func TestProviderConfigAndPKCE(t *testing.T) {
	p := Provider{ID: "zitadel", Kind: "login", ClientID: "nelvi", Issuer: "https://id.example.net", RedirectURI: "https://workspace.example.net/_nelvi/oauth/callback"}
	if err := ValidateProvider(p); err != nil {
		t.Fatal(err)
	}
	loc, err := AuthorizationURL(p, "https://id.example.net/auth", "state-value", "nonce-value", "secret-verifier")
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(loc)
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") != Challenge("secret-verifier") || q.Get("nonce") != "nonce-value" || !strings.Contains(q.Get("scope"), "openid") {
		t.Fatal("broken authorization request", q)
	}
	if err := ValidateProvider(Provider{ID: "evil", Kind: "connection", ClientID: "foo", AuthorizationEndpoint: "http://attacker", TokenEndpoint: "https://id.example", RedirectURI: p.RedirectURI, AllowedOrigins: []string{"https://data.example"}}); err == nil {
		t.Fatal("insecure endpoint accepted")
	}
	if err := ValidateProvider(Provider{ID: "evil", Kind: "connection", ClientID: "foo", AuthorizationEndpoint: "https://id.example", TokenEndpoint: "https://id.example", RedirectURI: p.RedirectURI, AllowedOrigins: []string{"https://data.example/secret"}}); err == nil {
		t.Fatal("origin including path accepted")
	}
}
func TestOIDCRealSignedIDTokenAndPKCE(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	kid := "test-key"
	var issuer string
	var nonce = "unique-nonce"
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(Discovery{Issuer: issuer, AuthorizationEndpoint: issuer + "/auth", TokenEndpoint: issuer + "/token", JWKSURI: issuer + "/jwks"})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{map[string]any{"kty": "RSA", "kid": kid, "use": "sig", "alg": "RS256", "n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()), "e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes())}}})
	})
	signed := func(claims map[string]any) string {
		head := jsonB64(map[string]any{"alg": "RS256", "kid": kid, "typ": "JWT"})
		body := jsonB64(claims)
		payload := head + "." + body
		sum := sha256.Sum256([]byte(payload))
		sig, _ := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
		return payload + "." + base64.RawURLEncoding.EncodeToString(sig)
	}
	tokenFor := func(claims map[string]any) string { return signed(claims) }
	claims := func() map[string]any {
		return map[string]any{"iss": issuer, "sub": "external-subject-001", "aud": "nelvi-test", "nonce": nonce, "exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix()}
	}
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.FormValue("code_verifier") != "secret-verifier" || r.FormValue("grant_type") != "authorization_code" {
			http.Error(w, "bad flow", 400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "opaque-access", "id_token": tokenFor(claims()), "token_type": "Bearer", "expires_in": 3600})
	})
	server := httptest.NewTLSServer(mux)
	defer server.Close()
	issuer = server.URL
	p := Provider{ID: "oidc", Kind: "login", ClientID: "nelvi-test", Issuer: issuer, RedirectURI: "https://workspace.example/_nelvi/oauth/callback"}
	d, err := Discover(context.Background(), server.Client(), p)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := Exchange(context.Background(), server.Client(), p, d.TokenEndpoint, "auth-code", "secret-verifier")
	if err != nil {
		t.Fatal(err)
	}
	sub, err := VerifyIDToken(context.Background(), server.Client(), p, d.JWKSURI, tok.IDToken, nonce)
	if err != nil || sub != "external-subject-001" {
		t.Fatalf("valid subject rejected: %q %v", sub, err)
	}
	bads := []struct {
		name  string
		token string
		nonce string
	}{
		{"wrong nonce", tok.IDToken, "wrong-nonce"},
		{"tamper", tok.IDToken[:len(tok.IDToken)-5] + "wrong", nonce},
		{"expired", tokenFor(func() map[string]any { c := claims(); c["exp"] = time.Now().Add(-time.Minute).Unix(); return c }()), nonce},
		{"wrong audience", tokenFor(func() map[string]any { c := claims(); c["aud"] = "attacker"; return c }()), nonce},
		{"issuer mismatch", tokenFor(func() map[string]any { c := claims(); c["iss"] = "https://attacker.example"; return c }()), nonce},
	}
	for _, tt := range bads {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := VerifyIDToken(context.Background(), server.Client(), p, d.JWKSURI, tt.token, tt.nonce); err == nil {
				t.Fatal("invalid ID token accepted")
			}
		})
	}
	if _, err := Exchange(context.Background(), server.Client(), p, d.TokenEndpoint, "auth-code", "bad-verifier"); err == nil {
		t.Fatal("invalid PKCE verifier accepted")
	}
	p.Issuer = "https://another-issuer.invalid"
	if _, err := Discover(context.Background(), server.Client(), p); err == nil {
		t.Fatal("OIDC issuer mismatch accepted")
	}
	_ = fmt.Sprintf
}
