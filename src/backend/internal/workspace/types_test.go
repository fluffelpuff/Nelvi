package workspace

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestLeaseValidAtRequiresOwnerGenerationAndFutureExpiry(t *testing.T) {
	now := time.Now().UTC()
	lease := Lease{ClientInstanceID: "client-a", ConnectionID: "conn-a", Generation: 3, ExpiresAt: now.Add(time.Minute)}
	if !lease.ValidAt(now) {
		t.Fatal("expected lease to be valid")
	}
	lease.Generation = 0
	if lease.ValidAt(now) {
		t.Fatal("generation zero must never be a valid fenced lease")
	}
}

func TestValidateApplyInputKeepsRecoveryMutationExplicitAndBounded(t *testing.T) {
	input := ApplyInput{
		SessionID: "workspace-a", ClientInstanceID: "client-a", ConnectionID: "conn-a", LeaseGeneration: 2,
		ExpectedRevision: 7, MutationID: "mutation-a",
		Providers: []ProviderMutation{{ProviderID: "app:editor", ProviderKind: "app", SchemaVersion: 1, Payload: json.RawMessage(`{"draft":"hello"}`)}},
	}
	if err := ValidateApplyInput(input); err != nil {
		t.Fatalf("valid mutation rejected: %v", err)
	}
	input.Providers[0].Payload = json.RawMessage(`{"broken"`)
	if err := ValidateApplyInput(input); !errors.Is(err, ErrInvalidMutation) {
		t.Fatalf("invalid JSON should produce ErrInvalidMutation, got %v", err)
	}
}

func TestCheckpointRevisionCannotBeModeledAsDirtyState(t *testing.T) {
	// This test intentionally documents the RC7 invariant in the type system:
	// checkpoint/recovery types contain no domain dirty/clean flag. A successful
	// recovery acknowledgement therefore cannot implicitly mark domain data saved.
	value := Checkpoint{SessionID: "workspace-a", Revision: 4, CheckpointRevision: 4, CreatedAt: time.Now().UTC()}
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) == "" {
		t.Fatal("checkpoint must serialize")
	}
	if json.Valid(raw) == false {
		t.Fatal("checkpoint serialization must be valid JSON")
	}
	var doc map[string]any
	_ = json.Unmarshal(raw, &doc)
	if _, exists := doc["dirty"]; exists {
		t.Fatal("recovery checkpoint must never carry domain dirty state")
	}
}
