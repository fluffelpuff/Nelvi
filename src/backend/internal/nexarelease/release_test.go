package nexarelease

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func archiveWith(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	gz := gzip.NewWriter(&buffer)
	writer := tar.NewWriter(gz)
	for name, content := range files {
		if err := writer.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(content)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	writer.Close()
	gz.Close()
	return buffer.Bytes()
}

func releaseFor(t *testing.T, archive []byte) Release {
	t.Helper()
	sum := sha256.Sum256(archive)
	return Release{Schema: 1, Repository: "owner/Nexa", Tag: "v1.0.0", Version: "1.0.0",
		Files: []File{{Name: "nexa-1.0.0-x86_64-unknown-linux-gnu.tar.gz", SHA256: hex.EncodeToString(sum[:])}}}
}

func TestInstallVerifiesChecksumAndUnpacksOnlyNexac(t *testing.T) {
	archive := archiveWith(t, map[string]string{"nexa-1.0.0-x86_64-unknown-linux-gnu/nexac": "compiler", "nexa-1.0.0-x86_64-unknown-linux-gnu/nxvm": "vm"})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(archive) }))
	defer server.Close()
	dir := t.TempDir()
	target, err := releaseFor(t, archive).Install(context.Background(), "amd64", dir, server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(target); string(raw) != "compiler" {
		t.Fatalf("unexpected nexac %q", raw)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("only nexac may be unpacked, got %d files", len(entries))
	}
}

func TestInstallRejectsWrongChecksumAndMissingCompiler(t *testing.T) {
	archive := archiveWith(t, map[string]string{"x/nexac": "compiler"})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(archive) }))
	defer server.Close()
	release := releaseFor(t, archive)
	release.Files[0].SHA256 = strings.Repeat("0", 64)
	if _, err := release.Install(context.Background(), "amd64", t.TempDir(), server.URL); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("expected checksum failure, got %v", err)
	}
	other := archiveWith(t, map[string]string{"x/other": "no compiler"})
	server2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(other) }))
	defer server2.Close()
	if _, err := releaseFor(t, other).Install(context.Background(), "amd64", t.TempDir(), server2.URL); err == nil || !strings.Contains(err.Error(), "nexac") {
		t.Fatalf("expected missing nexac, got %v", err)
	}
	if _, err := releaseFor(t, archive).Install(context.Background(), "riscv64", t.TempDir(), server.URL); err == nil {
		t.Fatal("unknown architecture accepted")
	}
}

func TestLoadValidatesTheShippedReleaseFile(t *testing.T) {
	release, err := Load(filepath.Join("..", "..", "..", "nexa-release.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, goarch := range []string{"amd64", "arm64"} {
		if _, err := release.CompilerArchive(goarch); err != nil {
			t.Fatal(err)
		}
	}
	bad := filepath.Join(t.TempDir(), "bad.json")
	os.WriteFile(bad, []byte(`{"schema":1,"repository":"../x","tag":"v1.0.0","version":"1.0.0","files":[]}`), 0o644)
	if _, err := Load(bad); err == nil {
		t.Fatal("bad repository accepted")
	}
}

func TestLoadAcceptsLabelledTagOnly(t *testing.T) {
	for _, c := range []struct {
		tag, version string
		ok           bool
	}{
		{"v1.0.0", "1.0.0", true},
		{"v1.0.0-beta.2", "1.0.0", true}, // Nexa's beta: label on the tag only
		{"v1.0.0-rc.1", "1.0.0-rc.1", true},
		{"v1.0.0-beta.2", "1.0.0-rc.1", false},
		{"v1.0.1", "1.0.0", false},
		{"v1.0.0-", "1.0.0", false},
	} {
		file := filepath.Join(t.TempDir(), "release.json")
		os.WriteFile(file, []byte(`{"schema":1,"repository":"owner/Nexa","tag":"`+c.tag+`","version":"`+c.version+`","files":[]}`), 0o644)
		if _, err := Load(file); (err == nil) != c.ok {
			t.Errorf("tag %q version %q: err=%v", c.tag, c.version, err)
		}
	}
}
