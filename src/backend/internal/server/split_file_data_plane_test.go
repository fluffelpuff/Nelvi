package server

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"nelvi/internal/cluster"
	"nelvi/internal/config"
)

func TestSplitFileDataPlaneConsumesCoreIssuedUploadTicket(t *testing.T) {
	core, dataStore, admin := fileTestServer(t)
	fileService, err := NewFileService(config.Config{
		NodeKind:              cluster.NodeFileService,
		EventReplayCapacity:   32,
		FilesMaxUploadBytes:   1024 * 1024,
		FilesUserQuotaBytes:   10 * 1024 * 1024,
		FilesBundleQuotaBytes: 10 * 1024 * 1024,
		FilesTransferTTL:      time.Minute,
		FilesTempTTL:          time.Hour,
		FilesMaxVersions:      5,
	}, Infrastructure{
		Persistence: dataStore,
		Blobs:       core.fileBlobs,
		Events:      core.eventBus,
		Cluster:     core.cluster,
		Node:        cluster.Node{ID: "test-file-service", Kind: cluster.NodeFileService, Version: version},
		Transfers:   core.fileTransfers,
	})
	if err != nil {
		t.Fatal(err)
	}

	content := []byte("split data plane upload")
	ticket := dispatchFileTest(t, core, admin, "files.upload.create", map[string]any{
		"scope": "user", "path": "split.txt", "size": len(content),
	})
	if !ticket.OK {
		t.Fatalf("core upload ticket failed: %#v error=%+v", ticket, ticket.Error)
	}
	token := ticket.Result.(map[string]any)["transferToken"].(string)

	// The Core deliberately does not own the file data-plane route anymore.
	coreReq := httptest.NewRequest(http.MethodPut, "/_nelvi/files/upload", bytes.NewReader(content))
	coreReq.Header.Set("Authorization", "NelviFile "+token)
	coreRR := httptest.NewRecorder()
	core.Handler().ServeHTTP(coreRR, coreReq)
	if coreRR.Code != http.StatusMethodNotAllowed {
		t.Fatalf("core data-plane PUT status=%d, want %d", coreRR.Code, http.StatusMethodNotAllowed)
	}

	// The separate file-service consumes the Core-issued ticket through shared
	// persistence/transfer/blob dependencies, which is the production topology.
	fileReq := httptest.NewRequest(http.MethodPut, "/_nelvi/files/upload", bytes.NewReader(content))
	fileReq.Header.Set("Authorization", "NelviFile "+token)
	fileRR := httptest.NewRecorder()
	fileService.Handler().ServeHTTP(fileRR, fileReq)
	if fileRR.Code != http.StatusCreated {
		t.Fatalf("file-service upload status=%d body=%s", fileRR.Code, fileRR.Body.String())
	}
}
