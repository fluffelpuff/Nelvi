package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

const (
	AlgorithmAES256GCM = "aes-256-gcm-v1"
	masterKeyBytes     = 32
)

type Envelope struct {
	Algorithm  string `json:"algorithm"`
	KeyID      string `json:"keyId"`
	Nonce      string `json:"nonce"`
	Ciphertext string `json:"ciphertext"`
}

// Protector is the crypto boundary used by the Secrets Service. A future KMS/
// Vault adapter can implement this interface without changing the store or RPC
// contract. The built-in provider uses AES-256-GCM from the Go standard library.
type Protector interface {
	Provider() string
	KeyID() string
	Seal(plaintext, associatedData []byte) (Envelope, error)
	Open(envelope Envelope, associatedData []byte) ([]byte, error)
}

type AESGCMProtector struct {
	aead  cipher.AEAD
	keyID string
}

func NewAESGCMProtector(key []byte) (*AESGCMProtector, error) {
	if len(key) != masterKeyBytes {
		return nil, fmt.Errorf("Nelvi secrets master key must be exactly %d bytes", masterKeyBytes)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(key)
	return &AESGCMProtector{aead: aead, keyID: hex.EncodeToString(digest[:8])}, nil
}

func (p *AESGCMProtector) Provider() string { return AlgorithmAES256GCM }
func (p *AESGCMProtector) KeyID() string    { return p.keyID }

func (p *AESGCMProtector) Seal(plaintext, associatedData []byte) (Envelope, error) {
	if len(plaintext) == 0 {
		return Envelope{}, errors.New("secret value must not be empty")
	}
	nonce := make([]byte, p.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return Envelope{}, err
	}
	ciphertext := p.aead.Seal(nil, nonce, plaintext, associatedData)
	return Envelope{
		Algorithm:  AlgorithmAES256GCM,
		KeyID:      p.keyID,
		Nonce:      base64.RawStdEncoding.EncodeToString(nonce),
		Ciphertext: base64.RawStdEncoding.EncodeToString(ciphertext),
	}, nil
}

func (p *AESGCMProtector) Open(envelope Envelope, associatedData []byte) ([]byte, error) {
	if envelope.Algorithm != AlgorithmAES256GCM {
		return nil, fmt.Errorf("unsupported secret envelope algorithm %q", envelope.Algorithm)
	}
	if envelope.KeyID != "" && envelope.KeyID != p.keyID {
		return nil, fmt.Errorf("secret was encrypted with master key %s, current key is %s", envelope.KeyID, p.keyID)
	}
	nonce, err := base64.RawStdEncoding.DecodeString(envelope.Nonce)
	if err != nil {
		return nil, fmt.Errorf("decode secret nonce: %w", err)
	}
	if len(nonce) != p.aead.NonceSize() {
		return nil, errors.New("invalid secret nonce size")
	}
	ciphertext, err := base64.RawStdEncoding.DecodeString(envelope.Ciphertext)
	if err != nil {
		return nil, fmt.Errorf("decode secret ciphertext: %w", err)
	}
	plaintext, err := p.aead.Open(nil, nonce, ciphertext, associatedData)
	if err != nil {
		return nil, errors.New("secret authentication failed")
	}
	return plaintext, nil
}

// LoadMasterKey accepts a base64 encoded 32-byte key. File-based keys are
// preferred for containers so the key does not have to appear in process env.
// If neither source is configured, (nil, false, nil) is returned and Nelvi can
// start in a locked state as long as no encrypted secrets already exist.
func LoadMasterKey(encoded, file string) ([]byte, bool, error) {
	encoded = strings.TrimSpace(encoded)
	file = strings.TrimSpace(file)
	if encoded != "" && file != "" {
		return nil, false, errors.New("configure only one of NELVI_SECRETS_MASTER_KEY or NELVI_SECRETS_MASTER_KEY_FILE")
	}
	if file != "" {
		raw, err := os.ReadFile(file)
		if err != nil {
			return nil, false, fmt.Errorf("read Nelvi secrets master key file: %w", err)
		}
		encoded = strings.TrimSpace(string(raw))
		if encoded == "" {
			return nil, false, errors.New("Nelvi secrets master key file is empty")
		}
	}
	if encoded == "" {
		return nil, false, nil
	}
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, false, fmt.Errorf("Nelvi secrets master key must be standard base64: %w", err)
	}
	if len(key) != masterKeyBytes {
		return nil, false, fmt.Errorf("Nelvi secrets master key must decode to %d bytes", masterKeyBytes)
	}
	return key, true, nil
}

func GenerateMasterKey() (string, error) {
	key := make([]byte, masterKeyBytes)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(key), nil
}
