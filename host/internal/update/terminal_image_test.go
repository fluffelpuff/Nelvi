package update

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTerminalRuntimeSourceRequiresVersionAndFiles(t *testing.T) {
	root := t.TempDir()
	version := "26.11.0.2611236"
	for path, content := range map[string]string{
		"VERSION":                                      version + "\n",
		"docker/terminal-runtime/Dockerfile":           "FROM scratch\n",
		"docker/terminal-runtime/bashrc":               "PS1='nelvi'\n",
		"src/backend/go.mod":                           "module nelvi\n",
		"src/backend/cmd/nelvi-terminal-agent/main.go": "package main\n",
	} {
		file := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if !validSourceForTerminal(root, version) {
		t.Fatal("complete terminal source rejected")
	}
	if validSourceForTerminal(root, "26.11.0.2611235") {
		t.Fatal("older source version accepted")
	}
	if err := os.Remove(filepath.Join(root, "docker/terminal-runtime/bashrc")); err != nil {
		t.Fatal(err)
	}
	if validSourceForTerminal(root, version) {
		t.Fatal("missing runtime component accepted")
	}
	if !dockerImageDigest.MatchString("sha256:" + strings.Repeat("a", 64)) {
		t.Fatal("image digest contract broken")
	}
}
