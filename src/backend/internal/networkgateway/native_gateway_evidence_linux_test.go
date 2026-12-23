//go:build linux

package networkgateway

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func gatewayEvidenceTestRoot(t *testing.T) string {
	t.Helper()
	if os.Geteuid() != 0 || os.Getegid() != 0 {
		t.Skip("requires root for private gateway evidence ownership")
	}
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	return root
}
func gatewayEvidenceTestRecord(kind, id string, now time.Time) NativeGatewayEvidence {
	return NativeGatewayEvidence{Kind: kind, ID: id, StartedAt: now, ObservedAt: now, Reason: "P6_GATEWAY_SCOPE_CHECKPOINT"}
}
func TestGatewayEvidencePersistenceAndExpiry(t *testing.T) {
	root := gatewayEvidenceTestRoot(t)
	s, err := openGatewayEvidenceStore(root)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	id := "session-" + strings.Repeat("a", 24)
	e := gatewayEvidenceTestRecord("session", id, now)
	if err = s.begin(e); err != nil {
		t.Fatal(err)
	}
	if err = s.begin(e); err == nil {
		t.Fatal("duplicate active scope accepted")
	}
	e.Granted = true
	e.Allowed = 3
	e.TargetDenied = 2
	e.ObservedAt = now.Add(time.Millisecond)
	if err = s.update(e); err != nil {
		t.Fatal(err)
	}
	// Reopen simulates loss of the gateway process without terminal publication.
	restarted, err := openGatewayEvidenceStore(root)
	if err != nil {
		t.Fatal(err)
	}
	got, err := readNativeGatewayEvidence(root, e.Kind, e.ID)
	if err != nil || got == nil || got.Final || got.Allowed != 3 || got.TargetDenied != 2 || !got.Granted {
		t.Fatal(got, err)
	}
	if other, err := readNativeGatewayEvidence(root, "install", e.ID); err != nil || other != nil {
		t.Fatal(other, err)
	}
	if err = restarted.begin(e); err != nil {
		t.Fatal(err)
	}
	e.Final = true
	e.Reason = "P6_GATEWAY_CONTROL_LOST"
	if err = restarted.update(e); err != nil {
		t.Fatal(err)
	}
	got, err = readNativeGatewayEvidence(root, e.Kind, e.ID)
	if err != nil || got == nil || !got.Final || got.Reason != e.Reason {
		t.Fatal(got, err)
	}
	if err = restarted.pruneRetained(now.Add(8 * 24 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, err = readNativeGatewayEvidence(root, e.Kind, e.ID); err != nil || got != nil {
		t.Fatal(got, err)
	}
}
func TestGatewayEvidenceRejectsUnsafeRecords(t *testing.T) {
	root := gatewayEvidenceTestRoot(t)
	s, err := openGatewayEvidenceStore(root)
	if err != nil {
		t.Fatal(err)
	}
	e := gatewayEvidenceTestRecord("install", "job-"+strings.Repeat("b", 32), time.Now().UTC())
	path := filepath.Join(s.dir, gatewayEvidenceFile(e.Kind, e.ID))
	if err = os.Symlink("/etc/passwd", path); err != nil {
		t.Fatal(err)
	}
	if _, err = readNativeGatewayEvidence(root, e.Kind, e.ID); err == nil {
		t.Fatal("symlink accepted")
	}
	if err = s.begin(e); err == nil {
		t.Fatal("unsafe record overwritten")
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(e)
	if err = os.WriteFile(path, append(raw, []byte(` {"secret":"untrusted"}`)...), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = readNativeGatewayEvidence(root, e.Kind, e.ID); err == nil {
		t.Fatal("trailing data accepted")
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, raw, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err = readNativeGatewayEvidence(root, e.Kind, e.ID); err == nil {
		t.Fatal("public file accepted")
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Link(path, path+".link"); err != nil {
		t.Fatal(err)
	}
	if _, err = readNativeGatewayEvidence(root, e.Kind, e.ID); err == nil {
		t.Fatal("hardlink accepted")
	}
	if _, err = readNativeGatewayEvidence(root, "install", "../../secret"); err == nil {
		t.Fatal("invalid ID accepted")
	}
}
func TestGatewayEvidenceRetentionCapacity(t *testing.T) {
	root := gatewayEvidenceTestRoot(t)
	s, err := openGatewayEvidenceStore(root)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for i := 0; i < gatewayEvidenceLimit; i++ {
		e := gatewayEvidenceTestRecord("install", fmt.Sprintf("job-%032x", i), now)
		e.Final = true
		e.Reason = "P6_GATEWAY_POLICY_UNAVAILABLE"
		raw, _ := json.Marshal(e)
		if err = os.WriteFile(filepath.Join(s.dir, gatewayEvidenceFile(e.Kind, e.ID)), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	e := gatewayEvidenceTestRecord("install", "job-"+strings.Repeat("f", 32), now)
	if err = s.begin(e); err == nil {
		t.Fatal("capacity exceeded")
	}
	if err = s.pruneRetained(now.Add(8 * 24 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err = s.begin(e); err != nil {
		t.Fatal(err)
	}
	if err = s.pruneRetained(now.Add(8 * 24 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(s.dir, gatewayEvidenceFile(e.Kind, e.ID))); err != nil {
		t.Fatal("active record removed", err)
	}
}
