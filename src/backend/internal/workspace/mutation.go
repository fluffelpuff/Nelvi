package workspace

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"hash"
)

// MutationDigest binds an idempotency key to the exact logical recovery batch.
// A retried batch may reuse mutationId only when expectedRevision and provider
// contents are byte-for-byte identical.
func MutationDigest(input ApplyInput) string {
	h := sha256.New()
	writeUint64(h, input.ExpectedRevision)
	for _, provider := range input.Providers {
		writeBytes(h, []byte(provider.ProviderID))
		writeBytes(h, []byte(provider.ProviderKind))
		writeUint64(h, uint64(provider.SchemaVersion))
		writeBytes(h, provider.Payload)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func writeUint64(h hash.Hash, value uint64) {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], value)
	_, _ = h.Write(buf[:])
}

func writeBytes(h hash.Hash, value []byte) {
	writeUint64(h, uint64(len(value)))
	_, _ = h.Write(value)
}
