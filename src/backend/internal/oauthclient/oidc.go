package oauthclient

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strings"
	"time"
)

type Discovery struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
}

func Discover(ctx context.Context, hc *http.Client, p Provider) (Discovery, error) {
	if p.Kind != "login" {
		return Discovery{}, errors.New("not an OIDC login provider")
	}
	path := strings.TrimRight(p.Issuer, "/") + "/.well-known/openid-configuration"
	var d Discovery
	if err := getJSON(ctx, hc, path, &d); err != nil {
		return d, err
	}
	if d.Issuer != p.Issuer {
		return d, errors.New("OIDC issuer mismatch")
	}
	for _, u := range []string{d.AuthorizationEndpoint, d.TokenEndpoint, d.JWKSURI} {
		if err := checkURL(u, true); err != nil {
			return d, err
		}
	}
	if p.AuthorizationEndpoint != "" && d.AuthorizationEndpoint != p.AuthorizationEndpoint || p.TokenEndpoint != "" && d.TokenEndpoint != p.TokenEndpoint || p.JWKSURI != "" && d.JWKSURI != p.JWKSURI {
		return d, errors.New("OIDC endpoints differ from pinned configuration")
	}
	return d, nil
}
func getJSON(ctx context.Context, hc *http.Client, uri string, v any) error {
	if err := checkURL(uri, true); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "GET", uri, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	res, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("OIDC metadata HTTP %d", res.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(v)
}

type oidcKey struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Alg string `json:"alg"`
	Use string `json:"use"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

func decodeB64(s string) ([]byte, error) { return base64.RawURLEncoding.DecodeString(s) }
func keyFor(k oidcKey, alg string) (crypto.PublicKey, error) {
	if k.Use != "" && k.Use != "sig" || k.Alg != "" && k.Alg != alg {
		return nil, errors.New("JWK not intended for signing")
	}
	switch alg {
	case "RS256":
		if k.Kty != "RSA" {
			return nil, errors.New("wrong JWK type")
		}
		n, err := decodeB64(k.N)
		if err != nil {
			return nil, err
		}
		e, err := decodeB64(k.E)
		if err != nil {
			return nil, err
		}
		eb := new(big.Int).SetBytes(e)
		if eb.Sign() <= 0 || eb.BitLen() > 31 {
			return nil, errors.New("invalid RSA exponent")
		}
		pub := &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(eb.Int64())}
		if pub.N.BitLen() < 2048 {
			return nil, errors.New("RSA key too small")
		}
		return pub, nil
	case "ES256":
		if k.Kty != "EC" || k.Crv != "P-256" {
			return nil, errors.New("wrong EC key curve")
		}
		xb, err := decodeB64(k.X)
		if err != nil {
			return nil, err
		}
		yb, err := decodeB64(k.Y)
		if err != nil {
			return nil, err
		}
		pub := &ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(xb), Y: new(big.Int).SetBytes(yb)}
		if !pub.Curve.IsOnCurve(pub.X, pub.Y) {
			return nil, errors.New("invalid EC point")
		}
		return pub, nil
	default:
		return nil, errors.New("unsupported ID token signing algorithm")
	}
}

// VerifyIDToken validates the signature, issuer, audience, nonce and expiry.
// It never links an external identity by an unverified email claim.
func VerifyIDToken(ctx context.Context, hc *http.Client, p Provider, jwksURI, raw, nonce string) (string, error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return "", errors.New("invalid ID token format")
	}
	headerBytes, err := decodeB64(parts[0])
	if err != nil {
		return "", err
	}
	var header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
		Typ string `json:"typ"`
	}
	if err = json.Unmarshal(headerBytes, &header); err != nil {
		return "", err
	}
	if header.Alg != "RS256" && header.Alg != "ES256" {
		return "", errors.New("unsupported ID token algorithm")
	}
	var keys struct {
		Keys []oidcKey `json:"keys"`
	}
	if err = getJSON(ctx, hc, jwksURI, &keys); err != nil {
		return "", err
	}
	sig, err := decodeB64(parts[2])
	if err != nil {
		return "", err
	}
	payload, err := decodeB64(parts[1])
	if err != nil {
		return "", err
	}
	data := []byte(parts[0] + "." + parts[1])
	valid := false
	for _, k := range keys.Keys {
		if header.Kid != "" && k.Kid != header.Kid {
			continue
		}
		pub, err := keyFor(k, header.Alg)
		if err != nil {
			continue
		}
		switch header.Alg {
		case "RS256":
			sum := sha256.Sum256(data)
			valid = rsa.VerifyPKCS1v15(pub.(*rsa.PublicKey), crypto.SHA256, sum[:], sig) == nil
		case "ES256":
			if len(sig) == 64 {
				sum := sha256.Sum256(data)
				valid = ecdsa.Verify(pub.(*ecdsa.PublicKey), sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:]))
			}
		}
		if valid {
			break
		}
	}
	if !valid {
		return "", errors.New("invalid ID token signature")
	}
	var claims struct {
		Iss   string          `json:"iss"`
		Sub   string          `json:"sub"`
		Aud   json.RawMessage `json:"aud"`
		Azp   string          `json:"azp"`
		Nonce string          `json:"nonce"`
		Exp   int64           `json:"exp"`
		Iat   int64           `json:"iat"`
		Nbf   int64           `json:"nbf"`
	}
	if err = json.Unmarshal(payload, &claims); err != nil {
		return "", err
	}
	if claims.Iss != p.Issuer || claims.Sub == "" || claims.Nonce != nonce {
		return "", errors.New("OIDC identity or nonce mismatch")
	}
	var aud []string
	if len(claims.Aud) > 0 && claims.Aud[0] == '"' {
		var a string
		_ = json.Unmarshal(claims.Aud, &a)
		aud = []string{a}
	} else {
		_ = json.Unmarshal(claims.Aud, &aud)
	}
	found := false
	for _, a := range aud {
		if a == p.ClientID {
			found = true
		}
	}
	if !found || len(aud) > 1 && claims.Azp != p.ClientID || claims.Azp != "" && claims.Azp != p.ClientID {
		return "", errors.New("invalid OIDC audience")
	}
	now := time.Now().Unix()
	if claims.Exp <= now || claims.Iat <= 0 || claims.Iat > now+60 || claims.Nbf > now+60 {
		return "", errors.New("expired or invalid ID token timestamp")
	}
	// Explicitly no implicit subject matching or local-account provisioning.
	return claims.Sub, nil
}
