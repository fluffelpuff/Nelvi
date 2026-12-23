package preview

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"nelvi/internal/nar"
	"nelvi/internal/narsource"
	"nelvi/internal/nexarelease"
)

func sourceProject(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in compiler is a shell script")
	}
	// A compiler that copies the entry: the preview passes the program on unread.
	compiler := filepath.Join(t.TempDir(), "nexac")
	if err := os.WriteFile(compiler, []byte("#!/bin/sh\ngrep -q component \"$4\" || exit 1\n{ printf NXBF; cat \"$4\"; } > \"$3\"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(nexarelease.CompilerEnv, compiler)
	dir := t.TempDir()
	manifest := narsource.AppManifest{Schema: narsource.AppSourceSchema, ID: "org.example.preview", Name: "Preview", Version: "0.1.0", Publisher: "Example", Description: "Test app", Icon: "code", Entry: "ui/main.nxsh", LaunchPermission: "org.example.preview.launch", Permissions: []string{"org.example.preview.launch"}, Windows: []narsource.WindowDefinition{{ID: "main", Title: "Preview Window", Initial: true}}}
	raw, _ := json.Marshal(manifest)
	for path, body := range map[string][]byte{"app.json": raw, "ui/main.nxsh": []byte("component Main() {}\n"), "sdk/nexa/nelvi.nxsh": []byte("\n")} {
		full := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, body, 0644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}
func buildFile(source, output string, _ io.Writer) error {
	doc, err := narsource.BuildApp(source)
	if err != nil {
		return err
	}
	return nar.WriteFile(output, doc)
}
func TestBuildSnapshotAndFailure(t *testing.T) {
	dir := sourceProject(t)
	output := filepath.Join(dir, "dist", "org.example.preview.napp")
	snap := BuildSnapshot(dir, output, buildFile, io.Discard)
	if !snap.OK || snap.AppID != "org.example.preview" || len(snap.Windows) != 1 || !strings.HasPrefix(string(snap.Program), "NXBFcomponent Main()") {
		t.Fatalf("invalid preview snapshot: %+v", snap)
	}
	if _, err := nar.ReadFile(output); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ui", "main.nxsh"), []byte("broken"), 0644); err != nil {
		t.Fatal(err)
	}
	bad := BuildSnapshot(dir, output, buildFile, io.Discard)
	if bad.OK || bad.Error == "" || bad.Program != nil {
		t.Fatalf("invalid sources must not show last valid UI: %+v", bad)
	}
}
func TestHTTPPreviewSecurityAndEvents(t *testing.T) {
	s := New()
	s.Publish(Snapshot{OK: true, AppID: "org.example"})
	h := s.Handler()
	page := httptest.NewRecorder()
	h.ServeHTTP(page, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:4173/README.txt", nil))
	if page.Code != http.StatusOK || !strings.Contains(page.Header().Get("Content-Security-Policy"), "default-src 'none'") {
		t.Fatalf("embedded file: %d %v", page.Code, page.Header())
	}
	for _, test := range []struct{ name, host, origin string }{
		{"rebinding", "evil.example:4173", ""}, {"cross-origin", "127.0.0.1:4173", "http://evil.example"},
	} {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "http://127.0.0.1:4173/api/preview", nil)
			req.Host = test.host
			if test.origin != "" {
				req.Header.Set("Origin", test.origin)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != 403 {
				t.Fatalf("expected forbidden, got %d", rec.Code)
			}
		})
	}
	req := httptest.NewRequest("GET", "http://127.0.0.1:4173/api/preview", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var payload Snapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil || payload.Revision != 1 || !payload.OK {
		t.Fatalf("bad json: %+v %v", payload, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := httptest.NewRequest("GET", "http://127.0.0.1:4173/events", nil).WithContext(ctx)
	messages := make(chan string, 3)
	w := &eventRecorder{events: messages}
	done := make(chan struct{})
	go func() { h.ServeHTTP(w, r); close(done) }()
	select {
	case msg := <-messages:
		if !strings.Contains(msg, "data: 1") {
			t.Fatal(msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no initial SSE event")
	}
	s.Publish(Snapshot{OK: false, Error: "invalid source"})
	select {
	case msg := <-messages:
		if !strings.Contains(msg, "data: 2") {
			t.Fatal(msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no reload event")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("SSE not closed")
	}
}

type eventRecorder struct {
	bytes.Buffer
	events chan string
}

func (w *eventRecorder) Header() http.Header         { return make(http.Header) }
func (w *eventRecorder) WriteHeader(int)             {}
func (w *eventRecorder) Write(p []byte) (int, error) { w.events <- string(p); return w.Buffer.Write(p) }
func (w *eventRecorder) Flush()                      {}
func TestSourceDigestIgnoresArtifacts(t *testing.T) {
	dir := sourceProject(t)
	first, err := digest(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(filepath.Join(dir, "dist"), 0755)
	_ = os.WriteFile(filepath.Join(dir, "dist", "test.napp"), []byte("change"), 0644)
	second, err := digest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatal("dist writes retriggered watcher")
	}
	_ = os.WriteFile(filepath.Join(dir, "ui/main.nxsh"), []byte("component Main() { }"), 0644)
	third, err := digest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if third == second {
		t.Fatal("source changes were not detected")
	}
}
