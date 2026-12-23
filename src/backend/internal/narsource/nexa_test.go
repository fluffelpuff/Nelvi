package narsource

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nelvi/internal/nar"
	"nelvi/internal/nexarelease"
)

// writeFakeNexac stands in for nexac: it writes an NXBF-looking file to --out and
// records the sources it was given.
func writeFakeNexac(t *testing.T, dir string) (compiler, record string) {
	t.Helper()
	record = filepath.Join(dir, "sources.txt")
	compiler = filepath.Join(dir, "nexac")
	script := "#!/bin/sh\nif [ \"$1\" != compile ] || [ \"$2\" != --out ]; then exit 3; fi\nout=\"$3\"\nshift 3\nprintf '%s\\n' \"$@\" > " + record + "\nprintf 'NXBF-test-program' > \"$out\"\n"
	if err := os.WriteFile(compiler, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return compiler, record
}

func writeNexaApp(t *testing.T, root string) string {
	t.Helper()
	src := filepath.Join(root, "apps", "demo")
	if err := os.MkdirAll(filepath.Join(src, "ui"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "sdk", "nexa"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"nelvi.nxsh", "nelvi-ui.nxsh", "nelvi-lib.nxsh"} {
		if err := os.WriteFile(filepath.Join(root, "sdk", "nexa", name), []byte("\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	manifest := `{"schema":"nelvi.app-source/v1","id":"nelvi.demo","name":"Demo","version":"26.12.0.26122114","publisher":"Nelvi","description":"Demo app.","icon":"app","entry":"ui/demo.nxsh","launchPermission":"nelvi.demo.read","permissions":["nelvi.demo.read"],"windows":[{"id":"main","title":"Demo","initial":true,"width":600,"height":400}],"delivery":"prebuilt","defaultLocale":"en-US","locales":{"en-US":"locales/en-US.json"}}`
	if err := os.WriteFile(filepath.Join(src, "app.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(src, "locales"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "locales", "en-US.json"), []byte(`{"app.name":"Demo"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"demo.nxsh", "helper.nxsh"} {
		if err := os.WriteFile(filepath.Join(src, "ui", name), []byte("component Main() {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return src
}

func TestBuildAppCompilesNexaEntryIntoNexaResource(t *testing.T) {
	root := t.TempDir()
	src := writeNexaApp(t, root)
	compiler, record := writeFakeNexac(t, t.TempDir())
	t.Setenv(nexarelease.CompilerEnv, compiler)
	doc, err := BuildApp(src)
	if err != nil {
		t.Fatal(err)
	}
	ui, ok := doc.Resource("ui.main")
	if !ok || ui.Type != nar.ResourceTypeNexa || string(ui.Content) != "NXBF-test-program" {
		t.Fatalf("unexpected UI resource: %#v", ui)
	}
	raw, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Fields(string(raw))
	if len(lines) != 5 || filepath.Base(lines[0]) != "demo.nxsh" || filepath.Base(lines[1]) != "helper.nxsh" || filepath.Base(lines[2]) != "nelvi.nxsh" || filepath.Base(lines[3]) != "nelvi-ui.nxsh" || filepath.Base(lines[4]) != "nelvi-lib.nxsh" {
		t.Fatalf("compiler got %v", lines)
	}
}

func TestBuildAppRejectsNexaOutputThatIsNotNXBF(t *testing.T) {
	root := t.TempDir()
	src := writeNexaApp(t, root)
	compiler, _ := writeFakeNexac(t, t.TempDir())
	t.Setenv(nexarelease.CompilerEnv, compiler)
	if err := os.WriteFile(compiler, []byte("#!/bin/sh\nprintf 'garbage' > \"$3\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildApp(src); err == nil || !strings.Contains(err.Error(), "NXBF") {
		t.Fatalf("expected NXBF rejection, got %v", err)
	}
}

func TestBuildAppReportsMissingNexaCompiler(t *testing.T) {
	root := t.TempDir()
	src := writeNexaApp(t, root)
	t.Setenv(nexarelease.CompilerEnv, filepath.Join(t.TempDir(), "missing"))
	if _, err := BuildApp(src); err == nil || !strings.Contains(err.Error(), "nexac failed") {
		t.Fatalf("expected compiler failure, got %v", err)
	}
}
