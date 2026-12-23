package server

import (
	"bytes"
	"context"
	"errors"
	"nelvi/internal/persistence"
	"nelvi/internal/statebackend"
	"nelvi/internal/store"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestS103TransportClassification(t *testing.T) {
	for _, tc := range []struct {
		err    error
		code   string
		retry  bool
		status int
	}{
		{statebackend.Unavailable(errors.New("private postgres diagnostic")), "SERVICE_UNAVAILABLE", true, 503},
		{statebackend.LockUnavailable(context.DeadlineExceeded), "LOCK_UNAVAILABLE", true, 503},
		{statebackend.LockLost(context.Canceled), "LOCK_LOST", false, 409},
		{statebackend.ErrCommitRejected, "COMMIT_REJECTED", false, 409},
		{errors.Join(statebackend.ErrUnavailable, statebackend.ErrLockLost, statebackend.ErrCommitUnknown), "COMMIT_OUTCOME_UNKNOWN", false, 409},
	} {
		for _, response := range []func() string{func() string {
			r := applicationError("id", "FALLBACK", tc.err)
			if r.Error.Retryable != tc.retry {
				t.Fatalf("retry: %+v", r.Error)
			}
			return r.Error.Code
		}, func() string { return fileError("id", tc.err).Error.Code }, func() string { return workspaceProtocolError(tc.err).Code }, func() string { return storageManagementError("id", tc.err).Error.Code }} {
			if code := response(); code != tc.code {
				t.Fatalf("got %s expected %s", code, tc.code)
			}
		}
		rr := httptest.NewRecorder()
		if !writePersistenceFailure(rr, tc.err) || rr.Code != tc.status || !strings.Contains(rr.Body.String(), tc.code) || strings.Contains(rr.Body.String(), "private postgres diagnostic") {
			t.Fatalf("HTTP %d %s", rr.Code, rr.Body.String())
		}
	}
	if code := fileError("id", store.ErrFileNotFound).Error.Code; code != "FILE_NOT_FOUND" {
		t.Fatal(code)
	}
}

type s103UploadCommitFault struct {
	persistence.Repository
	err error
}

func (f *s103UploadCommitFault) CommitReservedFile(ctx context.Context, id string, input store.FileCreateInput, maxVersions int, defaultUser, defaultBundle int64) (store.FileRecord, []string, error) {
	return store.FileRecord{}, nil, f.err
}
func TestS103UploadCommitUnknownIsNotOrdinaryConflict(t *testing.T) {
	s, db, user := fileTestServer(t)
	payload := []byte("commit-outcome-test")
	issued := dispatchFileTest(t, s, user, "files.upload.create", map[string]any{"scope": "user", "path": "commit-outcome.txt", "size": len(payload)})
	if !issued.OK {
		t.Fatalf("ticket: %+v", issued.Error)
	}
	s.store = &s103UploadCommitFault{Repository: db, err: statebackend.ErrCommitUnknown}
	req := httptest.NewRequest(http.MethodPut, "/_nelvi/files/upload", bytes.NewReader(payload))
	req.Header.Set("Authorization", "NelviFile "+issued.Result.(map[string]any)["transferToken"].(string))
	rr := httptest.NewRecorder()
	s.fileDataHandler().ServeHTTP(rr, req)
	if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "COMMIT_OUTCOME_UNKNOWN") {
		t.Fatalf("upload: %d %s", rr.Code, rr.Body.String())
	}
}
