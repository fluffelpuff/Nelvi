package server

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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
	"nelvi/internal/networkgateway"
	"nelvi/internal/protocol"
	"nelvi/internal/runtimeprovider"
	"nelvi/internal/store"
)

// Real Core admission, durable queue and NAR commit. The controller publication
// is a test double; this does not assert a real APK/runc execution.
func TestNativeAPKInstallJobPublication(t *testing.T) {
	for _, mode := range []string{"commit", "wrong-receipt", "revoked", "cancelled", "diagnostic-failure"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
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
			doc := nar.NewDocument(nar.FormatApp, "org.example.apk", "1.0.0", "APK")
			doc.Metadata.Publisher = "Publisher"
			doc.Permissions = []string{doc.ID + ".launch", "nelvi.runtime.use"}
			doc.App = &nar.AppSpec{Type: nar.AppTypeNativeLinux, Native: &nar.NativeAppSpec{CPUMilli: 500, MemoryMiB: 512, PIDs: 128, Network: "none", Persistence: "none"}, NativeInstall: &nar.NativeInstallSpec{BaseContract: nar.NativeRuntimeContractV2, Distribution: "alpine:3.22", Repositories: []string{"main"}, Packages: []string{"busybox"}, Launcher: []string{"/usr/bin/example"}}, Targets: []string{"workspace"}, LaunchPermission: doc.Permissions[0], Windows: []nar.WindowDefinition{{ID: "main", Title: "APK", Initial: true}}}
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
			token := strings.Repeat("a", 32)
			s.cfg.ServiceToken = token
			s.cfg.ServiceControllerToken = strings.Repeat("b", 32)
			authority := httptest.NewServer(http.HandlerFunc(s.handleNativeAPKInstallAuthorization))
			defer authority.Close()
			core := runtimeprovider.ControllerClient{CoreURL: authority.URL, Token: token}
			var calls atomic.Int32
			var diagCalls atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/native-installations/diagnostics" && r.Header.Get("Authorization") == "Bearer "+s.cfg.ServiceControllerToken {
					var in struct{ JobID, ProviderID string }
					if json.NewDecoder(r.Body).Decode(&in) != nil || in.ProviderID != "native-managed-test" || !runtimeprovider.ValidNativeAPKJobID(in.JobID) {
						t.Error("invalid diagnostic request")
						w.WriteHeader(400)
						return
					}
					diagCalls.Add(1)
					now := time.Now().UTC()
					_ = json.NewEncoder(w).Encode(networkgateway.NativeGatewayDiagnostic{GatewayStatus: "available", Gateway: &networkgateway.NativeGatewayEvidence{Kind: "install", ID: in.JobID, StartedAt: now, ObservedAt: now, Final: true, Granted: true, Reason: "P6_GATEWAY_CONTROL_LOST", Allowed: 4}})
					return
				}
				if r.URL.Path != "/v1/native-installations/prepare" || r.Header.Get("Authorization") != "Bearer "+s.cfg.ServiceControllerToken {
					t.Error("unexpected private request")
					w.WriteHeader(400)
					return
				}
				calls.Add(1)
				var proof runtimeprovider.NativeAPKInstallProof
				if json.NewDecoder(r.Body).Decode(&proof) != nil {
					t.Error("invalid proof")
					w.WriteHeader(400)
					return
				}
				d, e := core.AuthorizeNativeAPKInstall(r.Context(), proof)
				if e != nil || d.AppID != doc.ID || d.ArtifactSHA256 != preview.SHA256 || len(d.Install.Packages) != 1 || d.Install.Packages[0] != "busybox" {
					t.Error("unexpected authorization", d, e)
					w.WriteHeader(403)
					return
				}
				invalid := proof
				invalid.Attempt++
				if _, e = core.AuthorizeNativeAPKInstall(r.Context(), invalid); e == nil {
					t.Error("wrong attempt authorized")
				}
				invalid = proof
				invalid.LeaseOwner = "other-worker"
				if _, e = core.AuthorizeNativeAPKInstall(r.Context(), invalid); e == nil {
					t.Error("wrong lease authorized")
				}
				invalid = proof
				invalid.ArtifactSHA256 = strings.Repeat("f", 64)
				if _, e = core.AuthorizeNativeAPKInstall(r.Context(), invalid); e == nil {
					t.Error("wrong digest authorized")
				}
				if mode == "revoked" {
					if _, e = s.repositories.UntrustKey(source.ID, "Publisher", "key"); e != nil {
						t.Error(e)
					}
				}
				if mode == "cancelled" {
					if _, e = s.jobs.Cancel(context.Background(), proof.JobID); e != nil {
						t.Error(e)
					}
				}
				if mode == "revoked" || mode == "cancelled" {
					if _, e = core.AuthorizeNativeAPKInstall(r.Context(), proof); e == nil {
						t.Error("revoked proof authorized")
					}
				}
				if mode == "diagnostic-failure" {
					report := proof
					report.Phase = runtimeprovider.APKResolve
					invalid := report
					invalid.Attempt++
					if _, e = core.AuthorizeNativeAPKInstall(r.Context(), invalid); e == nil {
						t.Error("stale progress proof accepted")
					}
					if _, e = core.AuthorizeNativeAPKInstall(r.Context(), report); e != nil {
						t.Error("valid phase denied", e)
					}
					failure := runtimeprovider.NewNativeAPKFailure(runtimeprovider.APKResolve, fmt.Errorf("P4_RESOLUTION_WORKSPACE: %w", errors.New("P4_WORKSPACE_PARENT_PROPAGATION")))
					w.WriteHeader(503)
					_ = json.NewEncoder(w).Encode(map[string]string{"code": failure.Code(), "message": failure.Error()})
					return
				}
				receipt := nar.NativeAPKPublication{AppID: proof.AppID, ArtifactSHA256: proof.ArtifactSHA256, ProviderID: proof.ProviderID, RevisionSHA256: strings.Repeat("c", 64), RootSHA256: strings.Repeat("d", 64)}
				if mode == "wrong-receipt" {
					receipt.ProviderID = "other-provider"
				}
				_ = json.NewEncoder(w).Encode(receipt)
			}))
			defer provider.Close()
			s.cfg.ServiceControllerURL = provider.URL
			s.cfg.NativeInstalledProviderEnabled = true
			s.cfg.RuntimeProviderTimeout = time.Minute
			s.runtime = runtimeprovider.NewLocal()
			_, err = s.runtime.RegisterProvider(ctx, runtimeprovider.Provider{ID: "native-managed-test", NodeID: "test-node", Kind: "native-linux", Version: "test", Endpoint: provider.URL, Capabilities: installedNativeCapabilities(), State: runtimeprovider.ProviderOnline, Metadata: map[string]any{"managedNative": true, "nativeRuntimeContract": runtimeprovider.NativeRuntimeV2Contract, "nativeBootId": "11111111-1111-1111-1111-111111111111", "nativeControllerId": "controller-" + strings.Repeat("a", 24)}})
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(filepath.Join(inbox, "native.napp"), raw, 0600); err != nil {
				t.Fatal(err)
			}
			response := dispatchNARTest(t, s, admin, "nar.inbox.install", map[string]any{"fileName": "native.napp", "expectedSha256": preview.SHA256, "expectedCurrentSha256": ""})
			if response.OK || response.Error == nil || response.Error.Code != "NATIVE_INSTALL_PENDING" {
				t.Fatalf("job not queued: %+v", response.Error)
			}
			id := response.Error.Details.(map[string]string)["jobId"]
			job, ok, err := s.jobs.ClaimID(context.Background(), id, time.Now().UTC(), "worker-test", time.Minute)
			if err != nil || !ok {
				t.Fatal("job not claimed", err)
			}
			if err = os.Remove(filepath.Join(inbox, "native.napp")); err != nil {
				t.Fatal(err)
			}
			_, failure := s.executeNativeInstallJob(ctx, job, func(store.JobProgress) {})
			if mode == "diagnostic-failure" {
				if failure == nil || failure.Code != "P4_WORKSPACE_PARENT_PROPAGATION" || !strings.Contains(failure.Message, "phase=apk-resolve") {
					t.Fatal("diagnosis lost", failure)
				}
				progress, ok := mustS1fGet(t, s.jobs, job.ID)
				if !ok || progress.Progress.Phase != "apk-resolve" || progress.Progress.Percent != 50 {
					t.Fatal("actual progress lost", progress.Progress)
				}
				failed, e := s.jobs.Fail(context.Background(), job.ID, job.LeaseOwner, failure.Code, failure.Message, true, time.Second, time.Second)
				if e != nil || failed.Progress.Phase != "apk-resolve" || failed.Progress.Percent != 50 || failed.ErrorCode != failure.Code {
					t.Fatal("failed job lost diagnostics", failed, e)
				}
			}
			if calls.Load() != 1 {
				t.Fatal("wrong controller call count", calls.Load(), failure)
			}
			// Use the real jobs.get organization and app permission boundary.
			params, _ := json.Marshal(map[string]string{"id": id})
			rc := &requestContext{Context: ctx, server: s, request: protocol.Request{ID: "diagnostics", Method: "jobs.get", Params: params}}
			foreignOrg, _ := data.CreateOrganization(context.Background(), "Foreign", "native-diag-foreign")
			foreign := createScopedPlatformAdmin(t, data, foreignOrg.ID, "native-diag-other")
			denied, _ := s.dispatchWorkers(rc, foreign)
			if denied.response.OK || diagCalls.Load() != 0 {
				t.Fatal("foreign job evidence read")
			}
			detail, _ := s.dispatchWorkers(rc, admin)
			if !detail.response.OK || diagCalls.Load() != 1 {
				t.Fatal("authorized job evidence missing", detail.response.Error)
			}
			view := resultObject(t, detail.response.Result)
			if view["gatewayStatus"] != "available" || view["gateway"].(map[string]any)["id"] != id {
				t.Fatal(view)
			}
			if mode != "commit" {
				if failure == nil {
					t.Fatal("invalid publication committed")
				}
				if _, present, e := s.narStore.Get(doc.ID); e != nil || present {
					t.Fatal("failed job published an installation", e)
				}
				return
			}
			if failure != nil {
				t.Fatal(failure.Code, failure.Message)
			}
			// Reopen the canonical store: both installation and exact receipt survive.
			s.narStore, err = narstore.New(s.narStore.Root())
			if err != nil {
				t.Fatal(err)
			}
			item, present, err := s.narStore.Get(doc.ID)
			if err != nil || !present || item.Status == "broken" || len(item.NativeAPKPublications) != 1 || item.NativeAPKPublications[0].RevisionSHA256 != strings.Repeat("c", 64) || !mustOrganizationBundleAllowedRead(t, data, admin.OrganizationID, doc.ID) {
				t.Fatal("installation/receipt not committed", item, err)
			}
			if _, e := s.executeNativeInstallJob(ctx, job, func(store.JobProgress) {}); e != nil || calls.Load() != 1 {
				t.Fatal("commit replay failed", e)
			}
		})
	}
}
