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
	"nelvi/internal/repository"
	"nelvi/internal/store"
)

func TestNativeBuildDurableInstall(t *testing.T) {
	for _, tc := range []struct {
		name                                 string
		local, revoked, retry, discard, wait bool
	}{{"commit", false, false, false, false, false}, {"revoked", false, true, false, false, false}, {"local-commit", true, false, false, false, false}, {"local-revoked", true, true, false, false, false}, {"local-retry-v1", true, false, true, false, false}, {"inbox-discard-v1", false, false, true, true, false}, {"local-wait-v1", true, false, false, false, true}} {
		t.Run(tc.name, func(t *testing.T) {
			revoked := tc.revoked
			data := testStore(t)
			inbox := t.TempDir()
			s, err := newTestServer(t, config.Config{DataDir: t.TempDir(), BundleDir: t.TempDir(), NARInboxDir: inbox, EventReplayCapacity: 32}, data)
			if err != nil {
				t.Fatal(err)
			}
			admin, ok := mustContextualUserRead(t, data, mustListUsers(t, data)[0].ID, store.DefaultOrganizationID)
			if !ok {
				t.Fatal("missing admin")
			}
			var source repository.Source
			pub, priv, err := ed25519.GenerateKey(rand.Reader)
			if err != nil {
				t.Fatal(err)
			}
			if !tc.local {
				source, err = s.repositories.Add("Native", "https://example.org/index.json")
				if err != nil {
					t.Fatal(err)
				}
				if _, err = s.repositories.TrustKey(source.ID, "Publisher", "key", hex.EncodeToString(pub)); err != nil {
					t.Fatal(err)
				}
			} else {
				source.ID = repository.LocalPublisherScope
			}
			recipe := nar.NativeBuildRecipe{BaseContract: nar.NativeRuntimeContractV1, Snapshot: "20261126T000000Z", Packages: []string{"firefox-esr"}, Launcher: []byte("#!/bin/bash\nexec /usr/bin/firefox-esr\n")}
			if tc.retry {
				recipe.BaseContract = nar.NativeRuntimeContractV1
			}
			res, ref, err := nar.NativeBuildResource(recipe)
			if err != nil {
				t.Fatal(err)
			}
			spec := nar.NativeAppSpec{Image: ref, CPUMilli: 1000, MemoryMiB: 1024, PIDs: 256, Network: "none", Persistence: "none"}
			doc := nar.NewDocument(nar.FormatApp, "org.example.build-native", "1.0.0", "Native")
			doc.Metadata.Publisher = "Publisher"
			doc.Permissions = []string{doc.ID + ".launch", "nelvi.runtime.use"}
			doc.App = &nar.AppSpec{Type: nar.AppTypeNativeLinux, Native: &spec, Targets: []string{"workspace"}, LaunchPermission: doc.Permissions[0], Windows: []nar.WindowDefinition{{ID: "main", Title: "Native", Initial: true}}}
			doc.Resources = []nar.Resource{res}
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
			if _, err = s.narStore.InstallArtifact("native.napp", raw); err == nil {
				t.Fatal("unprepared package committed")
			}
			output := "sha256:" + strings.Repeat("d", 64)
			updatedRecipe := recipe
			updatedRecipe.Launcher = []byte("#!/bin/bash\nexec /usr/bin/firefox-esr --no-remote\n")
			updatedResource, updatedRef, err := nar.NativeBuildResource(updatedRecipe)
			if err != nil {
				t.Fatal(err)
			}
			updatedOutput := "sha256:" + strings.Repeat("e", 64)
			var calls atomic.Int32
			var providerUnavailable atomic.Bool
			providerUnavailable.Store(tc.retry || tc.wait)
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/native-images/retain" {
					_ = json.NewEncoder(w).Encode(map[string]bool{"retained": true})
					return
				}
				calls.Add(1)
				var got struct {
					nar.NativeAppSpec
					Recipe nar.NativeBuildRecipe `json:"recipe"`
				}
				if r.URL.Path != "/v1/native-images/prepare" || json.NewDecoder(r.Body).Decode(&got) != nil {
					t.Error("unexpected build request", got)
					w.WriteHeader(400)
					return
				}
				wantSpec, wantRecipe, imageID := spec, recipe, output
				if got.Image == updatedRef {
					wantSpec.Image, wantRecipe, imageID = updatedRef, updatedRecipe, updatedOutput
				}
				if got.ImageID != "" {
					wantSpec.ImageID = imageID
				}
				if got.NativeAppSpec != wantSpec || got.Recipe.BaseContract != wantRecipe.BaseContract || got.Recipe.Snapshot != wantRecipe.Snapshot || string(got.Recipe.Launcher) != string(wantRecipe.Launcher) {
					t.Error("unexpected build identity", got)
					w.WriteHeader(400)
					return
				}
				if providerUnavailable.Load() {
					w.WriteHeader(http.StatusServiceUnavailable)
					if tc.wait {
						_ = json.NewEncoder(w).Encode(map[string]string{"code": "NATIVE_RUNTIME_BASE_UNAVAILABLE", "message": "base image unavailable"})
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]string{"code": "NATIVE_IMAGE_PREPARATION_FAILED", "message": "managed native image provider unavailable"})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]string{"imageId": imageID})
			}))
			defer provider.Close()
			s.cfg.ServiceControllerURL = provider.URL
			s.cfg.ServiceControllerToken = strings.Repeat("p", 32)
			path := filepath.Join(inbox, "native.napp")
			method := "nar.inbox.install"
			params := map[string]any{"fileName": "native.napp", "expectedSha256": preview.SHA256, "expectedCurrentSha256": ""}
			if tc.local {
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
				inspected := dispatchNARTest(t, s, admin, "nar.artifacts.inspect", map[string]any{"fileId": item.ID})
				if !inspected.OK {
					t.Fatal(inspected.Error)
				}
				trust, ok := inspected.Result.(map[string]any)["publisherTrust"].(*repository.LocalPublisherPreview)
				if !ok || trust.Status != "confirmation-required" || trust.Publisher != "Publisher" || len(trust.Fingerprint) != 64 {
					t.Fatal(trust)
				}
				if fixture := os.Getenv("NELVI_LOCAL_TRUST_FIXTURE"); fixture != "" && !revoked {
					b, e := json.Marshal(inspected.Result)
					if e != nil {
						t.Fatal(e)
					}
					if e = os.WriteFile(fixture, b, 0600); e != nil {
						t.Fatal(e)
					}
				}
				if r := dispatchNARTest(t, s, admin, method, params); r.OK || r.Error.Code != "NATIVE_PUBLISHER_CONFIRMATION_REQUIRED" {
					t.Fatal(r.Error)
				}
				params["approvePublisherFingerprint"] = strings.Repeat("a", 64)
				if r := dispatchNARTest(t, s, admin, method, params); r.OK || r.Error.Code != "NATIVE_PUBLISHER_CONFIRMATION_CHANGED" {
					t.Fatal(r.Error)
				}
				params["approvePublisherFingerprint"] = trust.Fingerprint
				params["expectedCurrentSha256"] = strings.Repeat("b", 64)
				if r := dispatchNARTest(t, s, admin, method, params); r.OK || r.Error.Code != "NATIVE_PUBLISHER_CONFIRMATION_CHANGED" {
					t.Fatal(r.Error)
				}
				params["expectedCurrentSha256"] = ""
				params["expectedSha256"] = strings.Repeat("c", 64)
				if r := dispatchNARTest(t, s, admin, method, params); r.OK || r.Error.Code != "NAR_ARTIFACT_CHANGED" {
					t.Fatal(r.Error)
				}
				params["expectedSha256"] = preview.SHA256
				memberBase, err := data.CreateUser(context.Background(), "unprivileged-publisher", "Unprivileged Publisher", "user", "Password123!")
				if err != nil {
					t.Fatal(err)
				}
				member, ok := mustContextualUserRead(t, data, memberBase.ID, store.DefaultOrganizationID)
				if !ok {
					t.Fatal("member missing")
				}
				if r := dispatchNARTest(t, s, member, method, params); r.OK {
					t.Fatal("non-admin trusted publisher")
				}
				if len(s.repositories.LocalPublisherSource().TrustedKeys) != 0 || calls.Load() != 0 {
					t.Fatal("inspection or rejected confirmation changed state")
				}
			} else if err = os.WriteFile(path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			response := dispatchNARTest(t, s, admin, method, params)
			if response.OK || response.Error == nil || response.Error.Code != "NATIVE_INSTALL_PENDING" {
				t.Fatal(response.Error)
			}
			job, ok := mustS1fGet(t, s.jobs, response.Error.Details.(map[string]string)["jobId"])
			if !ok {
				t.Fatal("no durable job")
			}
			if tc.local {
				if len(s.repositories.LocalPublisherSource().TrustedKeys) != 1 || len(s.repositories.Sources()) != 1 {
					t.Fatal("local approval not persisted or created a repository")
				}
				if _, err = data.DeleteFileTree(context.Background(), params["fileId"].(string)); err != nil {
					t.Fatal(err)
				}
			} else if err = os.Remove(path); err != nil {
				t.Fatal(err)
			}
			s.narStore, err = narstore.New(s.narStore.Root())
			if err != nil {
				t.Fatal(err)
			}
			if revoked {
				if _, err = s.repositories.UntrustKey(source.ID, "Publisher", "key"); err != nil {
					t.Fatal(err)
				}
			}
			if tc.wait {
				const owner = "native-wait-test"
				originalPayload := append([]byte(nil), job.Payload...)
				for i := 0; i < 5; i++ {
					claimed, present, e := s.jobs.Claim(context.Background(), time.Now().Add(time.Minute), owner, time.Minute)
					if e != nil || !present || claimed.ID != job.ID || claimed.Attempts != 1 {
						t.Fatal("claim changed retry budget", claimed, e)
					}
					_, execution := s.executeNativeInstallJob(context.Background(), claimed, func(store.JobProgress) {})
					if execution == nil || execution.Code != "NATIVE_RUNTIME_BASE_UNAVAILABLE" || !execution.Retryable {
						t.Fatal("missing base did not defer job", execution)
					}
					job, e = s.jobs.Fail(context.Background(), claimed.ID, owner, execution.Code, execution.Message, execution.Retryable, time.Second, time.Second)
					if e != nil || job.State != store.JobRetry || job.Attempts != 0 || !bytes.Equal(job.Payload, originalPayload) {
						t.Fatal("deferred job lost pinned intent or budget", job, e)
					}
				}
				providerUnavailable.Store(false)
				claimed, present, e := s.jobs.Claim(context.Background(), time.Now().Add(time.Minute), owner, time.Minute)
				if e != nil || !present || claimed.ID != job.ID {
					t.Fatal("ready base did not resume same job", claimed, e)
				}
				result, execution := s.executeNativeInstallJob(context.Background(), claimed, func(store.JobProgress) {})
				if execution != nil {
					t.Fatal(execution)
				}
				job, e = s.jobs.Complete(context.Background(), claimed.ID, owner, result)
				installed, present, lookupErr := s.narStore.Get(doc.ID)
				if e != nil || job.State != store.JobSuccess || lookupErr != nil || !present || installed.SHA256 != preview.SHA256 || calls.Load() != 6 {
					t.Fatal("same signed install not resumed", job, e, lookupErr, calls.Load())
				}
				return
			}
			if tc.retry {
				const owner = "native-retry-test"
				var result any
				originalPayload := append([]byte(nil), job.Payload...)
				for attempt := 1; attempt <= 3; attempt++ {
					claimed, present, e := s.jobs.Claim(context.Background(), time.Now().Add(time.Minute), owner, time.Minute)
					if e != nil || !present || claimed.ID != job.ID || claimed.Attempts != attempt {
						t.Fatal("claim failed", claimed, e)
					}
					_, execution := s.executeNativeInstallJob(context.Background(), claimed, func(store.JobProgress) {})
					if execution == nil || execution.Code != "NATIVE_IMAGE_PREPARATION_FAILED" || !execution.Retryable || !strings.Contains(execution.Message, "HTTP 503 (NATIVE_IMAGE_PREPARATION_FAILED): managed native image provider unavailable") {
						t.Fatal("provider failure was not retryable", execution)
					}
					job, e = s.jobs.Fail(context.Background(), claimed.ID, owner, execution.Code, execution.Message, execution.Retryable, time.Second, time.Second)
					if e != nil {
						t.Fatal(e)
					}
				}
				if job.State != store.JobDead || !bytes.Equal(job.Payload, originalPayload) {
					t.Fatal("failed job lost the pinned payload", job)
				}
				if _, present, e := s.narStore.Get(doc.ID); e != nil || present {
					t.Fatal("failed install committed package", e)
				}
				if err = s.cleanupNativeInstallStages(); err != nil {
					t.Fatal(err)
				}
				// The dead job must still be retryable, and its stage must remain
				// until explicit discard or successful completion.
				var intent nativeInstallIntent
				if err = json.Unmarshal(job.Payload, &intent); err != nil {
					t.Fatal(err)
				}
				if _, _, err = s.narStore.ReadNativeInstallArtifact(intent.StageKey, preview.SHA256); err != nil {
					t.Fatal("retry stage lost", err)
				}
				providerUnavailable.Store(false)
				if tc.discard {
					oldID := job.ID
					requestParams, _ := json.Marshal(map[string]string{"id": oldID})
					removed, handled := s.dispatchWorkers(&requestContext{Context: context.Background(), request: protocol.Request{ID: "remove-dead", Method: "jobs.remove", Params: requestParams}}, admin)
					if !handled || !removed.response.OK || removed.response.Result.(map[string]any)["cleanupPending"] != false {
						t.Fatal("dead job removal failed", removed.response)
					}
					if _, present := mustS1fGet(t, s.jobs, oldID); present {
						t.Fatal("dead job survived removal")
					}
					if _, _, e := s.narStore.ReadNativeInstallArtifact(intent.StageKey, preview.SHA256); e == nil {
						t.Fatal("discarded stage retained")
					}
					if err = os.WriteFile(path, raw, 0600); err != nil {
						t.Fatal(err)
					}
					res := dispatchNARTest(t, s, admin, method, params)
					if res.OK || res.Error == nil || res.Error.Code != "NATIVE_INSTALL_PENDING" {
						t.Fatal("same signed package could not be submitted again", res)
					}
					newID := res.Error.Details.(map[string]string)["jobId"]
					if newID == oldID {
						t.Fatal("deleted job replayed")
					}
					var found bool
					job, found = mustS1fGet(t, s.jobs, newID)
					if !found {
						t.Fatal("new install job missing")
					}
				} else {
					job, err = s.jobs.Retry(context.Background(), job.ID)
				}
				if err != nil || job.State != store.JobQueued || job.Attempts != 0 || !bytes.Equal(job.Payload, originalPayload) {
					t.Fatal("retry changed signed intent", job, err)
				}
				claimed, present, e := s.jobs.Claim(context.Background(), time.Now().Add(time.Minute), owner, time.Minute)
				if e != nil || !present || claimed.ID != job.ID {
					t.Fatal("retry claim failed", claimed, e)
				}
				result, execution := s.executeNativeInstallJob(context.Background(), claimed, func(store.JobProgress) {})
				if execution != nil {
					t.Fatal("retry execution failed", execution)
				}
				job, err = s.jobs.Complete(context.Background(), claimed.ID, owner, result)
				if err != nil || job.State != store.JobSuccess {
					t.Fatal("retry completion failed", job, err)
				}
				installed, present, e := s.narStore.Get(doc.ID)
				if e != nil || !present || installed.SHA256 != preview.SHA256 || calls.Load() != 4 {
					t.Fatal("retry did not commit exact original package", installed, e, calls.Load())
				}
				requestParams, _ := json.Marshal(map[string]string{"id": job.ID})
				removed, handled := s.dispatchWorkers(&requestContext{Context: context.Background(), request: protocol.Request{ID: "remove-success", Method: "jobs.remove", Params: requestParams}}, admin)
				if !handled || !removed.response.OK {
					t.Fatal("could not remove successful install history", removed.response)
				}
				if after, found, e := s.narStore.Get(doc.ID); e != nil || !found || after.SHA256 != preview.SHA256 || !mustOrganizationBundleAllowedRead(t, data, admin.OrganizationID, doc.ID) {
					t.Fatal("removing job changed installed package", after, e)
				}
				return
			}
			_, execErr := s.executeNativeInstallJob(context.Background(), job, func(store.JobProgress) {})
			if revoked {
				if execErr == nil || calls.Load() != 0 {
					t.Fatal("revoked trust accepted", execErr, calls.Load())
				}
				return
			}
			if execErr != nil {
				t.Fatalf("install execution: %+v", execErr)
			}
			installed, ok, err := s.narStore.Get(doc.ID)
			if err != nil || !ok || installed.SHA256 != preview.SHA256 || calls.Load() != 1 {
				t.Fatal(installed, err, calls.Load())
			}
			record, ok, err := s.narStore.NativeImageApproval(ref)
			if err != nil || !ok || record.ImageID != output || record.Status != "ready" || record.RepositoryID != source.ID {
				t.Fatal(record, err)
			}
			if _, execErr := s.executeNativeInstallJob(context.Background(), job, func(store.JobProgress) {}); execErr != nil || calls.Load() != 1 {
				t.Fatal("non-idempotent job", execErr, calls.Load())
			}
			// Update the recipe, retain the old binding for rollback, then restore
			// it using the same persistent install contract.
			doc.Version = "2.0.0"
			newSpec := spec
			newSpec.Image = updatedRef
			doc.App.Native = &newSpec
			doc.Resources = []nar.Resource{updatedResource}
			if err = nar.Sign(doc, priv, "key"); err != nil {
				t.Fatal(err)
			}
			newRaw, err := nar.Encode(doc)
			if err != nil {
				t.Fatal(err)
			}
			newPreview, err := narstore.InspectArtifact("native.napp", newRaw)
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(path, newRaw, 0600); err != nil {
				t.Fatal(err)
			}
			response = dispatchNARTest(t, s, admin, "nar.inbox.install", map[string]any{"fileName": "native.napp", "expectedSha256": newPreview.SHA256, "expectedCurrentSha256": preview.SHA256})
			if response.OK || response.Error == nil || response.Error.Code != "NATIVE_INSTALL_PENDING" {
				t.Fatal(response.Error)
			}
			updateJob, ok := mustS1fGet(t, s.jobs, response.Error.Details.(map[string]string)["jobId"])
			if !ok {
				t.Fatal("update job missing")
			}
			if _, e := s.executeNativeInstallJob(context.Background(), updateJob, func(store.JobProgress) {}); e != nil {
				t.Fatalf("update: %+v", e)
			}
			updated, ok, err := s.narStore.Get(doc.ID)
			if err != nil || !ok || updated.SHA256 != newPreview.SHA256 {
				t.Fatal(updated, err)
			}
			response = dispatchNARTest(t, s, admin, "nar.installations.rollback", map[string]any{"id": doc.ID})
			if response.OK || response.Error == nil || response.Error.Code != "NATIVE_INSTALL_PENDING" {
				t.Fatal(response.Error)
			}
			rollbackJob, ok := mustS1fGet(t, s.jobs, response.Error.Details.(map[string]string)["jobId"])
			if !ok {
				t.Fatal("rollback job missing")
			}
			if _, e := s.executeNativeInstallJob(context.Background(), rollbackJob, func(store.JobProgress) {}); e != nil {
				t.Fatalf("rollback: %+v", e)
			}
			restored, ok, err := s.narStore.Get(doc.ID)
			if err != nil || !ok || restored.SHA256 != preview.SHA256 {
				t.Fatal(restored, err)
			}
		})
	}
}
