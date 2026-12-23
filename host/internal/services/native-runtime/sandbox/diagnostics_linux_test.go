package sandbox

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestP10DiagnosticSurvivesFailedStartAndCleanup(t *testing.T) {
	l, r := lifecycleFixture(t)
	if e := l.save(r); e != nil {
		t.Fatal(e)
	}
	s, e := l.failedStart(r, errors.New("P3_OVERLAY_MOUNT: private secret"))
	if e == nil || !s.CleanupComplete || s.Phase != "failed" || s.Diagnostic == nil || s.Diagnostic.Code != "NATIVE_RUNTIME_STORAGE_FAILED" || s.Diagnostic.ID != r.Status.Binding.Session {
		t.Fatalf("unexpected result: %+v %v", s, e)
	}
	path := filepath.Join(l.dir, r.Status.Binding.Session+".json")
	raw, e := os.ReadFile(path)
	if e != nil || bytes.Contains(raw, []byte("private secret")) {
		t.Fatal("raw error leaked", e)
	}
	saved, e := readSessionRecord(path)
	if e != nil || saved.Status.Diagnostic == nil || saved.Status.Diagnostic.Stage != "constructing" {
		t.Fatalf("lost evidence: %+v %v", saved, e)
	}
	copy := saved.copyStatus()
	copy.Diagnostic.Code = "foreign"
	if saved.Status.Diagnostic.Code == "foreign" {
		t.Fatal("mutable diagnostic alias")
	}
}
func TestP10RawOutputBoundOwnershipAndRetention(t *testing.T) {
	l, r := lifecycleFixture(t)
	if e := l.save(r); e != nil {
		t.Fatal(e)
	}
	id := r.Status.Binding.Session
	f, e := openRawDiagnostic(l.root, id)
	if e != nil {
		t.Fatal(e)
	}
	if e = drainRawDiagnostic(f, strings.NewReader(strings.Repeat("a", rawDiagnosticLimit*2))); e != nil {
		t.Fatal(e)
	}
	if e = f.Close(); e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(l.root, "sessions", ".diagnostics", id+".log")
	st, e := os.Stat(path)
	if e != nil || st.Size() != rawDiagnosticLimit || st.Mode().Perm() != 0600 {
		t.Fatal(st, e)
	}
	if _, e = openRawDiagnostic(l.root, id); e == nil {
		t.Fatal("overwrote diagnostic")
	}
	now := time.Now()
	old := now.Add(-8 * 24 * time.Hour)
	if e = os.Chtimes(path, old, old); e != nil {
		t.Fatal(e)
	}
	if e = l.pruneRawDiagnostics(now); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(path); e != nil {
		t.Fatal("active record purged", e)
	}
	// Only terminal, journal-proven resources can be purged.
	r.Status.Phase = "failed"
	r.Status.CleanupComplete = true
	if e = l.save(r); e != nil {
		t.Fatal(e)
	}
	if e = l.pruneRawDiagnostics(now); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(path); !os.IsNotExist(e) {
		t.Fatal("expired log not purged", e)
	}
	if e = os.Symlink(filepath.Join(l.root, "foreign"), path); e != nil {
		t.Fatal(e)
	}
	if _, e = openRawDiagnostic(l.root, id); e == nil {
		t.Fatal("symlink accepted")
	}
	if e = l.pruneRawDiagnostics(now); e == nil {
		t.Fatal("unsafe log purged")
	}
}
func TestP10CPUCounterParsing(t *testing.T) {
	p := filepath.Join(t.TempDir(), "cpu.stat")
	for _, tc := range []struct {
		raw   string
		valid bool
		value uint64
	}{{"usage_usec 42\nnr_throttled 5\n", true, 42}, {"usage_usec 0\n", true, 0}, {"usage_usec 1\nusage_usec 2\n", false, 0}, {"usage_usec -1\n", false, 0}, {"nr_throttled 1\n", false, 0}, {strings.Repeat("a", 8193), false, 0}} {
		if e := os.WriteFile(p, []byte(tc.raw), 0600); e != nil {
			t.Fatal(e)
		}
		v, e := readCPUUsage(p)
		if (e == nil) != tc.valid || tc.valid && v != tc.value {
			t.Fatalf("invalid parse: %d %v", v, e)
		}
	}
}
func TestP10DiagnosticClassificationIsBounded(t *testing.T) {
	id := fixture().Session
	d := diagnosticFor(id, "starting", context.DeadlineExceeded)
	if !d.valid(id) || d.Code != "NATIVE_RUNTIME_TIMEOUT" || d.valid("foreign") {
		t.Fatal(d)
	}
	d.Code = "private stderr"
	if d.valid(id) {
		t.Fatal("raw stderr accepted")
	}
}

func TestRetainedRawReadOwnershipAndBound(t *testing.T) {
	l, r := lifecycleFixture(t)
	id := r.Status.Binding.Session
	f, e := openRawDiagnostic(l.root, id)
	if e != nil {
		t.Fatal(e)
	}
	raw := []byte{0, 255, 'a'}
	if _, e = f.Write(raw); e != nil {
		t.Fatal(e)
	}
	if e = f.Close(); e != nil {
		t.Fatal(e)
	}
	got, e := readRawDiagnostic(l.root, id)
	if e != nil || !bytes.Equal(got, raw) {
		t.Fatal(got, e)
	}
	path := filepath.Join(l.root, "sessions", ".diagnostics", id+".log")
	if e = os.Link(path, path+".link"); e != nil {
		t.Fatal(e)
	}
	if _, e = readRawDiagnostic(l.root, id); e == nil {
		t.Fatal("hardlink accepted")
	}
	if e = os.Remove(path + ".link"); e != nil {
		t.Fatal(e)
	}
	if e = os.Chmod(path, 0644); e != nil {
		t.Fatal(e)
	}
	if _, e = readRawDiagnostic(l.root, id); e == nil {
		t.Fatal("public log accepted")
	}
	if e = os.Remove(path); e != nil {
		t.Fatal(e)
	}
	if e = os.Symlink("/etc/passwd", path); e != nil {
		t.Fatal(e)
	}
	if _, e = readRawDiagnostic(l.root, id); e == nil {
		t.Fatal("symlink accepted")
	}
	if e = os.Remove(path); e != nil {
		t.Fatal(e)
	}
	if got, e = readRawDiagnostic(l.root, id); e != nil || got != nil {
		t.Fatal("missing log represented as captured", got, e)
	}
}
