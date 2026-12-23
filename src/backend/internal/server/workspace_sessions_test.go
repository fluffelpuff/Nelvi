package server

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"nelvi/internal/protocol"
	"nelvi/internal/store"
	"nelvi/internal/workspace"
)

func TestWorkspaceAttachReconnectAndFencing(t *testing.T) {
	ws, err := workspace.OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	manager, err := workspace.NewLeaseManager(ws, workspace.LeasePolicy{TTL: 400 * time.Millisecond, RenewBefore: 200 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{workspace: ws, workspaceLeases: manager}
	user := store.PublicUser{ID: "user-a", OrganizationID: "org-a"}

	clientA := &client{connectionID: "conn-a", clientInfo: protocol.ClientInfo{ClientInstanceID: "client-a"}}
	first, err := s.createClientWorkspace(context.Background(), clientA, user)
	if err != nil {
		t.Fatal(err)
	}
	if first.Lease.Generation != 1 || first.Session.OrganizationID != "org-a" {
		t.Fatalf("unexpected first attachment: %#v", first)
	}

	clientB := &client{connectionID: "conn-b", clientInfo: protocol.ClientInfo{ClientInstanceID: "client-b"}}
	if _, err := s.attachClientWorkspace(context.Background(), clientB, user, first.Session.ID, 0); !errors.Is(err, workspace.ErrLeaseHeld) {
		t.Fatalf("second client should be blocked by live lease, got %v", err)
	}

	reconnectedA := &client{connectionID: "conn-a2", clientInfo: protocol.ClientInfo{ClientInstanceID: "client-a"}}
	reconnected, err := s.attachClientWorkspace(context.Background(), reconnectedA, user, first.Session.ID, first.Lease.Generation)
	if err != nil {
		t.Fatal(err)
	}
	if !reconnected.Resumed || reconnected.Lease.Generation != first.Lease.Generation {
		t.Fatalf("reconnect changed fencing generation: %#v", reconnected)
	}

	time.Sleep(500 * time.Millisecond)
	second, err := s.attachClientWorkspace(context.Background(), clientB, user, first.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if second.Lease.Generation <= first.Lease.Generation {
		t.Fatalf("new owner did not advance fencing generation: old=%d new=%d", first.Lease.Generation, second.Lease.Generation)
	}
	if _, err := s.attachClientWorkspace(context.Background(), reconnectedA, user, first.Session.ID, first.Lease.Generation); !errors.Is(err, workspace.ErrLeaseHeld) {
		t.Fatalf("stale owner must be fenced after takeover, got %v", err)
	}
}

func TestWorkspaceAttachEnforcesOrganizationBoundary(t *testing.T) {
	ws, err := workspace.OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	manager, _ := workspace.NewLeaseManager(ws, workspace.LeasePolicy{TTL: time.Minute, RenewBefore: 30 * time.Second})
	s := &Server{workspace: ws, workspaceLeases: manager}
	clientA := &client{connectionID: "conn-a", clientInfo: protocol.ClientInfo{ClientInstanceID: "client-a"}}
	owner := store.PublicUser{ID: "user-a", OrganizationID: "org-a"}
	attachment, err := s.createClientWorkspace(context.Background(), clientA, owner)
	if err != nil {
		t.Fatal(err)
	}

	otherOrg := store.PublicUser{ID: "user-a", OrganizationID: "org-b"}
	otherClient := &client{connectionID: "conn-b", clientInfo: protocol.ClientInfo{ClientInstanceID: "client-b"}}
	if _, err := s.attachClientWorkspace(context.Background(), otherClient, otherOrg, attachment.Session.ID, 0); !errors.Is(err, workspace.ErrNotFound) {
		t.Fatalf("cross-organization attach should be hidden as not found, got %v", err)
	}
}

func TestWorkspaceRecoveryApplySnapshotRevisionAndFencing(t *testing.T) {
	ws, err := workspace.OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	manager, err := workspace.NewLeaseManager(ws, workspace.LeasePolicy{TTL: 400 * time.Millisecond, RenewBefore: 200 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{workspace: ws, workspaceLeases: manager}
	user := store.PublicUser{ID: "user-a", OrganizationID: "org-a"}
	clientA := &client{connectionID: "conn-a", clientInfo: protocol.ClientInfo{ClientInstanceID: "client-a"}}
	attachment, err := s.createClientWorkspace(context.Background(), clientA, user)
	if err != nil {
		t.Fatal(err)
	}

	providers := []workspace.ProviderMutation{{ProviderID: "app:wiki:editor", ProviderKind: "app", SchemaVersion: 1, Payload: json.RawMessage(`{"draft":"hello"}`)}}
	first, err := s.applyClientWorkspaceRecovery(context.Background(), clientA, user, 0, "mutation-1", providers)
	if err != nil {
		t.Fatal(err)
	}
	if first.Revision != 1 || first.Replayed {
		t.Fatalf("unexpected first recovery apply: %#v", first)
	}
	replay, err := s.applyClientWorkspaceRecovery(context.Background(), clientA, user, 0, "mutation-1", providers)
	if err != nil || !replay.Replayed || replay.Revision != first.Revision {
		t.Fatalf("lost-ack retry was not idempotent: %#v %v", replay, err)
	}
	changed := []workspace.ProviderMutation{{ProviderID: "app:wiki:editor", ProviderKind: "app", SchemaVersion: 1, Payload: json.RawMessage(`{"draft":"different"}`)}}
	if _, err := s.applyClientWorkspaceRecovery(context.Background(), clientA, user, 0, "mutation-1", changed); !errors.Is(err, workspace.ErrMutationConflict) {
		t.Fatalf("mutation id reuse should conflict, got %v", err)
	}
	if _, err := s.applyClientWorkspaceRecovery(context.Background(), clientA, user, 0, "mutation-2", providers); !errors.Is(err, workspace.ErrRevisionConflict) {
		t.Fatalf("stale revision should conflict, got %v", err)
	}

	snapshot, err := s.clientWorkspaceRecoverySnapshot(context.Background(), clientA, user)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Session.Revision != 1 || len(snapshot.Providers) != 1 || string(snapshot.Providers[0].Payload) != `{"draft":"hello"}` {
		t.Fatalf("unexpected recovery snapshot: %#v", snapshot)
	}

	time.Sleep(500 * time.Millisecond)
	clientB := &client{connectionID: "conn-b", clientInfo: protocol.ClientInfo{ClientInstanceID: "client-b"}}
	second, err := s.attachClientWorkspace(context.Background(), clientB, user, attachment.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if second.Lease.Generation <= attachment.Lease.Generation {
		t.Fatalf("takeover did not advance generation: %d -> %d", attachment.Lease.Generation, second.Lease.Generation)
	}
	if _, err := s.applyClientWorkspaceRecovery(context.Background(), clientA, user, 1, "old-owner", providers); !errors.Is(err, workspace.ErrLeaseLost) {
		t.Fatalf("old owner recovery write must be fenced, got %v", err)
	}
	if _, ok := clientA.workspaceSnapshot(); ok {
		t.Fatal("stale client grant should be cleared after a fenced write")
	}
}

func TestWorkspaceRecoveryCheckpointIsRevisionBarrierAndFenced(t *testing.T) {
	ws, err := workspace.OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	manager, err := workspace.NewLeaseManager(ws, workspace.LeasePolicy{TTL: 400 * time.Millisecond, RenewBefore: 200 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{workspace: ws, workspaceLeases: manager}
	user := store.PublicUser{ID: "user-a", OrganizationID: "org-a"}
	clientA := &client{connectionID: "conn-a", clientInfo: protocol.ClientInfo{ClientInstanceID: "client-a"}}
	attachment, err := s.createClientWorkspace(context.Background(), clientA, user)
	if err != nil {
		t.Fatal(err)
	}
	providers := []workspace.ProviderMutation{{ProviderID: "app:wiki:editor", ProviderKind: "app", SchemaVersion: 1, Payload: json.RawMessage(`{"draft":"checkpoint"}`)}}
	applied, err := s.applyClientWorkspaceRecovery(context.Background(), clientA, user, 0, "checkpoint-mutation", providers)
	if err != nil {
		t.Fatal(err)
	}
	checkpoint, err := s.checkpointClientWorkspaceRecovery(context.Background(), clientA, user, applied.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if checkpoint.Revision != applied.Revision || checkpoint.CheckpointRevision != applied.Revision {
		t.Fatalf("checkpoint did not fence revision %d: %#v", applied.Revision, checkpoint)
	}
	session, err := ws.GetSession(context.Background(), attachment.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if session.CheckpointRevision != applied.Revision {
		t.Fatalf("durable checkpoint revision=%d want=%d", session.CheckpointRevision, applied.Revision)
	}
	if _, err := s.checkpointClientWorkspaceRecovery(context.Background(), clientA, user, 0); !errors.Is(err, workspace.ErrRevisionConflict) {
		t.Fatalf("stale checkpoint revision should conflict, got %v", err)
	}

	time.Sleep(500 * time.Millisecond)
	clientB := &client{connectionID: "conn-b", clientInfo: protocol.ClientInfo{ClientInstanceID: "client-b"}}
	if _, err := s.attachClientWorkspace(context.Background(), clientB, user, attachment.Session.ID, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.checkpointClientWorkspaceRecovery(context.Background(), clientA, user, applied.Revision); !errors.Is(err, workspace.ErrLeaseLost) {
		t.Fatalf("old owner checkpoint must be fenced, got %v", err)
	}
	if _, ok := clientA.workspaceSnapshot(); ok {
		t.Fatal("stale checkpoint attempt should clear the old client grant")
	}
}

func TestWorkspaceRecoveryMethodsAreCoreOnly(t *testing.T) {
	s := &Server{}
	c := &client{}
	for _, method := range []string{"workspace.recovery.snapshot", "workspace.recovery.apply", "workspace.recovery.checkpoint"} {
		rc := &requestContext{Context: context.Background(), client: c, request: protocol.Request{ID: "req", Method: method, Context: &protocol.ClientContext{AppID: "wiki"}}}
		result, handled := s.dispatchWorkspace(rc, store.PublicUser{ID: "user-a"})
		if !handled || result.response.Error == nil || result.response.Error.Code != "APP_WORKSPACE_CONTROL_DENIED" {
			t.Fatalf("%s must be denied to app contexts: %#v", method, result.response)
		}
	}
}

func TestWorkspaceRestoreOptionsSeparateLockedAndRecoverableSessions(t *testing.T) {
	ws, err := workspace.OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	manager, err := workspace.NewLeaseManager(ws, workspace.LeasePolicy{TTL: time.Minute, RenewBefore: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{workspace: ws, workspaceLeases: manager}
	user := store.PublicUser{ID: "user-a", OrganizationID: "org-a"}
	activeClient := &client{connectionID: "conn-a", clientInfo: protocol.ClientInfo{ClientInstanceID: "client-a"}}
	active, err := s.createClientWorkspace(context.Background(), activeClient, user)
	if err != nil {
		t.Fatal(err)
	}
	suspended, err := ws.Create(context.Background(), workspace.CreateInput{UserID: user.ID, OrganizationID: user.OrganizationID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ws.Create(context.Background(), workspace.CreateInput{UserID: user.ID, OrganizationID: "org-b"}); err != nil {
		t.Fatal(err)
	}

	rc := &requestContext{Context: context.Background(), client: &client{}, request: protocol.Request{ID: "restore-options", Method: "workspace.session.restore-options"}}
	result, handled := s.dispatchWorkspace(rc, user)
	if !handled || !result.response.OK {
		t.Fatalf("restore options dispatch failed: %#v handled=%v", result.response, handled)
	}
	payload, ok := result.response.Result.(map[string]any)
	if !ok {
		t.Fatalf("unexpected restore options result type %T", result.response.Result)
	}
	options, ok := payload["sessions"].([]workspaceRestoreOption)
	if !ok || len(options) != 2 {
		t.Fatalf("unexpected restore options %#v", payload["sessions"])
	}
	byID := map[string]workspaceRestoreOption{}
	for _, option := range options {
		byID[option.ID] = option
	}
	if option := byID[active.Session.ID]; !option.Locked || option.Recoverable || option.Status != workspace.StatusActive || option.LeaseExpiresAt == nil {
		t.Fatalf("active workspace should be locked, got %#v", option)
	}
	if option := byID[suspended.ID]; option.Locked || !option.Recoverable || option.Status != workspace.StatusSuspended {
		t.Fatalf("suspended workspace should be recoverable, got %#v", option)
	}
}

func TestWorkspaceReattachFencesPreviousConnectionImmediately(t *testing.T) {
	ws, err := workspace.OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	manager, err := workspace.NewLeaseManager(ws, workspace.LeasePolicy{TTL: time.Minute, RenewBefore: 20 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{workspace: ws, workspaceLeases: manager}
	user := store.PublicUser{ID: "user-a", OrganizationID: "org-a"}
	oldSocket := &client{connectionID: "conn-old", clientInfo: protocol.ClientInfo{ClientInstanceID: "client-a"}}
	first, err := s.createClientWorkspace(context.Background(), oldSocket, user)
	if err != nil {
		t.Fatal(err)
	}
	newSocket := &client{connectionID: "conn-new", clientInfo: protocol.ClientInfo{ClientInstanceID: "client-a"}}
	reconnected, err := s.attachClientWorkspace(context.Background(), newSocket, user, first.Session.ID, first.Lease.Generation)
	if err != nil {
		t.Fatal(err)
	}
	if reconnected.Lease.Generation != first.Lease.Generation {
		t.Fatalf("reattach unexpectedly changed generation: %d -> %d", first.Lease.Generation, reconnected.Lease.Generation)
	}

	providers := []workspace.ProviderMutation{{ProviderID: "app:a", ProviderKind: "app", SchemaVersion: 1, Payload: json.RawMessage(`{"draft":"new"}`)}}
	if _, err := s.applyClientWorkspaceRecovery(context.Background(), oldSocket, user, 0, "old-socket", providers); !errors.Is(err, workspace.ErrLeaseLost) {
		t.Fatalf("previous websocket was not fenced after reattach: %v", err)
	}
	if _, ok := oldSocket.workspaceSnapshot(); ok {
		t.Fatal("previous websocket retained stale workspace grant")
	}
	if _, err := s.applyClientWorkspaceRecovery(context.Background(), newSocket, user, 0, "new-socket", providers); err != nil {
		t.Fatalf("new websocket should own workspace: %v", err)
	}
}

func TestWorkspaceRecoveryPayloadBytesCountsJSONPayloadsOnly(t *testing.T) {
	providers := []workspace.ProviderMutation{
		{ProviderID: "a", ProviderKind: "app", SchemaVersion: 1, Payload: json.RawMessage(`{"x":1}`)},
		{ProviderID: "b", ProviderKind: "window", SchemaVersion: 1, Payload: json.RawMessage(`{"draft":"hello"}`)},
	}
	want := len(providers[0].Payload) + len(providers[1].Payload)
	if got := workspaceRecoveryPayloadBytes(providers); got != want {
		t.Fatalf("payload bytes=%d want=%d", got, want)
	}
}

// The restore picker is deliberately re-queryable. It must reflect an expired
// lease without waiting for background cleanup and must never lose the saved
// provider revision during the ownership hand-off.
func TestWorkspaceRestoreOptionsUnlockAfterLeaseExpiryWithoutCleanup(t *testing.T) {
	ctx := context.Background()
	ws, err := workspace.OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	manager, err := workspace.NewLeaseManager(ws, workspace.LeasePolicy{TTL: 400 * time.Millisecond, RenewBefore: 150 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{workspace: ws, workspaceLeases: manager}
	user := store.PublicUser{ID: "restore-user", OrganizationID: "restore-org"}
	clientA := &client{connectionID: "conn-a", clientInfo: protocol.ClientInfo{ClientInstanceID: "client-a"}}
	attached, err := s.createClientWorkspace(ctx, clientA, user)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.applyClientWorkspaceRecovery(ctx, clientA, user, 0, "draft-1", []workspace.ProviderMutation{{ProviderID: "editor", ProviderKind: "app", SchemaVersion: 1, Payload: json.RawMessage(`{"draft":"preserved"}`)}})
	if err != nil {
		t.Fatal(err)
	}

	options := func() []workspaceRestoreOption {
		t.Helper()
		rc := &requestContext{Context: ctx, client: &client{}, request: protocol.Request{ID: "restore", Method: "workspace.session.restore-options"}}
		result, handled := s.dispatchWorkspace(rc, user)
		if !handled || !result.response.OK {
			t.Fatalf("restore options unavailable: %+v", result.response)
		}
		payload, ok := result.response.Result.(map[string]any)
		if !ok {
			t.Fatalf("unexpected payload: %#v", result.response.Result)
		}
		items, ok := payload["sessions"].([]workspaceRestoreOption)
		if !ok {
			t.Fatalf("unexpected options: %#v", payload["sessions"])
		}
		return items
	}
	initial := options()
	if len(initial) != 1 || !initial[0].Locked || initial[0].Recoverable || initial[0].LeaseExpiresAt == nil {
		t.Fatalf("live lease must be locked: %+v", initial)
	}
	time.Sleep(475 * time.Millisecond)
	expired := options()
	if len(expired) != 1 || expired[0].Locked || !expired[0].Recoverable || expired[0].Status != workspace.StatusSuspended || expired[0].Revision != 1 {
		t.Fatalf("expired lease must be recoverable without cleanup: %+v", expired)
	}
	clientB := &client{connectionID: "conn-b", clientInfo: protocol.ClientInfo{ClientInstanceID: "client-b"}}
	second, err := s.attachClientWorkspace(ctx, clientB, user, attached.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if second.Lease.Generation <= attached.Lease.Generation {
		t.Fatal("new owner must advance generation")
	}
	if _, err := s.applyClientWorkspaceRecovery(ctx, clientA, user, 1, "stale-draft", []workspace.ProviderMutation{{ProviderID: "editor", ProviderKind: "app", SchemaVersion: 1, Payload: json.RawMessage(`{"draft":"stale"}`)}}); !errors.Is(err, workspace.ErrLeaseLost) {
		t.Fatalf("stale client must not write: %v", err)
	}
	snapshot, err := s.clientWorkspaceRecoverySnapshot(ctx, clientB, user)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Session.Revision != 1 || len(snapshot.Providers) != 1 || string(snapshot.Providers[0].Payload) != `{"draft":"preserved"}` {
		t.Fatalf("recovered draft lost during takeover: %+v", snapshot)
	}
}

// RC12.115: an authenticated session takeover must atomically fence the
// previous connection, even when its lease is still alive.
func TestRC12115ExplicitTakeoverFencesOldOwner(t *testing.T) {
	ctx := context.Background()
	ws, err := workspace.OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	manager, err := workspace.NewLeaseManager(ws, workspace.LeasePolicy{TTL: time.Minute, RenewBefore: time.Second, RecoveryRetention: 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{workspace: ws, workspaceLeases: manager}
	user := store.PublicUser{ID: "owner", OrganizationID: "org"}
	a := &client{connectionID: "connection-a", clientInfo: protocol.ClientInfo{ClientInstanceID: "instance-a"}}
	original, err := s.createClientWorkspace(ctx, a, user)
	if err != nil {
		t.Fatal(err)
	}
	b := &client{connectionID: "connection-b", clientInfo: protocol.ClientInfo{ClientInstanceID: "instance-b"}}
	replacement, err := s.takeoverClientWorkspace(ctx, b, user, original.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if replacement.Session.ID != original.Session.ID || replacement.Lease.Generation <= original.Lease.Generation || !replacement.Resumed {
		t.Fatalf("unexpected takeover %#v", replacement)
	}
	if _, err := s.applyClientWorkspaceRecovery(ctx, a, user, 0, "old-write", []workspace.ProviderMutation{{ProviderID: "old", ProviderKind: "app", SchemaVersion: 1, Payload: json.RawMessage(`{"stale":true}`)}}); !errors.Is(err, workspace.ErrLeaseLost) {
		t.Fatalf("old connection still writes: %v", err)
	}
	if _, err := s.checkpointClientWorkspaceRecovery(ctx, a, user, 0); !errors.Is(err, workspace.ErrLeaseLost) {
		t.Fatalf("old connection still checkpoints: %v", err)
	}
	if _, err := manager.RenewOnHeartbeat(ctx, original.Lease, a.connectionID); !errors.Is(err, workspace.ErrLeaseLost) {
		t.Fatalf("old connection still renews: %v", err)
	}
	if _, err := s.attachClientWorkspace(ctx, a, user, original.Session.ID, original.Lease.Generation); !errors.Is(err, workspace.ErrLeaseHeld) {
		t.Fatalf("stale reconnect must fail: %v", err)
	}
	if _, err := s.applyClientWorkspaceRecovery(ctx, b, user, 0, "new-write", []workspace.ProviderMutation{{ProviderID: "new", ProviderKind: "app", SchemaVersion: 1, Payload: json.RawMessage(`{"valid":true}`)}}); err != nil {
		t.Fatalf("new owner could not write: %v", err)
	}
}

func TestRC12115TakeoverCannotCrossUserOrOrganization(t *testing.T) {
	ctx := context.Background()
	ws, err := workspace.OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	manager, _ := workspace.NewLeaseManager(ws, workspace.LeasePolicy{TTL: time.Minute, RenewBefore: time.Second})
	s := &Server{workspace: ws, workspaceLeases: manager}
	a := &client{connectionID: "conn-a", clientInfo: protocol.ClientInfo{ClientInstanceID: "instance-a"}}
	owned, err := s.createClientWorkspace(ctx, a, store.PublicUser{ID: "alice", OrganizationID: "org-a"})
	if err != nil {
		t.Fatal(err)
	}
	b := &client{connectionID: "conn-b", clientInfo: protocol.ClientInfo{ClientInstanceID: "instance-b"}}
	for _, user := range []store.PublicUser{{ID: "bob", OrganizationID: "org-a"}, {ID: "alice", OrganizationID: "org-b"}} {
		if _, err := s.takeoverClientWorkspace(ctx, b, user, owned.Session.ID); !errors.Is(err, workspace.ErrNotFound) {
			t.Fatalf("foreign owner accessible: %#v: %v", user, err)
		}
	}
	if _, err := ws.EndOwnedSessions(ctx, workspace.EndOwnedInput{UserID: "alice", OrganizationID: "org-b", Now: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	session, err := ws.GetSession(ctx, owned.Session.ID)
	if err != nil || !session.HasActiveLeaseAt(time.Now().UTC()) {
		t.Fatalf("foreign org closed session %#v %v", session, err)
	}
}

func TestRC12115CloseAllExistingSessionsPreservesOtherTenants(t *testing.T) {
	ctx := context.Background()
	ws, err := workspace.OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	manager, _ := workspace.NewLeaseManager(ws, workspace.LeasePolicy{TTL: time.Minute, RenewBefore: time.Second})
	s := &Server{workspace: ws, workspaceLeases: manager}
	user := store.PublicUser{ID: "alice", OrganizationID: "org-a"}
	a := &client{connectionID: "conn-a", clientInfo: protocol.ClientInfo{ClientInstanceID: "instance-a"}}
	original, err := s.createClientWorkspace(ctx, a, user)
	if err != nil {
		t.Fatal(err)
	}
	_, err = ws.Create(ctx, workspace.CreateInput{UserID: "alice", OrganizationID: "org-a"})
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := ws.Create(ctx, workspace.CreateInput{UserID: "alice", OrganizationID: "org-b"})
	if err != nil {
		t.Fatal(err)
	}
	b := &client{connectionID: "conn-b", clientInfo: protocol.ClientInfo{ClientInstanceID: "instance-b"}}
	rc := &requestContext{Context: ctx, client: b, request: protocol.Request{ID: "replace", Method: "workspace.session.close-and-create"}}
	result, handled := s.dispatchWorkspace(rc, user)
	if !handled || !result.response.OK {
		t.Fatalf("replace failed: %#v", result.response)
	}
	if _, err := ws.GetSession(ctx, foreign.ID); err != nil {
		t.Fatal(err)
	}
	prior, err := ws.GetSession(ctx, original.Session.ID)
	if err != nil || prior.Status != workspace.StatusEnded {
		t.Fatalf("original still active %#v %v", prior, err)
	}
	if _, err := s.applyClientWorkspaceRecovery(ctx, a, user, 0, "after-end", []workspace.ProviderMutation{{ProviderID: "p", ProviderKind: "app", SchemaVersion: 1, Payload: json.RawMessage(`{}`)}}); !errors.Is(err, workspace.ErrEnded) {
		t.Fatalf("ended workspace accepted write: %v", err)
	}
	sessions, err := ws.ListRecoverable(ctx, user.ID, user.OrganizationID)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("expected only fresh session: %d %v", len(sessions), err)
	}
}
