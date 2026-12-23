package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"nelvi/internal/cluster"
	"nelvi/internal/config"
	"nelvi/internal/nar"
	"nelvi/internal/serviceruntime"
	"nelvi/internal/store"
)

func installServiceFileFixture(t *testing.T) (*Server, *store.Store, serviceruntime.Instance) {
	t.Helper()
	srv, db, _ := fileTestServer(t)
	doc := nar.NewDocument(nar.FormatService, "com.example.fileworker", "1.0.0", "File Worker")
	doc.Permissions = []string{"nelvi.files.use"}
	doc.Resources = []nar.Resource{nar.NewResource("service.main", "binary", "application/octet-stream", []byte("test-service"))}
	doc.Service = &nar.ServiceSpec{
		Execution: "container", Runtime: "binary", Entry: "service.main", Scope: "organization", Start: "automatic", Restart: "always",
		Container: &nar.ServiceContainerSpec{
			Protocol: "nelvi.service/1", NetworkPolicy: "core-only",
			Files:       []nar.ServiceContainerFile{{Resource: "service.main", Path: "service", Executable: true}},
			Healthcheck: &nar.ServiceHealthcheck{Kind: "process", IntervalMs: 5000, TimeoutMs: 1000, Retries: 3},
		},
	}
	embedded, err := nar.Embed(doc)
	if err != nil {
		t.Fatal(err)
	}
	bundleDoc := nar.NewDocument(nar.FormatBundle, "com.example.fileworker.bundle", "1.0.0", "File Worker Bundle")
	bundleDoc.Bundle = &nar.BundleSpec{Components: []nar.EmbeddedComponent{embedded}}
	raw, err := nar.Encode(bundleDoc)
	if err != nil {
		t.Fatal(err)
	}
	installation, err := srv.narStore.Install("file-worker.nbundle", raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.AssignOrganizationBundle(context.Background(), store.DefaultOrganizationID, installation.ID, installation.BundleID, true); err != nil {
		t.Fatal(err)
	}
	srv.services = serviceruntime.New(serviceruntime.Config{Controller: &serviceConfigTestController{}}, srv.narStore, db, nil, srv.serviceHostCall)
	instance, err := srv.services.Start(context.Background(), doc.ID, store.DefaultOrganizationID, "")
	if err != nil {
		t.Fatal(err)
	}
	if instance.State != serviceruntime.StateRunning {
		t.Fatalf("file service fixture did not start: %#v", instance)
	}
	return srv, db, instance
}

func TestNServiceFileCapabilityUsesExistingFileServiceTransferPlane(t *testing.T) {
	srv, db, instance := installServiceFileFixture(t)
	rootResult, err := srv.serviceHostCall(context.Background(), instance, "files.roots", nil)
	if err != nil {
		t.Fatal(err)
	}
	roots := objectList(resultObject(t, rootResult)["items"])
	wantRoot := "/organizations/" + instance.OrganizationID + "/apps/" + instance.BundleID
	if len(roots) != 1 || roots[0]["path"] != "/" || roots[0]["scope"] != store.FileScopeBundle {
		t.Fatalf("service root does not reuse the bundle File Service scope: %#v", roots)
	}

	folderResult, err := srv.serviceHostCall(context.Background(), instance, "files.folder.create", map[string]any{"path": "exports"})
	if err != nil {
		t.Fatal(err)
	}
	folder := resultObject(t, folderResult)
	if folder["path"] != wantRoot+"/exports" {
		t.Fatalf("created service folder path=%v", folder["path"])
	}

	content := []byte("service data through the existing File Service")
	digest := sha256.Sum256(content)
	uploadResult, err := srv.serviceHostCall(context.Background(), instance, "files.upload.create", map[string]any{
		"path": "exports/report.txt", "size": len(content), "sha256": hex.EncodeToString(digest[:]),
	})
	if err != nil {
		t.Fatal(err)
	}
	upload := resultObject(t, uploadResult)
	if upload["uploadUrl"] != "/_nelvi/internal/files/upload" || upload["method"] != "PUT" {
		t.Fatalf("service did not receive the existing File Service upload contract: %#v", upload)
	}

	fileService, err := NewFileService(config.Config{
		NodeKind: cluster.NodeFileService, EventReplayCapacity: 32,
		FilesMaxUploadBytes: srv.cfg.FilesMaxUploadBytes, FilesUserQuotaBytes: srv.cfg.FilesUserQuotaBytes,
		FilesBundleQuotaBytes: srv.cfg.FilesBundleQuotaBytes, FilesTransferTTL: srv.cfg.FilesTransferTTL,
		FilesTempTTL: srv.cfg.FilesTempTTL, FilesMaxVersions: srv.cfg.FilesMaxVersions,
	}, Infrastructure{
		Persistence: db, Blobs: srv.fileBlobs, Events: srv.eventBus, Cluster: srv.cluster,
		Node: cluster.Node{ID: "test-file-service", Kind: cluster.NodeFileService, Version: version}, Transfers: srv.fileTransfers,
	})
	if err != nil {
		t.Fatal(err)
	}
	fileServiceRequest := httptest.NewRequest(http.MethodPut, upload["uploadUrl"].(string), bytes.NewReader(content))
	fileServiceRequest.Header.Set("Authorization", "NelviFile "+upload["transferToken"].(string))
	fileServiceResponse := httptest.NewRecorder()
	fileService.Handler().ServeHTTP(fileServiceResponse, fileServiceRequest)
	if fileServiceResponse.Code != http.StatusCreated {
		t.Fatalf("existing File Service upload status=%d body=%s", fileServiceResponse.Code, fileServiceResponse.Body.String())
	}
	var created map[string]any
	if err := json.Unmarshal(fileServiceResponse.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	fileID := created["id"].(string)
	stored, ok := mustS1eFileByID(t, db, fileID)
	if !ok || stored.Scope != store.FileScopeBundle || stored.BundleID != instance.BundleID || stored.OrganizationID != instance.OrganizationID || stored.Path != wantRoot+"/exports/report.txt" {
		t.Fatalf("service file was not committed to the existing bundle scope: %#v", stored)
	}

	listed, err := srv.serviceHostCall(context.Background(), instance, "files.list", map[string]any{"path": "exports"})
	if err != nil {
		t.Fatal(err)
	}
	items := objectList(resultObject(t, listed)["items"])
	if len(items) != 1 || items[0]["id"] != fileID {
		t.Fatalf("service could not list its bundle files: %#v", listed)
	}

	newContent := []byte("updated service data")
	newDigest := sha256.Sum256(newContent)
	updateResult, err := srv.serviceHostCall(context.Background(), instance, "files.upload.create", map[string]any{
		"path": "exports/report.txt", "size": len(newContent), "sha256": hex.EncodeToString(newDigest[:]), "overwrite": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	updateTicket := resultObject(t, updateResult)
	updateRequest := httptest.NewRequest(http.MethodPut, updateTicket["uploadUrl"].(string), bytes.NewReader(newContent))
	updateRequest.Header.Set("Authorization", "NelviFile "+updateTicket["transferToken"].(string))
	updateResponse := httptest.NewRecorder()
	fileService.Handler().ServeHTTP(updateResponse, updateRequest)
	if updateResponse.Code != http.StatusCreated {
		t.Fatalf("existing File Service versioned upload status=%d body=%s", updateResponse.Code, updateResponse.Body.String())
	}
	versionsResult, err := srv.serviceHostCall(context.Background(), instance, "files.versions.list", map[string]any{"id": fileID})
	if err != nil {
		t.Fatal(err)
	}
	versions := objectList(resultObject(t, versionsResult)["items"])
	if len(versions) != 2 {
		t.Fatalf("service bundle overwrite did not retain the existing File Service version: %#v", versions)
	}
	if _, err := srv.serviceHostCall(context.Background(), instance, "files.versions.restore", map[string]any{"id": fileID, "version": 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.serviceHostCall(context.Background(), instance, "files.folder.create", map[string]any{"path": "archive"}); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.serviceHostCall(context.Background(), instance, "files.move", map[string]any{"id": fileID, "path": "archive/report.txt"}); err != nil {
		t.Fatal(err)
	}
	archived, err := srv.serviceHostCall(context.Background(), instance, "files.list", map[string]any{"path": "archive"})
	if err != nil {
		t.Fatal(err)
	}
	archivedItems := objectList(resultObject(t, archived)["items"])
	if len(archivedItems) != 1 || archivedItems[0]["id"] != fileID {
		t.Fatalf("service file move did not use the existing bundle namespace: %#v", archived)
	}

	downloadResult, err := srv.serviceHostCall(context.Background(), instance, "files.download.create", map[string]any{"id": fileID})
	if err != nil {
		t.Fatal(err)
	}
	download := resultObject(t, downloadResult)
	downloadRequest := httptest.NewRequest(http.MethodGet, download["downloadUrl"].(string), nil)
	downloadRequest.Header.Set("Authorization", "NelviFile "+download["transferToken"].(string))
	downloadResponse := httptest.NewRecorder()
	fileService.Handler().ServeHTTP(downloadResponse, downloadRequest)
	if downloadResponse.Code != http.StatusOK {
		t.Fatalf("existing File Service download status=%d body=%s", downloadResponse.Code, downloadResponse.Body.String())
	}
	actual, err := io.ReadAll(downloadResponse.Result().Body)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(actual, content) {
		t.Fatalf("downloaded service file=%q", actual)
	}

	if _, err := srv.serviceHostCall(context.Background(), instance, "files.delete", map[string]any{"id": fileID}); err != nil {
		t.Fatal(err)
	}
	if _, ok := mustS1eFileByID(t, db, fileID); ok {
		t.Fatal("service file delete did not use the existing File Service metadata store")
	}
}

func TestNServiceFileCapabilityRequiresDeclaredPermissionAndCannotEscapeBundle(t *testing.T) {
	srv, _, instance := installServiceConfigFixture(t)
	if _, err := srv.serviceHostCall(context.Background(), instance, "files.list", map[string]any{}); err == nil {
		t.Fatal("service without nelvi.files.use accessed File Service")
	}

	srvWithFiles, dbWithFiles, fileInstance := installServiceFileFixture(t)
	foreignRoot := "/organizations/" + fileInstance.OrganizationID + "/apps/com.example.foreign.bundle"
	foreign, err := dbWithFiles.CreateFolder(context.Background(), store.FileCreateInput{
		OrganizationID: fileInstance.OrganizationID, Kind: store.FileKindFolder, Name: "private", Path: foreignRoot + "/private",
		ParentPath: foreignRoot, Scope: store.FileScopeBundle, OwnerID: "foreign-service", BundleID: "com.example.foreign.bundle",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srvWithFiles.serviceHostCall(context.Background(), fileInstance, "files.stat", map[string]any{"id": foreign.ID}); err == nil {
		t.Fatal("service accessed another bundle's file by ID")
	}
	if _, err := srvWithFiles.serviceHostCall(context.Background(), fileInstance, "files.list", map[string]any{"path": "../foreign"}); err == nil {
		t.Fatal("service file path traversal was accepted")
	}
}

func TestNServiceFileAdapterUsesSharedUploadValidation(t *testing.T) {
	srv, _, instance := installServiceFileFixture(t)
	_, err := srv.serviceHostCall(context.Background(), instance, "files.upload.create", map[string]any{
		"path": "invalid-digest.txt", "size": 1, "sha256": "not-a-sha256-digest",
	})
	if !errors.Is(err, errFileUploadSHA256Invalid) {
		t.Fatalf("service upload did not use the shared SHA-256 validation: %v", err)
	}
}

func TestFileServiceRoleDoesNotExposeNServiceHostCall(t *testing.T) {
	srv, _, _ := fileTestServer(t)
	fileService, err := NewFileService(config.Config{NodeKind: cluster.NodeFileService, EventReplayCapacity: 16}, Infrastructure{
		Persistence: srv.store, Blobs: srv.fileBlobs, Events: srv.eventBus, Cluster: srv.cluster,
		Node: cluster.Node{ID: "file-service-host-call-test", Kind: cluster.NodeFileService, Version: version}, Transfers: srv.fileTransfers,
	})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/_nelvi/internal/services/host-call", bytes.NewBufferString(`{"method":"files.list","params":{}}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer a-valid-looking-but-not-applicable-service-token")
	response := httptest.NewRecorder()
	fileService.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusNotFound {
		t.Fatalf("File Service exposed Core's service host-call endpoint: status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestServiceFileTicketExpiresWithExistingFileTransferTTL(t *testing.T) {
	srv, _, instance := installServiceFileFixture(t)
	result, err := srv.serviceHostCall(context.Background(), instance, "files.upload.create", map[string]any{"path": "expires.txt", "size": 0})
	if err != nil {
		t.Fatal(err)
	}
	expires, ok := result.(map[string]any)["expiresAt"].(time.Time)
	if !ok || time.Until(expires) > srv.cfg.FilesTransferTTL || time.Until(expires) <= 0 {
		t.Fatalf("service transfer ticket did not use the existing TTL: %#v", result)
	}
}
