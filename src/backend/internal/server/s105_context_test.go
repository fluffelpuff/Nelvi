package server

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"nelvi/internal/lockservice"
	"nelvi/internal/protocol"
)

func TestS105FileRPCPropagatesGuardToStore(t *testing.T) {
	s, db, admin := fileTestServer(t)
	if response := dispatchFileTest(t, s, admin, "files.list", map[string]any{"scope": "user", "path": "/"}); !response.OK {
		t.Fatalf("prepare folders: %+v", response.Error)
	}
	live := context.Background()
	lost := errors.New("S105 file RPC lock lost")
	guard := lockservice.NewGuard(live, func() {}, time.Hour, func(context.Context) error { return lost })
	defer guard.Release()
	raw, _ := json.Marshal(map[string]any{"scope": "user", "path": "/s105-guard"})
	rc := &requestContext{Context: guard.Context(), server: s, client: &client{clientName: "test", clientInfo: protocol.ClientInfo{Name: "test", Version: "1", Kind: "web"}}, request: protocol.Request{ID: "s105-file", Method: "files.folder.create", Params: raw}, traceID: "s105", startedAt: time.Now().UTC()}
	result, handled := s.dispatchFiles(rc, admin)
	if !handled || result.response.OK || result.response.Error == nil || result.response.Error.Code != "LOCK_LOST" {
		t.Fatalf("lost lock RPC response: %+v", result.response)
	}
	canonical, _, err := s.resolveFilePath(live, rc.request, admin, "user", "/s105-guard", "", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, found, err := db.FileByPath(live, canonical); err != nil || found {
		t.Fatalf("guarded folder committed: %v %v", found, err)
	}
}
