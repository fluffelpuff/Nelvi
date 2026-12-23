package repository

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"nelvi/internal/nar"
)

const (
	// Strict mode requires a valid NAR signature from a pinned publisher key.
	TrustRequired = "require-trusted"
	// Legacy mode is an explicit compatibility exception. It does not turn an
	// invalid NAR signature into a valid one, nor permit key substitution for
	// any publisher whose key has already been pinned.
	TrustLegacy = "legacy"
)

type PublisherKey struct {
	Publisher   string `json:"publisher"`
	KeyID       string `json:"keyId"`
	PublicKey   string `json:"publicKey"`
	Fingerprint string `json:"fingerprint"`
}

func publicKeyBytes(input string) ([]byte, error) {
	raw := strings.TrimSpace(input)
	if raw == "" {
		return nil, errors.New("publisher public key is required")
	}
	var decoded []byte
	var err error
	if len(raw) == ed25519.PublicKeySize*2 {
		decoded, err = hex.DecodeString(raw)
	} else {
		decoded, err = base64.StdEncoding.DecodeString(raw)
		if err != nil {
			decoded, err = base64.RawStdEncoding.DecodeString(raw)
		}
	}
	if err != nil || len(decoded) != ed25519.PublicKeySize {
		return nil, errors.New("publisher key must be a 32-byte Ed25519 key (hex or base64)")
	}
	return decoded, nil
}

func (s *Service) TrustKey(repoID, publisher, keyID, input string) (Source, error) {
	publisher = strings.TrimSpace(publisher)
	keyID = strings.TrimSpace(keyID)
	if publisher == "" || len(publisher) > 160 || strings.ContainsAny(publisher, "\r\n") {
		return Source{}, errors.New("valid publisher name required")
	}
	if keyID == "" || len(keyID) > 128 || !nar.ValidIdentifier(keyID) {
		return Source{}, errors.New("valid NAR key ID required")
	}
	key, err := publicKeyBytes(input)
	if err != nil {
		return Source{}, err
	}
	digest := sha256.Sum256(key)
	candidate := PublisherKey{Publisher: publisher, KeyID: keyID, PublicKey: hex.EncodeToString(key), Fingerprint: hex.EncodeToString(digest[:])}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.st.Sources {
		source := &s.st.Sources[i]
		if source.ID != repoID {
			continue
		}
		if source.Builtin {
			return Source{}, errors.New("builtin repository trust cannot be edited")
		}
		for _, old := range source.TrustedKeys {
			if old.Publisher == publisher && old.KeyID == keyID {
				if old.PublicKey == candidate.PublicKey {
					return *source, nil
				}
				return Source{}, errors.New("publisher key ID already pinned: use a new key ID for rotation")
			}
		}
		source.TrustedKeys = append(source.TrustedKeys, candidate)
		return *source, s.saveLocked()
	}
	return Source{}, errors.New("repository not found")
}

func (s *Service) UntrustKey(repoID, publisher, keyID string) (Source, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if repoID == LocalPublisherScope {
		return s.revokeLocalPublisherLocked(publisher, keyID)
	}
	for i := range s.st.Sources {
		source := &s.st.Sources[i]
		if source.ID != repoID {
			continue
		}
		if source.Builtin {
			return Source{}, errors.New("builtin repository trust cannot be edited")
		}
		for j, key := range source.TrustedKeys {
			if key.Publisher == publisher && key.KeyID == keyID {
				old, revoked := source.TrustedKeys, s.st.RevokedLocalPublisherKeys
				source.TrustedKeys = append(append([]PublisherKey(nil), old[:j]...), old[j+1:]...)
				s.st.RevokedLocalPublisherKeys = append(append([]PublisherKey(nil), revoked...), key)
				if err := s.saveLocked(); err != nil {
					source.TrustedKeys = old
					s.st.RevokedLocalPublisherKeys = revoked
					return Source{}, err
				}
				return *source, nil
			}
		}
		return Source{}, errors.New("publisher key not found")
	}
	return Source{}, errors.New("repository not found")
}

func (s *Service) SetTrustMode(repoID, mode string) (Source, error) {
	if mode != TrustRequired && mode != TrustLegacy {
		return Source{}, errors.New("unsupported repository trust policy")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.st.Sources {
		source := &s.st.Sources[i]
		if source.ID != repoID {
			continue
		}
		if source.Builtin {
			return Source{}, errors.New("builtin repository trust cannot be edited")
		}
		source.TrustMode = mode
		return *source, s.saveLocked()
	}
	return Source{}, errors.New("repository not found")
}

// VerifyArtifact must be called by the Core AFTER downloading and BEFORE
// installation. A self-signed, cryptographically valid NAR is not inherently
// trusted: a publisher's administrator-pinned public key is the trust anchor.
func (s *Service) VerifyArtifact(entry Entry, raw []byte) error {
	doc, err := nar.Decode(raw) // Also rejects malformed and invalid signatures.
	if err != nil {
		return fmt.Errorf("NAR signature or document invalid: %w", err)
	}
	if doc.ID != entry.ID || doc.Version != entry.Version || formatKind(doc.Format) != entry.Kind {
		return errors.New("signed artifact identity does not match catalog")
	}
	if strings.TrimSpace(doc.Metadata.Publisher) != strings.TrimSpace(entry.Publisher) {
		return errors.New("artifact publisher does not match repository index")
	}
	s.mu.Lock()
	var source Source
	found := false
	for _, candidate := range s.st.Sources {
		if candidate.ID == entry.RepositoryID {
			source = candidate
			found = true
			break
		}
	}
	s.mu.Unlock()
	if !found || !source.Enabled {
		return errors.New("repository not found or disabled")
	}
	if source.Builtin {
		return nil
	}
	pinnedPublisher := false
	trusted := false
	for _, key := range source.TrustedKeys {
		if key.Publisher != doc.Metadata.Publisher {
			continue
		}
		pinnedPublisher = true
		if matchesPublisherKey(doc, key) {
			trusted = true
			break
		}
	}
	if trusted {
		return nil
	}
	if pinnedPublisher {
		return errors.New("publisher signature key is not trusted for this repository")
	}
	if source.TrustMode == TrustLegacy {
		return nil
	}
	if doc.Signature == nil {
		return errors.New("repository requires a signed NAR artifact from a trusted publisher")
	}
	return errors.New("repository publisher has no trusted signing key")
}

func formatKind(format string) string {
	switch format {
	case nar.FormatApp:
		return "app"
	case nar.FormatService:
		return "service"
	case nar.FormatAddon:
		return "addon"
	case nar.FormatBundle:
		return "bundle"
	}
	return ""
}

// matchesPublisherKey is shared by catalog verification and the stricter
// native-image trust path. A decoded self-signed package is not sufficient.
func matchesPublisherKey(doc *nar.Document, key PublisherKey) bool {
	if doc.Metadata.Publisher != key.Publisher || doc.Signature == nil || doc.Signature.Algorithm != "ed25519" || doc.Signature.KeyID != key.KeyID {
		return false
	}
	public, err := hex.DecodeString(key.PublicKey)
	return err == nil && subtle.ConstantTimeCompare(public, doc.Signature.PublicKey) == 1
}

// NativePublisherTrust only accepts a currently pinned key of an enabled
// strict repository. For a catalog install the repository is explicitly bound;
// for an administrator's file/inbox install an existing strict trust anchor
// may establish the same publisher. Builtin/legacy bypasses do not count.
func (s *Service) NativePublisherTrust(raw []byte, repositoryID string) (PublisherKey, string, error) {
	doc, err := nar.Decode(raw)
	if err != nil {
		return PublisherKey{}, "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if repositoryID == "" || repositoryID == LocalPublisherScope {
		candidate, e := localCandidate(doc)
		if e != nil || s.localKeyRejectedLocked(candidate) {
			return PublisherKey{}, "", ErrLocalPublisherRejected
		}
		for _, key := range s.st.LocalPublisherKeys {
			if matchesPublisherKey(doc, key) {
				return key, LocalPublisherScope, nil
			}
		}
		if repositoryID == LocalPublisherScope {
			return PublisherKey{}, "", ErrLocalPublisherConfirmation
		}
	}
	for _, source := range s.st.Sources {
		if !source.Enabled || source.Builtin || source.TrustMode != TrustRequired || (repositoryID != "" && source.ID != repositoryID) {
			continue
		}
		for _, key := range source.TrustedKeys {
			if matchesPublisherKey(doc, key) {
				return key, source.ID, nil
			}
		}
	}
	return PublisherKey{}, "", errors.New("native image publisher has no strict trusted signing key")
}

// Used when the durable native image job resumes after a Core restart.
// A revoked or disabled repository cannot start a new preparation job.
func (s *Service) NativePublisherKeyCurrent(repositoryID, publisher, fingerprint string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if repositoryID == LocalPublisherScope {
		for _, key := range s.st.LocalPublisherKeys {
			if key.Publisher == publisher && key.Fingerprint == fingerprint && !s.localKeyRejectedLocked(key) {
				return true
			}
		}
		return false
	}
	for _, source := range s.st.Sources {
		if source.ID != repositoryID || !source.Enabled || source.Builtin || source.TrustMode != TrustRequired {
			continue
		}
		for _, key := range source.TrustedKeys {
			if key.Publisher == publisher && key.Fingerprint == fingerprint {
				return true
			}
		}
	}
	return false
}
