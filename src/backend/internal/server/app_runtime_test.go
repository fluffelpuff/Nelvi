package server

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nelvi/internal/config"
	"nelvi/internal/nar"
	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

// Returns a raw credential only for in-process HTTP authorization tests.
func resourceSession(t *testing.T, data *store.Store) (string, string) {
	t.Helper()
	token, session, err := data.CreateSession(context.Background(), mustListUsers(t, data)[0].ID, "resource-test", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return token, session.ID
}
func withResourceSession(req *http.Request, token string) *http.Request {
	req.Header.Set("Authorization", "NelviSession "+token)
	return req
}

func writeRuntimeBundle(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	bundleDir := filepath.Join(root, "demo")
	if err := os.MkdirAll(bundleDir, 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := `{
      "manifestVersion":"nelvi.bundle/1",
      "id":"example.runtime",
      "name":"Runtime",
      "version":"1.0.0",
      "requires":{"coreModel":"1","protocol":"nelvi/1"},
      "permissions":[{"id":"example.runtime.read","label":"Read"},{"id":"example.runtime.write","label":"Write"}],
      "entities":[{"id":"example.runtime.item","version":"1.0.0","label":"Item","pluralLabel":"Items","permissions":{"read":"example.runtime.read","create":"example.runtime.write","update":"example.runtime.write","delete":"example.runtime.write"},"fields":[{"id":"name","label":"Name","type":"string"}]}]
    }`
	if err := os.WriteFile(filepath.Join(bundleDir, "nelvi-bundle.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	return root
}

func allowRuntimeBundle(t *testing.T, dataStore interface {
	AssignOrganizationBundle(context.Context, string, string, string, bool) (store.OrganizationBundle, error)
}) {
	t.Helper()
	for _, id := range []string{"example.runtime", "example.runtime.app"} {
		if _, err := dataStore.AssignOrganizationBundle(context.Background(), store.DefaultOrganizationID, id, id, true); err != nil {
			t.Fatal(err)
		}
	}
}

// installRuntimeApp installs the app that uses the entities of writeRuntimeBundle.
func installRuntimeApp(t *testing.T, s *Server) {
	t.Helper()
	app := nar.NewDocument(nar.FormatApp, "example.runtime.app", "1.0.0", "Runtime App")
	app.Permissions = []string{"example.runtime.read"}
	app.Resources = []nar.Resource{nar.NewResource("ui.main", nar.ResourceTypeNexa, "application/vnd.nexa.nxbf", []byte("NXBF-test"))}
	app.App = &nar.AppSpec{Windows: []nar.WindowDefinition{{ID: "main", Title: "Runtime App", UI: "ui.main", Initial: true}}}
	raw, err := nar.Encode(app)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.narStore.InstallArtifact("runtime.napp", raw); err != nil {
		t.Fatal(err)
	}
}

func TestAppContextRejectsUndeclaredWritePermission(t *testing.T) {
	dataStore := testStore(t)
	bundleRoot := writeRuntimeBundle(t)
	s, err := newTestServer(t, config.Config{BundleDir: bundleRoot, EventReplayCapacity: 32}, dataStore)
	if err != nil {
		t.Fatal(err)
	}
	installRuntimeApp(t, s)
	allowRuntimeBundle(t, dataStore)
	raw, _ := json.Marshal(map[string]any{"type": "example.runtime.item", "data": map[string]any{"name": "x"}})
	base := mustListUsers(t, dataStore)[0]
	admin, ok := mustContextualUserRead(t, dataStore, base.ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("default organization context missing")
	}
	denied := s.authorizeAppContext(context.Background(), protocol.Request{ID: "req-test", Method: "entities.create", Params: raw, Context: &protocol.ClientContext{AppID: "example.runtime.app", WindowID: "w1"}}, admin)
	if denied == nil || denied.Error == nil || denied.Error.Code != "APP_PERMISSION_NOT_DECLARED" {
		t.Fatalf("expected APP_PERMISSION_NOT_DECLARED, got %#v", denied)
	}
}

func TestAppContextAllowsDeclaredReadPermission(t *testing.T) {
	dataStore := testStore(t)
	bundleRoot := writeRuntimeBundle(t)
	s, err := newTestServer(t, config.Config{BundleDir: bundleRoot, EventReplayCapacity: 32}, dataStore)
	if err != nil {
		t.Fatal(err)
	}
	installRuntimeApp(t, s)
	allowRuntimeBundle(t, dataStore)
	raw, _ := json.Marshal(map[string]any{"type": "example.runtime.item", "limit": 10})
	base := mustListUsers(t, dataStore)[0]
	admin, ok := mustContextualUserRead(t, dataStore, base.ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("default organization context missing")
	}
	if denied := s.authorizeAppContext(context.Background(), protocol.Request{ID: "req-test", Method: "entities.query", Params: raw, Context: &protocol.ClientContext{AppID: "example.runtime.app", WindowID: "w1"}}, admin); denied != nil {
		t.Fatalf("unexpected denial: %#v", denied)
	}
}

func TestAppContextRejectsBundleOutsideActiveOrganization(t *testing.T) {
	dataStore := testStore(t)
	bundleRoot := writeRuntimeBundle(t)
	s, err := newTestServer(t, config.Config{BundleDir: bundleRoot, EventReplayCapacity: 32}, dataStore)
	if err != nil {
		t.Fatal(err)
	}
	installRuntimeApp(t, s)
	base := mustListUsers(t, dataStore)[0]
	admin, ok := mustContextualUserRead(t, dataStore, base.ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("default organization context missing")
	}
	raw, _ := json.Marshal(map[string]any{"type": "example.runtime.item", "limit": 10})
	denied := s.authorizeAppContext(context.Background(), protocol.Request{ID: "req-org-denied", Method: "entities.query", Params: raw, Context: &protocol.ClientContext{AppID: "example.runtime.app", WindowID: "w1"}}, admin)
	if denied == nil || denied.Error == nil || denied.Error.Code != "APP_ORGANIZATION_DENIED" {
		t.Fatalf("expected APP_ORGANIZATION_DENIED, got %#v", denied)
	}
}

func TestBundleAppCannotBorrowCoreAdministrationPermission(t *testing.T) {
	dataStore := testStore(t)
	bundleRoot := writeRuntimeBundle(t)
	s, err := newTestServer(t, config.Config{BundleDir: bundleRoot, EventReplayCapacity: 32}, dataStore)
	if err != nil {
		t.Fatal(err)
	}
	installRuntimeApp(t, s)
	allowRuntimeBundle(t, dataStore)
	base := mustListUsers(t, dataStore)[0]
	admin, ok := mustContextualUserRead(t, dataStore, base.ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("default organization context missing")
	}
	denied := s.authorizeAppContext(context.Background(), protocol.Request{ID: "req-core-denied", Method: "users.list", Params: json.RawMessage(`{}`), Context: &protocol.ClientContext{AppID: "example.runtime.app", WindowID: "w1"}}, admin)
	if denied == nil || denied.Error == nil || denied.Error.Code != "APP_PERMISSION_NOT_DECLARED" {
		t.Fatalf("expected APP_PERMISSION_NOT_DECLARED, got %#v", denied)
	}
}

func TestCoreSettingsAppMayUseDeclaredCoreAPI(t *testing.T) {
	dataStore := testStore(t)
	s, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), EventReplayCapacity: 32}, dataStore)
	if err != nil {
		t.Fatal(err)
	}
	base := mustListUsers(t, dataStore)[0]
	admin, ok := mustContextualUserRead(t, dataStore, base.ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("default organization context missing")
	}
	if denied := s.authorizeAppContext(context.Background(), protocol.Request{ID: "req-core-allowed", Method: "settings.get", Params: json.RawMessage(`{}`), Context: &protocol.ClientContext{AppID: "nelvi.settings", WindowID: "w-settings"}}, admin); denied != nil {
		t.Fatalf("unexpected core app denial: %#v", denied)
	}
}

func installNARReferenceBundle(t *testing.T, s *Server) {
	t.Helper()
	path := filepath.Join("..", "..", "..", "examples", "nar", "example-product.nbundle")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := s.narStore.Install("example-product.nbundle", raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.AssignOrganizationBundle(context.Background(), store.DefaultOrganizationID, inst.ID, inst.BundleID, true); err != nil {
		t.Fatal(err)
	}
	s.wakeNARRuntimes()
}

func TestNARAppCatalogExposesAppInstanceWindowTypes(t *testing.T) {
	dataStore := testStore(t)
	s, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), StaticDir: t.TempDir(), EventReplayCapacity: 32}, dataStore)
	if err != nil {
		t.Fatal(err)
	}
	installNARReferenceBundle(t, s)
	base := mustListUsers(t, dataStore)[0]
	admin, ok := mustContextualUserRead(t, dataStore, base.ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("default organization context missing")
	}
	catalog, err := s.appCatalog(context.Background(), admin)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(catalog)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, token := range []string{`"id":"com.example.notes"`, `"kind":"nar"`, `"singleInstance":true`, `"id":"editor"`, `"uiResource":"ui.main"`, `"singleton":false`} {
		if !strings.Contains(text, token) {
			t.Fatalf("NAR catalog missing %s: %s", token, text)
		}
	}
}

func TestNARAppResourcesWebSocketOnly(t *testing.T) {
	data := testStore(t)
	srv, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), StaticDir: t.TempDir(), EventReplayCapacity: 32}, data)
	if err != nil {
		t.Fatal(err)
	}
	installNARReferenceBundle(t, srv)
	user, ok := mustContextualUserRead(t, data, mustListUsers(t, data)[0].ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("admin context missing")
	}
	program := testAppResourceRPC(t, srv, user, "apps.resources.get", "com.example.notes", "ui.main")
	if !program.OK {
		t.Fatalf("ui.main: %+v", program.Error)
	}
	if body := program.Result.(map[string]any); body["encoding"] != "base64" || body["type"] != nar.ResourceTypeNexa || body["content"] == "" {
		t.Fatal("invalid WebSocket resource ui.main")
	}
	worker := testAppResourceRPC(t, srv, user, "apps.resources.get", "com.example.notes", "worker.export")
	if worker.OK {
		t.Fatal("private backend worker exposed through WebSocket")
	}
}

func assertPrebuiltSystemAppUI(t *testing.T, appID string) {
	t.Helper()
	data := testStore(t)
	srv, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), StaticDir: t.TempDir(), EventReplayCapacity: 32}, data)
	if err != nil {
		t.Fatal(err)
	}
	user, ok := mustContextualUserRead(t, data, mustListUsers(t, data)[0].ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("admin context missing")
	}
	response := testAppResourceRPC(t, srv, user, "apps.resources.get", appID, "ui.main")
	if !response.OK {
		t.Fatalf("prebuilt app %s resource: %+v", appID, response.Error)
	}
	body := response.Result.(map[string]any)
	// An app ships its compiled program, not the source.
	if body["type"] != nar.ResourceTypeNexa || body["size"].(int) == 0 {
		t.Fatalf("incorrect app program %s: %v", appID, body["type"])
	}
}

func TestConsolidatedAdminCenterUIIsServedFromNAROnly(t *testing.T) {
	assertPrebuiltSystemAppUI(t, "nelvi.admin-center")
}
func TestPrebuiltSettingsUIIsServedFromNAROnly(t *testing.T) {
	assertPrebuiltSystemAppUI(t, "nelvi.settings")
}
func TestPrebuiltFilesUIIsServedFromNAROnly(t *testing.T) {
	assertPrebuiltSystemAppUI(t, "nelvi.files")
}
func TestConsolidatedBackgroundUIIsNotPreinstalled(t *testing.T) {
	data := testStore(t)
	srv, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), StaticDir: t.TempDir(), EventReplayCapacity: 32}, data)
	if err != nil {
		t.Fatal(err)
	}
	user, ok := mustContextualUserRead(t, data, mustListUsers(t, data)[0].ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("admin context missing")
	}
	got := testAppResourceRPC(t, srv, user, "apps.resources.get", "nelvi.background", "ui.main")
	if got.OK {
		t.Fatal("background app unexpectedly preinstalled")
	}
}

func TestNARAppContextIsRecognizedAndCarriesInstanceID(t *testing.T) {
	dataStore := testStore(t)
	s, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), EventReplayCapacity: 32}, dataStore)
	if err != nil {
		t.Fatal(err)
	}
	installNARReferenceBundle(t, s)
	base := mustListUsers(t, dataStore)[0]
	admin, ok := mustContextualUserRead(t, dataStore, base.ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("default organization context missing")
	}
	request := protocol.Request{ID: "req-nar", Method: "jobs.get", Params: json.RawMessage(`{"id":"missing"}`), Context: &protocol.ClientContext{AppID: "com.example.notes", AppInstanceID: "instance-1", WindowID: "window-1"}}
	if denied := s.authorizeAppContext(context.Background(), request, admin); denied != nil {
		t.Fatalf("NAR app context unexpectedly rejected: %#v", denied)
	}
	encoded, err := json.Marshal(request.Context)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"appInstanceId":"instance-1"`) {
		t.Fatalf("instance id missing from protocol context: %s", encoded)
	}
}

func TestSystemAppsAreManagedNARComponents(t *testing.T) {
	dataStore := testStore(t)
	s, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), StaticDir: t.TempDir(), EventReplayCapacity: 32}, dataStore)
	if err != nil {
		t.Fatal(err)
	}
	installations, err := s.narStore.List()
	if err != nil {
		t.Fatal(err)
	}

	expectedSources := map[string]string{
		"nelvi.files":        "core/nelvi.files",
		"nelvi.secrets":      "distribution/artifacts/nelvi.secrets.napp",
		"nelvi.settings":     "core/nelvi.settings",
		"nelvi.admin-center": "core/nelvi.admin-center",
	}
	excluded := map[string]bool{
		"nelvi.apps":          true,
		"nelvi.performance":   true,
		"nelvi.users":         true,
		"nelvi.addons":        true,
		"nelvi.background":    true,
		"nelvi.network":       true,
		"nelvi.organizations": true,
		"nelvi.system":        true,
		"nelvi.test-center":   true,
	}
	foundInstallations := map[string]bool{}
	for _, installation := range installations {
		if installation.ID == systemBundleID {
			t.Fatalf("removed transitional system bundle is still installed: %#v", installation)
		}
		if excluded[installation.ID] {
			t.Fatalf("consolidated app %s must not be installed by the default distribution", installation.ID)
		}
		source, ok := expectedSources[installation.ID]
		if !ok {
			continue
		}
		foundInstallations[installation.ID] = true
		if installation.ArtifactKind != "app" || installation.SourceType != map[bool]string{true: "core", false: "distribution"}[strings.HasPrefix(source, "core/")] || !installation.Managed || installation.ManagedSource != source {
			t.Fatalf("%s must be a prebuilt distribution .napp: %#v", installation.ID, installation)
		}
	}
	for id := range expectedSources {
		if !foundInstallations[id] {
			t.Fatalf("prebuilt %s distribution app missing", id)
		}
	}

	apps, err := s.appCatalog(context.Background(), mustListUsers(t, dataStore)[0])
	if err != nil {
		t.Fatal(err)
	}
	items, _ := apps["apps"].([]map[string]any)
	foundCatalog := map[string]bool{}
	for _, item := range items {
		app, _ := item["app"].(map[string]any)
		definition, _ := app["definition"].(map[string]any)
		source, _ := app["source"].(map[string]any)
		id, _ := definition["id"].(string)
		if excluded[id] {
			t.Fatalf("consolidated app %s must not appear in default app catalog", id)
		}
		if _, ok := expectedSources[id]; !ok {
			continue
		}
		foundCatalog[id] = true
		if source["kind"] != "nar" || source["id"] != id {
			t.Fatalf("%s not served from standalone prebuilt NAR: %#v", id, item)
		}
		if definition["system"] != true {
			t.Fatalf("managed system app shell metadata missing for %s: %#v", id, definition)
		}
		if id == "nelvi.settings" && definition["icon"] != "settings" {
			t.Fatalf("settings icon metadata missing: %#v", definition)
		}
	}
	for id := range expectedSources {
		if !foundCatalog[id] {
			t.Fatalf("%s missing from NAR app catalog", id)
		}
	}
}

// Terminal execution requires the declaring app permission, not a particular
// app ID. Any explicitly authorized installed NAPP can embed terminal-view.
func TestTerminalSessionRequiresDeclaredPermission(t *testing.T) {
	dataStore := testStore(t)
	s, err := newTestServer(t, config.Config{BundleDir: t.TempDir(), EventReplayCapacity: 32}, dataStore)
	if err != nil {
		t.Fatal(err)
	}
	base := mustListUsers(t, dataStore)[0]
	admin, ok := mustContextualUserRead(t, dataStore, base.ID, store.DefaultOrganizationID)
	if !ok {
		t.Fatal("default organization context missing")
	}
	request := protocol.Request{ID: "terminal-test", Method: "terminal.session.open", Params: json.RawMessage(`{"cols":80,"rows":24}`), Context: &protocol.ClientContext{AppID: "nelvi.settings", AppInstanceID: "instance-settings", WindowID: "w-settings"}}
	denied := s.authorizeAppContext(context.Background(), request, admin)
	if denied == nil || denied.Error == nil || denied.Error.Code != "APP_PERMISSION_NOT_DECLARED" {
		t.Fatalf("NAPP without declared terminal capability must not start a shell session: %#v", denied)
	}
	request.Context.AppID = "nelvi.terminal"
	request.Context.WindowID = "w-terminal"
	if denied := s.authorizeAppContext(context.Background(), request, admin); denied != nil {
		t.Fatalf("embedded terminal NAPP rejected: %+v", denied.Error)
	}
	// The same declaration must never be sufficient for a public/Compose app.
	request.Context.ComposeGrant = "visitor-scoped"
	if denied := s.authorizeAppContext(context.Background(), request, admin); denied == nil {
		t.Fatal("public Compose context unexpectedly received terminal capability")
	}
}
