package secrets

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nelvi/internal/store"
)

func TestServiceEncryptsStateAndNeverNeedsFrontendReadback(t *testing.T) {
	dir := t.TempDir()
	dataStore, _, err := store.Open(dir, "admin", "LongEnoughPassword123!")
	if err != nil {
		t.Fatal(err)
	}
	protector, err := NewAESGCMProtector(bytes.Repeat([]byte{0x33}, 32))
	if err != nil {
		t.Fatal(err)
	}
	service := NewService(dataStore, protector, 1024, 100)
	created, err := service.Create(context.Background(), CreateInput{Name: "smtp-password", Scope: store.SecretScopeSystem, Value: "DO-NOT-LEAK-PLAINTEXT"}, store.SecretAuditContext{UserID: "admin-id", Username: "admin", RequestID: "req-create"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(created.Reference, "secret://sec-") || created.Revision != 1 {
		t.Fatalf("unexpected metadata: %+v", created)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "nelvi-state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("DO-NOT-LEAK-PLAINTEXT")) {
		t.Fatal("plaintext secret leaked into persisted state")
	}
	if bytes.Contains(raw, []byte(`"value"`)) {
		t.Fatal("state contains a plaintext-style secret value field")
	}
	plain, err := service.Resolve(context.Background(), created.Reference, ResolveContext{ConsumerKind: "network", ConsumerID: "smoke", Purpose: "authorization header"}, store.SecretAuditContext{RequestID: "req-resolve"})
	if err != nil {
		t.Fatal(err)
	}
	if string(plain) != "DO-NOT-LEAK-PLAINTEXT" {
		t.Fatalf("unexpected resolved value %q", plain)
	}
	clear(plain)
	audit, err := service.Audit(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(audit) != 2 || audit[0].Action != "resolve" || audit[1].Action != "create" {
		t.Fatalf("unexpected secret audit: %+v", audit)
	}
	if audit[0].ConsumerKind != "network" || audit[0].Purpose != "authorization header" {
		t.Fatalf("resolve consumer audit missing: %+v", audit[0])
	}
}

func TestExistingSecretsRequireCorrectMasterKey(t *testing.T) {
	dir := t.TempDir()
	dataStore, _, err := store.Open(dir, "admin", "LongEnoughPassword123!")
	if err != nil {
		t.Fatal(err)
	}
	protector, _ := NewAESGCMProtector(bytes.Repeat([]byte{1}, 32))
	service := NewService(dataStore, protector, 1024, 100)
	if _, err := service.Create(context.Background(), CreateInput{Name: "api", Scope: store.SecretScopeSystem, Value: "abc"}, store.SecretAuditContext{}); err != nil {
		t.Fatal(err)
	}
	locked := NewService(dataStore, nil, 1024, 100)
	if err := locked.ValidateExisting(context.Background()); err == nil || !strings.Contains(err.Error(), "locked") {
		t.Fatalf("missing key was accepted: %v", err)
	}
	wrong, _ := NewAESGCMProtector(bytes.Repeat([]byte{2}, 32))
	wrongService := NewService(dataStore, wrong, 1024, 100)
	if err := wrongService.ValidateExisting(context.Background()); err == nil || !strings.Contains(err.Error(), "current key") {
		t.Fatalf("wrong key was accepted: %v", err)
	}
	if err := service.ValidateExisting(context.Background()); err != nil {
		t.Fatalf("correct key rejected: %v", err)
	}
}
