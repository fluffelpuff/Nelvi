package llmkit

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"nelvi/internal/narsource"
)

func TestGeneratedKitIsDeterministicAndComplete(t *testing.T) {
	a, err := Data()
	if err != nil {
		t.Fatal(err)
	}
	b, err := Data()
	if err != nil || !bytes.Equal(a, b) {
		t.Fatal("nondeterministic NDK LLM kit export", err)
	}
	reader, err := zip.NewReader(bytes.NewReader(a), int64(len(a)))
	if err != nil {
		t.Fatal(err)
	}
	found := map[string][]byte{}
	// Validates manifest hashes and prevents broken/misleading documentation.
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "kit.zip"), a, 0644); err != nil {
		t.Fatal(err)
	}
	if err := extractForTest(reader, root, found); err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{"README.md", "AI_INSTRUCTIONS.md", "FULL_LLM_CONTEXT.md", "docs/NEXA.md", "docs/NAR.md", "docs/APP-API.md", "sdk/nexa/nelvi.nxsh", "references/NEXA_COMPONENTS.md", "references/NEXA_API.md", "MANIFEST.json", "examples/hello-world/app.json", "examples/notifications/app.json", "examples/native-firefox-v2/app.json"} {
		if _, ok := found[required]; !ok {
			t.Fatal("missing LLM kit entry", required)
		}
	}
	var mf manifest
	if err := json.Unmarshal(found["MANIFEST.json"], &mf); err != nil {
		t.Fatal(err)
	}
	if mf.Version != ProductVersion || mf.Status != "documentation-draft" {
		t.Fatal("invalid version or release gate", mf)
	}
	if len(mf.Files) != len(found)-1 {
		t.Fatalf("manifest mismatch: %d != %d", len(mf.Files), len(found)-1)
	}
	for _, item := range mf.Files {
		contents, ok := found[item.Path]
		if !ok {
			t.Fatal("manifest file absent", item.Path)
		}
		sum := sha256.Sum256(contents)
		if item.Bytes != len(contents) || item.SHA256 != hex.EncodeToString(sum[:]) {
			t.Fatal("wrong digest", item.Path)
		}
	}
	// Check extracted, user-visible files, not the compressed ZIP byte stream:
	// deflate data may coincidentally contain an ASCII "rc5" sequence.
	internalVersion := regexp.MustCompile(`(?i)\bRC[0-9]+(?:[.-][0-9]+)*\b|1\.0\.0-rc`)
	for name, body := range found {
		if internalVersion.MatchString(name) || internalVersion.Match(body) {
			t.Fatalf("internal version exposed in LLM kit file %s", name)
		}
	}
	for _, name := range []string{"hello-world", "notifications", "native-firefox-v2"} {
		project := filepath.Join(root, "examples", name)
		if _, err := narsource.BuildApp(project); err != nil {
			t.Fatalf("example %s is not buildable: %v", name, err)
		}
	}
	// Technical snapshots must be unchanged canonical docs rather than manual copies.
	repoPublicDocs := filepath.Join("..", "..", "..", "docs", "public")
	for _, name := range []string{"NAR.md", "NEXA.md", "APP-API.md", "PERMISSIONS.md"} {
		canonical, err := os.ReadFile(filepath.Join(repoPublicDocs, name))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(found["docs/"+name], canonical) {
			t.Fatal("out-of-sync public documentation", name)
		}
	}
}

func extractForTest(reader *zip.Reader, root string, found map[string][]byte) error {
	for _, file := range reader.File {
		f, err := file.Open()
		if err != nil {
			return err
		}
		var buf bytes.Buffer
		_, err = buf.ReadFrom(f)
		_ = f.Close()
		if err != nil {
			return err
		}
		found[file.Name] = buf.Bytes()
		path := filepath.Join(root, filepath.FromSlash(file.Name))
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			return err
		}
		if err := os.WriteFile(path, buf.Bytes(), 0644); err != nil {
			return err
		}
	}
	return nil
}

func TestExportDoesNotOverwriteUserFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kit.zip")
	n, hash, err := Export(path)
	if err != nil || n < 1000 || len(hash) != 64 {
		t.Fatal("failed to export LLM kit", n, hash, err)
	}
	if _, _, err = Export(path); err == nil {
		t.Fatal("overwrote an existing LLM kit")
	}
	if _, _, err = Export(strings.TrimSuffix(path, ".zip") + ".txt"); err == nil {
		t.Fatal("accepted non-ZIP output")
	}
}
