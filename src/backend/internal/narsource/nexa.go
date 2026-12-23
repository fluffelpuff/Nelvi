package narsource

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"nelvi/internal/nexarelease"
)

// NexaDeclarationsEnv names the directory with nelvi.nxsh, nelvi-ui.nxsh and nelvi-lib.nxsh
// (src/sdk/nexa). Without it the directory is searched from the app source upwards.
const NexaDeclarationsEnv = "NELVI_NEXA_SDK"

const nexaCompileTimeout = 2 * time.Minute

func isNexaEntry(entry string) bool { return strings.HasSuffix(strings.ToLower(entry), ".nxsh") }

func nexaDeclarationsDir(sourceDir string) (string, error) {
	if dir := os.Getenv(NexaDeclarationsEnv); dir != "" {
		return dir, nil
	}
	current, err := filepath.Abs(sourceDir)
	if err != nil {
		return "", err
	}
	for {
		candidate := filepath.Join(current, "sdk", "nexa")
		if _, err := os.Stat(filepath.Join(candidate, "nelvi.nxsh")); err == nil {
			return candidate, nil
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", fmt.Errorf("Nexa declarations sdk/nexa/nelvi.nxsh not found above %s (set %s)", sourceDir, NexaDeclarationsEnv)
		}
		current = parent
	}
}

// CompileNexa compiles the entry and the other .nxsh files of its directory
// together with the Nelvi declarations into one NXBF program.
func CompileNexa(entryPath string) ([]byte, error) {
	sdk, err := nexaDeclarationsDir(filepath.Dir(entryPath))
	if err != nil {
		return nil, err
	}
	compiler, err := nexarelease.Compiler()
	if err != nil {
		return nil, err
	}
	siblings, err := filepath.Glob(filepath.Join(filepath.Dir(entryPath), "*.nxsh"))
	if err != nil {
		return nil, err
	}
	sort.Strings(siblings)
	sources := []string{entryPath}
	for _, sibling := range siblings {
		if sibling != entryPath {
			sources = append(sources, sibling)
		}
	}
	sources = append(sources, filepath.Join(sdk, "nelvi.nxsh"), filepath.Join(sdk, "nelvi-ui.nxsh"), filepath.Join(sdk, "nelvi-lib.nxsh"))
	dir, err := os.MkdirTemp("", "nelvi-nexa-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	out := filepath.Join(dir, "program.nxb")
	ctx, cancel := context.WithTimeout(context.Background(), nexaCompileTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, compiler, append([]string{"compile", "--out", out}, sources...)...)
	var stderr bytes.Buffer
	command.Stderr = &stderr
	command.Stdout = &stderr
	if err := command.Run(); err != nil {
		return nil, fmt.Errorf("nexac failed: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return os.ReadFile(out)
}
