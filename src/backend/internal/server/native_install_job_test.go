package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nelvi/internal/config"
	"nelvi/internal/nar"
	"nelvi/internal/narstore"
	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

func TestNativeInstallJobCommitsAfterUploadDisappears(t *testing.T) {
	for _, mode := range []string{"file", "inbox", "revoked", "discard"} {
		t.Run(mode, func(t *testing.T) {
			data := testStore(t)
			token := strings.Repeat("p", 32)
			inbox := t.TempDir()
			s, err := newTestServer(t, config.Config{DataDir: t.TempDir(), BundleDir: t.TempDir(), NARInboxDir: inbox, EventReplayCapacity: 32}, data)
			if err != nil {
				t.Fatal(err)
			}
			admin, ok := mustContextualUserRead(t, data, mustListUsers(t, data)[0].ID, store.DefaultOrganizationID)
			if !ok {
				t.Fatal("missing admin")
			}
			source, err := s.repositories.Add("Native", "https://example.org/index.json")
			if err != nil {
				t.Fatal(err)
			}
			pub, priv, err := ed25519.GenerateKey(rand.Reader)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = s.repositories.TrustKey(source.ID, "Publisher", "key", hex.EncodeToString(pub)); err != nil {
				t.Fatal(err)
			}
			spec := nar.NativeAppSpec{Image: "registry.example/editor@sha256:" + strings.Repeat("a", 64), ImageID: "sha256:" + strings.Repeat("b", 64), CPUMilli: 1000, MemoryMiB: 1024, PIDs: 256, Network: "none", Persistence: "none"}
			doc := nar.NewDocument(nar.FormatApp, "org.example.durable-native", "1.0.0", "Native")
			doc.Metadata.Publisher = "Publisher"
			doc.Permissions = []string{doc.ID + ".launch", "nelvi.runtime.use"}
			doc.App = &nar.AppSpec{Type: nar.AppTypeNativeLinux, Native: &spec, Targets: []string{"workspace"}, LaunchPermission: doc.Permissions[0], Windows: []nar.WindowDefinition{{ID: "main", Title: "Native", Initial: true}}}
			if err = nar.Sign(doc, priv, "key"); err != nil {
				t.Fatal(err)
			}
			raw, err := nar.Encode(doc)
			if err != nil {
				t.Fatal(err)
			}
			preview, err := narstore.InspectArtifact("native.napp", raw)
			if err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/native-images/retain" {
					_ = json.NewEncoder(w).Encode(map[string]bool{"retained": true})
					return
				}
				calls.Add(1)
				var got nar.NativeAppSpec
				if json.NewDecoder(r.Body).Decode(&got) != nil || got != spec {
					t.Error("unexpected spec")
					w.WriteHeader(400)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]string{"imageId": spec.ImageID})
			}))
			defer provider.Close()
			s.cfg.ServiceControllerURL = provider.URL
			s.cfg.ServiceControllerToken = token
			method := "nar.inbox.install"
			params := map[string]any{"fileName": "native.napp", "expectedSha256": preview.SHA256, "expectedCurrentSha256": ""}
			if mode == "file" {
				blob, e := s.fileBlobs.Put(bytes.NewReader(raw), int64(nar.MaxArtifactBytes))
				if e != nil {
					t.Fatal(e)
				}
				item, e := data.CreateFile(context.Background(), store.FileCreateInput{Kind: store.FileKindFile, Name: "native.napp", Path: "/native.napp", ParentPath: "/", Scope: store.FileScopeTemp, OrganizationID: admin.OrganizationID, OwnerID: admin.ID, OwnerUsername: admin.Username, Size: blob.Size, SHA256: blob.SHA256, BlobKey: blob.BlobKey})
				if e != nil {
					t.Fatal(e)
				}
				method = "nar.artifacts.install"
				params = map[string]any{"fileId": item.ID, "expectedSha256": preview.SHA256, "expectedCurrentSha256": ""}
			} else if err = os.WriteFile(filepath.Join(inbox, "native.napp"), raw, 0600); err != nil {
				t.Fatal(err)
			}
			response := dispatchNARTest(t, s, admin, method, params)
			if response.OK || response.Error == nil || response.Error.Code != "NATIVE_INSTALL_PENDING" {
				t.Fatal(response.Error)
			}
			id := response.Error.Details.(map[string]string)["jobId"]
			job, ok := mustS1fGet(t, s.jobs, id)
			if !ok || job.Type != nativeInstallJobType {
				t.Fatal("missing durable install job")
			}
			snapshot, e := s.nativeImageReferenceSnapshot(context.Background())
			if e != nil || len(snapshot.Claims) != 1 || snapshot.Claims[0].Reference != spec.Image || snapshot.Claims[0].ImageID != spec.ImageID {
				t.Fatal("staged native image missing from daemon reference snapshot", snapshot, e)
			}
			var intent nativeInstallIntent
			if err = json.Unmarshal(job.Payload, &intent); err != nil {
				t.Fatal(err)
			}
			if _, present, e := s.narStore.Get(doc.ID); e != nil || present {
				t.Fatal("committed before image verification", e)
			}
			if mode == "file" {
				if _, err = data.DeleteFileTree(context.Background(), params["fileId"].(string)); err != nil {
					t.Fatal(err)
				}
			} else if err = os.Remove(filepath.Join(inbox, "native.napp")); err != nil {
				t.Fatal(err)
			}
			// The canonical stage survives reopening the NAR store and source removal.
			s.narStore, err = narstore.New(s.narStore.Root())
			if err != nil {
				t.Fatal(err)
			}
			if _, got, e := s.narStore.ReadNativeInstallArtifact(intent.StageKey, preview.SHA256); e != nil || !bytes.Equal(got, raw) {
				t.Fatal("stage not retained", e)
			}
			if mode == "revoked" || mode == "discard" {
				if _, err = s.repositories.UntrustKey(source.ID, "Publisher", "key"); err != nil {
					t.Fatal(err)
				}
				_, execErr := s.executeNativeInstallJob(context.Background(), job, func(store.JobProgress) {})
				if execErr == nil || calls.Load() != 0 {
					t.Fatal("revoked trust accepted", execErr)
				}
				if _, err = s.jobs.Cancel(context.Background(), job.ID); err != nil {
					t.Fatal(err)
				}
				if err = s.cleanupNativeInstallStages(); err != nil {
					t.Fatal(err)
				}
				if _, _, err = s.narStore.ReadNativeInstallArtifact(intent.StageKey, preview.SHA256); err != nil {
					t.Fatal("retryable stage lost", err)
				}
				if _, err = s.jobs.Retry(context.Background(), job.ID); err != nil {
					t.Fatal(err)
				}
				if err = s.cleanupNativeInstallStages(); err != nil {
					t.Fatal(err)
				}
				if _, _, err = s.narStore.ReadNativeInstallArtifact(intent.StageKey, preview.SHA256); err != nil {
					t.Fatal("queued retry stage lost", err)
				}
				if _, err = s.jobs.Cancel(context.Background(), job.ID); err != nil {
					t.Fatal(err)
				}
				if mode == "discard" {
					requestParams, _ := json.Marshal(map[string]string{"id": job.ID})
					removed, handled := s.dispatchWorkers(&requestContext{Context: context.Background(), request: protocol.Request{ID: "remove-cancelled", Method: "jobs.remove", Params: requestParams}}, admin)
					if !handled || !removed.response.OK || removed.response.Result.(map[string]any)["cleanupPending"] != false {
						t.Fatal("explicit job removal failed", removed.response)
					}
					if _, ok := mustS1fGet(t, s.jobs, job.ID); ok {
						t.Fatal("cancelled job still present")
					}
				} else {
					if _, err = s.jobs.Cleanup(context.Background(), time.Now().Add(time.Hour)); err != nil {
						t.Fatal(err)
					}
					if err = s.cleanupNativeInstallStages(); err != nil {
						t.Fatal(err)
					}
				}
				if _, _, err = s.narStore.ReadNativeInstallArtifact(intent.StageKey, preview.SHA256); err == nil {
					t.Fatal("expired cancelled stage retained")
				}
				return
			}
			stop, done := make(chan struct{}), make(chan struct{})
			go func() { s.workers.Run(stop); close(done) }()
			defer func() { close(stop); <-done }()
			until := time.Now().Add(5 * time.Second)
			for {
				job, ok = mustS1fGet(t, s.jobs, id)
				if !ok {
					t.Fatal("job missing")
				}
				if job.State == store.JobSuccess {
					break
				}
				if job.State == store.JobFailed || job.State == store.JobDead || time.Now().After(until) {
					t.Fatalf("install job %s: %s %s", job.State, job.ErrorCode, job.ErrorMessage)
				}
				time.Sleep(20 * time.Millisecond)
			}
			installed, present, e := s.narStore.Get(doc.ID)
			if e != nil || !present || installed.SHA256 != preview.SHA256 || !mustOrganizationBundleAllowedRead(t, data, admin.OrganizationID, doc.ID) || calls.Load() != 1 {
				t.Fatal("install not committed", installed, e, calls.Load())
			}
			for time.Now().Before(until) {
				if _, _, e = s.narStore.ReadNativeInstallArtifact(intent.StageKey, preview.SHA256); e != nil {
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
			if _, _, e = s.narStore.ReadNativeInstallArtifact(intent.StageKey, preview.SHA256); e == nil {
				t.Fatal("stage reference not released")
			}
			// Simulate worker acknowledgement loss; an already committed package is not
			// downloaded or replaced a second time.
			if _, execErr := s.executeNativeInstallJob(context.Background(), job, func(store.JobProgress) {}); execErr != nil || calls.Load() != 1 {
				t.Fatal("commit replay failed", execErr, calls.Load())
			}
			if mode == "file" {
				doc.Version = "2.0.0"
				if err = nar.Sign(doc, priv, "key"); err != nil {
					t.Fatal(err)
				}
				updatedRaw, e := nar.Encode(doc)
				if e != nil {
					t.Fatal(e)
				}
				updated, e := s.narStore.InstallArtifact("native.napp", updatedRaw)
				if e != nil {
					t.Fatal(e)
				}
				response := dispatchNARTest(t, s, admin, "nar.installations.rollback", map[string]any{"id": doc.ID})
				if response.OK || response.Error == nil || response.Error.Code != "NATIVE_INSTALL_PENDING" {
					t.Fatalf("rollback did not enqueue: %+v", response.Error)
				}
				rollbackID := response.Error.Details.(map[string]string)["jobId"]
				rollbackJob, ok := mustS1fGet(t, s.jobs, rollbackID)
				if !ok {
					t.Fatal("rollback job missing")
				}
				var pinned nativeInstallIntent
				if json.Unmarshal(rollbackJob.Payload, &pinned) != nil || pinned.CurrentSHA256 != updated.SHA256 || pinned.ArtifactSHA256 != preview.SHA256 {
					t.Fatal("rollback not pinned")
				}
				deadline := time.Now().Add(5 * time.Second)
				for {
					j, ok := mustS1fGet(t, s.jobs, rollbackID)
					if !ok || j.State == store.JobFailed || j.State == store.JobDead || time.Now().After(deadline) {
						t.Fatalf("rollback job did not finish: %+v", j)
					}
					if j.State == store.JobSuccess {
						break
					}
					time.Sleep(20 * time.Millisecond)
				}
				restored, ok, e := s.narStore.Get(doc.ID)
				if e != nil || !ok || restored.SHA256 != preview.SHA256 {
					t.Fatal("rollback not committed", e)
				}
			}
		})
	}
}
