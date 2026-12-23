package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompatibilityCLIGatesBuildAndValidation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "example")
	call(t, "create", "--id", "org.example.demo", dir)
	call(t, "compatibility", "--source", dir)
	path := filepath.Join(dir, "ui", "main.nxsh")
	if err := os.WriteFile(path, []byte(strings.Replace(appTemplate, "\tviewnml", "\tasync fn refresh() {\n\t\tawait nelvi::SystemInfo();\n\t}\n\n\tviewnml", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Run([]string{"compatibility", "--source", dir, "--json"}, &out); err == nil {
		t.Fatal("missing permission not rejected")
	}
	var result struct {
		Target string `json:"target"`
		Errors int    `json:"errors"`
		Issues []struct {
			Code string `json:"code"`
		} `json:"issues"`
	}
	if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.Errors != 1 || result.Target != "1.0.0" {
		t.Fatalf("invalid JSON diagnostics %s: %v", out.String(), err)
	}
	for _, args := range [][]string{{"build", "--source", dir}, {"validate", dir}} {
		if err := Run(args, &bytes.Buffer{}); err == nil {
			t.Fatalf("%v incorrectly succeeded", args)
		}
	}
	manifestPath := filepath.Join(dir, "app.json")
	raw, e := os.ReadFile(manifestPath)
	if e != nil {
		t.Fatal(e)
	}
	var m map[string]any
	if e = json.Unmarshal(raw, &m); e != nil {
		t.Fatal(e)
	}
	m["permissions"] = append(m["permissions"].([]any), "nelvi.system.read")
	updated, e := json.MarshalIndent(m, "", "  ")
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(manifestPath, updated, 0o644); e != nil {
		t.Fatal(e)
	}
	call(t, "compatibility", "--source", dir)
	call(t, "build", "--source", dir)
	call(t, "validate", filepath.Join(dir, "dist", "org.example.demo.napp"))
	if err := Run([]string{"compatibility", "--source", dir, "--target", "2.0.0"}, &bytes.Buffer{}); err == nil {
		t.Fatal("unsupported version accepted")
	}
	if !strings.Contains(call(t, "compat", "--source", dir), "0 error(s)") {
		t.Fatal("missing summary")
	}
}
