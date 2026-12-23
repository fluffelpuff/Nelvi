package protocol

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestIdentifiers(t *testing.T) {
	for _, id := range []string{"req-1", "nelvi:abc.123", "A_1"} {
		if !ValidateID(id) {
			t.Fatalf("valid id rejected: %s", id)
		}
	}
	for _, id := range []string{"", " space", "x/y"} {
		if ValidateID(id) {
			t.Fatalf("invalid id accepted: %q", id)
		}
	}
	if !ValidateMethod("users.create") || !ValidateMethod("app-1.command_v2") {
		t.Fatal("valid method rejected")
	}
	if ValidateMethod("Users.Create") || ValidateMethod("bad method") {
		t.Fatal("invalid method accepted")
	}
	if !ValidateIdempotencyKey("") || !ValidateIdempotencyKey("entity-create:01HZX") || ValidateIdempotencyKey("bad key") {
		t.Fatal("idempotency key validation failed")
	}
}

func TestProtocolSupport(t *testing.T) {
	if !Supports([]string{"future/9", Name}) {
		t.Fatal("protocol v1 should be negotiated")
	}
	if Supports([]string{"future/9"}) {
		t.Fatal("unsupported protocol accepted")
	}
}

func TestClientContextCarriesNARWindowIdentity(t *testing.T) {
	ctx := ClientContext{BundleID: "com.example.product", AppID: "com.example.notes", AppInstanceID: "instance-1", WindowID: "window-1", WindowType: "editor"}
	raw, err := json.Marshal(ctx)
	if err != nil {
		t.Fatal(err)
	}
	encoded := string(raw)
	for _, want := range []string{"\"bundleId\":\"com.example.product\"", "\"appId\":\"com.example.notes\"", "\"appInstanceId\":\"instance-1\"", "\"windowId\":\"window-1\"", "\"windowType\":\"editor\""} {
		if !strings.Contains(encoded, want) {
			t.Fatalf("client context missing %s: %s", want, encoded)
		}
	}
}

func TestHelloCarriesWorkspaceResumeFence(t *testing.T) {
	hello := Hello{
		Protocol:  Name,
		Type:      "hello",
		ID:        "hello-1",
		Supported: []string{Name},
		Client:    ClientInfo{Name: "nelvi-web", Version: "test", ClientInstanceID: "client-a"},
		Resume: &Resume{
			SessionToken: "auth-token",
			Workspace:    &WorkspaceResume{SessionID: "workspace-1", LeaseGeneration: 7},
		},
	}
	raw, err := json.Marshal(hello)
	if err != nil {
		t.Fatal(err)
	}
	encoded := string(raw)
	for _, want := range []string{"\"workspace\"", "\"sessionId\":\"workspace-1\"", "\"leaseGeneration\":7", "\"clientInstanceId\":\"client-a\""} {
		if !strings.Contains(encoded, want) {
			t.Fatalf("workspace resume handshake missing %s: %s", want, encoded)
		}
	}
}
