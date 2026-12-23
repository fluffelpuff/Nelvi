package main

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"
)

func TestSignedAuthorityInventory(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	key := []byte(hex.EncodeToString(pub))
	now := time.Now().UTC()
	good := authorityInventory{Schema: authoritySchema, OuterDaemon: "daemon-123", IssuedAt: now.Add(-time.Minute), ExpiresAt: now.Add(time.Hour), Complete: true, Arguments: []string{"eth0", "1.1.1.1", "65532", "8.8.8.0/24"}}
	sign := func(inv authorityInventory) ([]byte, []byte) {
		b, e := json.Marshal(inv)
		if e != nil {
			t.Fatal(e)
		}
		return b, []byte(hex.EncodeToString(ed25519.Sign(priv, b)))
	}
	b, s := sign(good)
	if _, e := validateAuthority(key, b, s, good.OuterDaemon, now); e != nil {
		t.Fatal(e)
	}
	if _, e := validateAuthority(key, b, s, "daemon-456", now); e == nil {
		t.Fatal("wrong daemon accepted")
	}
	if _, e := validateAuthority(key, append(b, ' '), s, good.OuterDaemon, now); e == nil {
		t.Fatal("tampered inventory accepted")
	}
	for _, change := range []func(*authorityInventory){func(x *authorityInventory) { x.Complete = false }, func(x *authorityInventory) { x.ExpiresAt = now }, func(x *authorityInventory) { x.IssuedAt = now.Add(time.Minute) }, func(x *authorityInventory) { x.ExpiresAt = now.Add(48 * time.Hour) }, func(x *authorityInventory) { x.Arguments = []string{"eth0", "1.1.1.1", "65532"} }, func(x *authorityInventory) { x.Arguments = []string{"eth0", "127.0.0.1", "65532", "8.8.8.0/24"} }} {
		x := good
		change(&x)
		b, s := sign(x)
		if _, e := validateAuthority(key, b, s, good.OuterDaemon, now); e == nil {
			t.Fatalf("invalid authority accepted: %+v", x)
		}
	}
}
