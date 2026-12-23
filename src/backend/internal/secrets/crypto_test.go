package secrets

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAESGCMRoundTripAndAAD(t *testing.T) {
	key := bytes.Repeat([]byte{0x42}, 32)
	protector, err := NewAESGCMProtector(key)
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := protector.Seal([]byte("top-secret"), []byte("secret-id|system||1"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(envelope.Ciphertext, "top-secret") {
		t.Fatal("ciphertext contains plaintext")
	}
	plain, err := protector.Open(envelope, []byte("secret-id|system||1"))
	if err != nil {
		t.Fatal(err)
	}
	if string(plain) != "top-secret" {
		t.Fatalf("unexpected plaintext %q", plain)
	}
	if _, err := protector.Open(envelope, []byte("other-aad")); err == nil {
		t.Fatal("AAD tampering was accepted")
	}
}

func TestLoadMasterKey(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
	key, configured, err := LoadMasterKey(encoded, "")
	if err != nil || !configured || len(key) != 32 {
		t.Fatalf("load key failed: configured=%v len=%d err=%v", configured, len(key), err)
	}
	if _, _, err := LoadMasterKey(encoded, "also-file"); err == nil {
		t.Fatal("ambiguous key sources were accepted")
	}
}

func TestLoadMasterKeyFromFile(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{9}, 32))
	path := filepath.Join(t.TempDir(), "nelvi-master-key")
	if err := os.WriteFile(path, []byte(encoded+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	key, configured, err := LoadMasterKey("", path)
	if err != nil || !configured || len(key) != 32 {
		t.Fatalf("load key file failed: configured=%v len=%d err=%v", configured, len(key), err)
	}
}
