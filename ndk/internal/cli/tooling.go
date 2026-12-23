package cli

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"nelvi/internal/nar"
	"nelvi/internal/narsource"
)

func readEd25519PublicKey(path string) (ed25519.PublicKey, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(string(raw))
	decoded, decodeErr := base64.StdEncoding.DecodeString(trimmed)
	if decodeErr != nil {
		decoded = raw
	}
	if len(decoded) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("public key must be %d raw bytes or base64-encoded Ed25519 key", ed25519.PublicKeySize)
	}
	return ed25519.PublicKey(decoded), nil
}

func verify(args []string, out io.Writer) error {
	fs := newFlags("verify")
	publicKeyPath := fs.String("public-key", "", "optional trusted publisher public key file (base64 or raw Ed25519 key)")
	keyID := fs.String("key-id", "", "optional expected publisher key ID")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: ndk verify [--public-key FILE] [--key-id ID] ARTIFACT")
	}
	path := fs.Arg(0)
	document, err := nar.ReadFile(path)
	if err != nil {
		return err
	}
	if document.Signature == nil {
		return errors.New("artifact is unsigned; no NAR signature is available to verify")
	}
	if err := nar.Verify(document); err != nil {
		return fmt.Errorf("NAR signature verification failed: %w", err)
	}
	if strings.TrimSpace(*keyID) != "" && document.Signature.KeyID != strings.TrimSpace(*keyID) {
		return fmt.Errorf("publisher key ID mismatch: artifact has %q, expected %q", document.Signature.KeyID, strings.TrimSpace(*keyID))
	}
	if strings.TrimSpace(*publicKeyPath) != "" {
		publicKey, err := readEd25519PublicKey(*publicKeyPath)
		if err != nil {
			return fmt.Errorf("read expected publisher key: %w", err)
		}
		if !ed25519.PublicKey(document.Signature.PublicKey).Equal(publicKey) {
			return errors.New("artifact signature is valid, but it was not made by the supplied public key")
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(raw)
	_, _ = fmt.Fprintf(out, "Signature: valid (Ed25519)\nArtifact: %s (%s @ %s)\nKey ID: %s\nSHA-256: %s\nPublisher trust: not evaluated; configure trusted publisher policy in Nelvi Core separately.\n", path, document.ID, document.Version, document.Signature.KeyID, hex.EncodeToString(digest[:]))
	return nil
}

func serviceRuntimeTool(runtime string) []string {
	switch runtime {
	case "go":
		return []string{"go"}
	case "node":
		return []string{"node"}
	case "python":
		return []string{"python3", "python"}
	case "php":
		return []string{"php"}
	default:
		return nil
	}
}

func findRuntimeTool(runtime string) (string, error) {
	for _, candidate := range serviceRuntimeTool(runtime) {
		if path, err := exec.LookPath(candidate); err == nil {
			return path, nil
		}
	}
	return "", fmt.Errorf("local %s toolchain is not installed", runtime)
}

func checkServiceSource(source, runtime string) error {
	tool, err := findRuntimeTool(runtime)
	if err != nil {
		return err
	}
	manifest, err := narsource.ReadServiceManifest(source)
	if err != nil {
		return err
	}
	files := make([]string, 0, len(manifest.Files))
	for _, file := range manifest.Files {
		files = append(files, filepath.FromSlash(file.Source))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var command *exec.Cmd
	switch runtime {
	case "go":
		command = exec.CommandContext(ctx, tool, "test", "./...")
	case "node":
		checked := 0
		for _, file := range files {
			ext := strings.ToLower(filepath.Ext(file))
			if ext != ".js" && ext != ".mjs" && ext != ".cjs" {
				continue
			}
			cmd := exec.CommandContext(ctx, tool, "--check", file)
			cmd.Dir = source
			output, runErr := cmd.CombinedOutput()
			if runErr != nil {
				return fmt.Errorf("Node.js syntax check failed for %s: %w\n%s", file, runErr, strings.TrimSpace(string(output)))
			}
			checked++
		}
		if checked == 0 {
			return errors.New("Node.js service has no JavaScript source files to check")
		}
		return nil
	case "python":
		args := []string{"-c", "import ast,pathlib,sys; [ast.parse(pathlib.Path(p).read_text(encoding='utf-8'), filename=p) for p in sys.argv[1:]]"}
		for _, file := range files {
			if strings.EqualFold(filepath.Ext(file), ".py") {
				args = append(args, file)
			}
		}
		if len(args) == 2 {
			return errors.New("Python service has no Python source files to check")
		}
		command = exec.CommandContext(ctx, tool, args...)
	case "php":
		checked := 0
		for _, file := range files {
			if !strings.EqualFold(filepath.Ext(file), ".php") {
				continue
			}
			cmd := exec.CommandContext(ctx, tool, "-l", file)
			cmd.Dir = source
			output, runErr := cmd.CombinedOutput()
			if runErr != nil {
				return fmt.Errorf("PHP syntax check failed for %s: %w\n%s", file, runErr, strings.TrimSpace(string(output)))
			}
			checked++
		}
		if checked == 0 {
			return errors.New("PHP service has no PHP source files to check")
		}
		return nil
	default:
		return fmt.Errorf("local source checks are not supported for runtime %q", runtime)
	}
	command.Dir = source
	command.Env = append(os.Environ(), "GOWORK=off", "GOTOOLCHAIN=local")
	output, runErr := command.CombinedOutput()
	if runErr != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("%s local check timed out after 2 minutes", runtime)
		}
		return fmt.Errorf("%s local check failed: %w\n%s", runtime, runErr, strings.TrimSpace(string(output)))
	}
	return nil
}

func writeExclusiveKey(path string, content []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	complete := false
	defer func() {
		_ = file.Close()
		if !complete {
			_ = os.Remove(path)
		}
	}()
	if _, err := file.Write(content); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	complete = true
	return nil
}
