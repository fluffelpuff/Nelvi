package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"nelvi/internal/persistence"
	"nelvi/internal/statebackend"
	"nelvi/internal/store"
)

type s1eFileReadFault struct {
	persistence.Repository
	fileUnavailable  bool
	quotaUnavailable bool
}

func (f *s1eFileReadFault) FileByID(ctx context.Context, id string) (store.FileRecord, bool, error) {
	if f.fileUnavailable {
		return store.FileRecord{}, false, statebackend.ErrUnavailable
	}
	return f.Repository.FileByID(ctx, id)
}
func (f *s1eFileReadFault) StorageQuota(ctx context.Context, kind, id string) (int64, error) {
	if f.quotaUnavailable {
		return 0, statebackend.ErrUnavailable
	}
	return f.Repository.StorageQuota(ctx, kind, id)
}

func TestS1eFileRPCAndDownloadUnavailable(t *testing.T) {
	s, db, user := fileTestServer(t)
	payload := []byte("persistent test content")
	issued := dispatchFileTest(t, s, user, "files.upload.create", map[string]any{"scope": "user", "path": "read-contract.txt", "size": len(payload)})
	if !issued.OK {
		t.Fatalf("upload ticket: %+v", issued.Error)
	}
	upload := httptest.NewRequest(http.MethodPut, "/_nelvi/files/upload", bytes.NewReader(payload))
	upload.Header.Set("Authorization", "NelviFile "+issued.Result.(map[string]any)["transferToken"].(string))
	received := httptest.NewRecorder()
	s.fileDataHandler().ServeHTTP(received, upload)
	if received.Code != http.StatusCreated {
		t.Fatalf("upload: %d %s", received.Code, received.Body.String())
	}
	var file store.FileRecord
	if err := json.Unmarshal(received.Body.Bytes(), &file); err != nil {
		t.Fatal(err)
	}
	ticket := dispatchFileTest(t, s, user, "files.download.create", map[string]any{"id": file.ID})
	if !ticket.OK {
		t.Fatalf("download ticket: %+v", ticket.Error)
	}
	out := ticket.Result.(map[string]any)
	download := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, out["downloadUrl"].(string), nil)
		req.Header.Set("Authorization", "NelviFile "+out["transferToken"].(string))
		rr := httptest.NewRecorder()
		s.fileDataHandler().ServeHTTP(rr, req)
		return rr
	}
	fault := &s1eFileReadFault{Repository: db, fileUnavailable: true}
	s.store = fault
	failed := dispatchFileTest(t, s, user, "files.download.create", map[string]any{"id": file.ID})
	if failed.OK || failed.Error == nil || failed.Error.Code != "SERVICE_UNAVAILABLE" || !failed.Error.Retryable {
		t.Fatalf("RPC failure: %+v", failed)
	}
	if rr := download(); rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("unavailable download: %d %s", rr.Code, rr.Body.String())
	}
	fault.fileUnavailable = false
	if rr := download(); rr.Code != http.StatusOK || rr.Body.String() != string(payload) {
		t.Fatalf("recovered download: %d %s", rr.Code, rr.Body.String())
	}
	fault.quotaUnavailable = true
	failed = dispatchFileTest(t, s, user, "files.status", nil)
	if failed.OK || failed.Error == nil || failed.Error.Code != "SERVICE_UNAVAILABLE" {
		t.Fatalf("quota was treated as unlimited: %+v", failed)
	}
	fault.quotaUnavailable = false
	if status := dispatchFileTest(t, s, user, "files.status", nil); !status.OK {
		t.Fatalf("recovered quota: %+v", status.Error)
	}
}
