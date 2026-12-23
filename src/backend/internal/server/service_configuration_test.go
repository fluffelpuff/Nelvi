package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"nelvi/internal/nar"
	secretservice "nelvi/internal/secrets"
	"nelvi/internal/servicecontroller"
	"nelvi/internal/serviceruntime"
	"nelvi/internal/store"
)

type serviceConfigTestController struct {
	status servicecontroller.ServiceStatus
}

func (c *serviceConfigTestController) Deploy(_ context.Context, artifact []byte, deployment servicecontroller.DeploymentContext) (servicecontroller.Deployment, error) {
	doc, err := nar.Decode(artifact)
	if err != nil {
		return servicecontroller.Deployment{}, err
	}
	c.status = servicecontroller.ServiceStatus{
		ID: doc.ID, Version: doc.Version, InstanceID: deployment.InstanceID, Scope: "organization", OrganizationID: deployment.OrganizationID,
		ContainerID: "container-test", ContainerName: "nservice-test", Image: "nelvi-test-service:1", Status: "Up 1 second (healthy)",
		NetworkName: "nservice-test-network", NetworkIsolation: "verified", Health: "healthy",
	}
	return servicecontroller.Deployment{Service: c.status, Image: c.status.Image}, nil
}
func (c *serviceConfigTestController) List(context.Context) ([]servicecontroller.ServiceStatus, error) {
	if c.status.ID == "" {
		return nil, nil
	}
	return []servicecontroller.ServiceStatus{c.status}, nil
}
func (c *serviceConfigTestController) Get(_ context.Context, serviceID, instanceID string) (servicecontroller.ServiceStatus, error) {
	if c.status.ID != serviceID || c.status.InstanceID != instanceID {
		return servicecontroller.ServiceStatus{}, errors.New("service instance not found")
	}
	return c.status, nil
}
func (c *serviceConfigTestController) Action(context.Context, string, string, string) error {
	return nil
}
func (c *serviceConfigTestController) Logs(context.Context, string, string, int) (string, error) {
	return "", nil
}

func installServiceConfigFixture(t *testing.T) (*Server, *store.Store, serviceruntime.Instance) {
	t.Helper()
	srv, db, _ := fileTestServer(t)
	componentStore := srv.narStore
	doc := nar.NewDocument(nar.FormatService, "com.example.mailer", "1.0.0", "Mailer")
	doc.Resources = []nar.Resource{nar.NewResource("service.main", "binary", "application/octet-stream", []byte("test-service"))}
	doc.Service = &nar.ServiceSpec{
		Execution: "container", Runtime: "binary", Entry: "service.main", Scope: "organization", Start: "automatic", Restart: "always",
		Container: &nar.ServiceContainerSpec{
			Protocol: "nelvi.service/1", NetworkPolicy: "core-only",
			Files:       []nar.ServiceContainerFile{{Resource: "service.main", Path: "service", Executable: true}},
			Healthcheck: &nar.ServiceHealthcheck{Kind: "process", IntervalMs: 5000, TimeoutMs: 1000, Retries: 3},
		},
		Configuration: []nar.ServiceConfigField{
			{Key: "smtp.host", Type: "string", Description: "SMTP server", Required: true, MaxLength: 255},
			{Key: "port", Type: "integer", Default: uint64(587)},
			{Key: "encryption", Type: "string", Default: "starttls", Enum: []string{"starttls", "tls"}},
		},
		Secrets: []nar.ServiceSecret{
			{ID: "smtp.password", Description: "SMTP password", Required: true},
			{ID: "smtp.client-certificate", Description: "Optional client certificate", Required: false},
		},
	}
	embedded, err := nar.Embed(doc)
	if err != nil {
		t.Fatal(err)
	}
	bundleDoc := nar.NewDocument(nar.FormatBundle, "com.example.mailer.bundle", "1.0.0", "Mailer Bundle")
	bundleDoc.Bundle = &nar.BundleSpec{Components: []nar.EmbeddedComponent{embedded}}
	raw, err := nar.Encode(bundleDoc)
	if err != nil {
		t.Fatal(err)
	}
	installation, err := componentStore.Install("mailer.nbundle", raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.AssignOrganizationBundle(context.Background(), store.DefaultOrganizationID, installation.ID, installation.BundleID, true); err != nil {
		t.Fatal(err)
	}
	protector, err := secretservice.NewAESGCMProtector(bytes.Repeat([]byte{0x37}, 32))
	if err != nil {
		t.Fatal(err)
	}
	srv.secrets = secretservice.NewService(db, protector, 64*1024, 1000)
	srv.cfg.SecretsAuditRetention = 1000
	srv.services = serviceruntime.New(serviceruntime.Config{Controller: &serviceConfigTestController{}}, componentStore, db, nil, srv.serviceHostCall)
	instance, err := srv.services.Start(context.Background(), doc.ID, store.DefaultOrganizationID, "")
	if err != nil {
		t.Fatal(err)
	}
	if instance.State != serviceruntime.StateRunning {
		t.Fatalf("test service did not reach running state: %#v", instance)
	}
	return srv, db, instance
}

func TestContainerServiceHostCallConfigurationAndBoundSecrets(t *testing.T) {
	srv, db, instance := installServiceConfigFixture(t)
	if _, err := db.SetSetting(context.Background(), store.SettingScopeOrganization, instance.OrganizationID, serviceConfigNamespace(instance), serviceConfigSettingKey, map[string]any{
		"smtp.host": "smtp.example.test", "port": int64(465),
	}); err != nil {
		t.Fatal(err)
	}
	created, err := srv.secrets.Create(context.Background(), secretservice.CreateInput{
		Name: "SMTP password", Scope: store.SecretScopeOrganization, Value: "correct-horse-battery-staple",
	}, store.SecretAuditContext{OrganizationID: instance.OrganizationID, UserID: "admin-user"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.SetSetting(context.Background(), store.SettingScopeOrganization, instance.OrganizationID, serviceSecretNamespace(instance), serviceSecretBindingsSetting, map[string]any{"smtp.password": created.ID}); err != nil {
		t.Fatal(err)
	}

	configResult, err := srv.serviceHostCall(context.Background(), instance, "config.get", nil)
	if err != nil {
		t.Fatal(err)
	}
	configEnvelope := configResult.(map[string]any)
	values := configEnvelope["values"].(map[string]any)
	if values["smtp.host"] != "smtp.example.test" || values["port"] != int64(465) || values["encryption"] != "starttls" {
		t.Fatalf("unexpected service config: %#v", values)
	}

	secretResult, err := srv.serviceHostCall(context.Background(), instance, "secrets.resolve", map[string]any{"alias": "smtp.password"})
	if err != nil {
		t.Fatal(err)
	}
	secretValue := secretResult.(map[string]any)["value"]
	if secretValue != "correct-horse-battery-staple" {
		t.Fatalf("resolved secret = %#v", secretValue)
	}
	audit := mustS1eListSecretAudit(t, db, 10)
	if len(audit) == 0 || audit[0].Action != "resolve" || audit[0].ConsumerKind != "service" || audit[0].ConsumerID != instance.ServiceID || audit[0].Purpose != "secrets.resolve:smtp.password" {
		t.Fatalf("service secret resolution was not audited correctly: %#v", audit)
	}

	// Secret references are stored in a separate Core-owned namespace and are
	// never visible through the ordinary service data API.
	_, owner, namespace := serviceDataIdentity(instance)
	dataResult, err := srv.serviceHostCall(context.Background(), instance, "data.get", map[string]any{"key": serviceSecretBindingsSetting})
	if err != nil {
		t.Fatal(err)
	}
	if dataResult.(map[string]any)["found"] != false {
		t.Fatalf("service data API exposed its secret-binding namespace (scope owner=%s namespace=%s): %#v", owner, namespace, dataResult)
	}
}

func TestContainerServiceCannotResolveUndeclaredOrCrossOrganizationSecret(t *testing.T) {
	srv, db, instance := installServiceConfigFixture(t)
	created, err := srv.secrets.Create(context.Background(), secretservice.CreateInput{
		Name: "Foreign SMTP password", Scope: store.SecretScopeOrganization, Value: "foreign-secret-value",
	}, store.SecretAuditContext{OrganizationID: "org-other"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.SetSetting(context.Background(), store.SettingScopeOrganization, instance.OrganizationID, serviceSecretNamespace(instance), serviceSecretBindingsSetting, map[string]any{"smtp.password": created.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.serviceHostCall(context.Background(), instance, "secrets.resolve", map[string]any{"alias": "smtp.password"}); err == nil {
		t.Fatal("cross-organization secret binding was resolved")
	}
	if _, err := srv.serviceHostCall(context.Background(), instance, "secrets.resolve", map[string]any{"alias": "notDeclared"}); err == nil {
		t.Fatal("undeclared secret alias was resolved")
	}
}

func TestServiceConfigurationWriteUsesManifestSchema(t *testing.T) {
	srv, db, instance := installServiceConfigFixture(t)
	resolved, err := srv.narStore.ServiceComponent(instance.ServiceID, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.saveServiceConfig(context.Background(), instance, *resolved.Document.Service, map[string]any{"smtp.host": "smtp.example.test", "port": float64(465)}); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.saveServiceConfig(context.Background(), instance, *resolved.Document.Service, map[string]any{"smtp.host": "smtp.example.test", "unknown": true}); err == nil {
		t.Fatal("unknown service configuration key was accepted")
	}
	if _, err := srv.saveServiceConfig(context.Background(), instance, *resolved.Document.Service, map[string]any{"smtp.host": "smtp.example.test", "port": float64(465.5)}); err == nil {
		t.Fatal("fractional integer configuration value was accepted")
	}
	stored, ok := mustS1fSetting(t, db, store.SettingScopeOrganization, instance.OrganizationID, serviceConfigNamespace(instance), serviceConfigSettingKey)
	if !ok || stored.Value.(map[string]any)["port"] != int64(465) {
		t.Fatalf("valid service configuration was not persisted: %#v", stored)
	}
}

func TestServiceSecretBindingsViewReturnsMetadataOnly(t *testing.T) {
	srv, _, instance := installServiceConfigFixture(t)
	created, err := srv.secrets.Create(context.Background(), secretservice.CreateInput{Name: "SMTP password", Scope: store.SecretScopeOrganization, Value: "never-return-this"}, store.SecretAuditContext{OrganizationID: instance.OrganizationID})
	if err != nil {
		t.Fatal(err)
	}
	bindings, readErr := serviceSecretBindingsView(s1dTestContext(), *srv.mustServiceSpec(t, instance), map[string]string{"smtp.password": created.ID}, srv.store, instance.OrganizationID)
	if readErr != nil {
		t.Fatal(readErr)
	}
	passwordBinding := ServiceSecretBindingView{}
	for _, item := range bindings {
		if item.ID == "smtp.password" {
			passwordBinding = item
		}
	}
	if len(bindings) != 2 || !passwordBinding.Bound {
		t.Fatalf("unexpected bindings view: %#v", bindings)
	}
	encoded, err := json.Marshal(bindings)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(encoded, []byte("never-return-this")) {
		t.Fatal("secret value leaked through the binding metadata view")
	}
}

func (s *Server) mustServiceSpec(t *testing.T, instance serviceruntime.Instance) *nar.ServiceSpec {
	t.Helper()
	resolved, err := s.narStore.ServiceComponent(instance.ServiceID, true)
	if err != nil {
		t.Fatal(err)
	}
	return resolved.Document.Service
}

func TestGenericSettingsCannotReadOrWriteServiceOwnedConfigurationNamespaces(t *testing.T) {
	srv, db, admin := fileTestServer(t)
	for _, namespace := range []string{serviceConfigNamespacePrefix + "com.example.mailer", serviceSecretNamespacePrefix + "com.example.mailer"} {
		for _, method := range []string{"settings.get", "settings.update"} {
			response := dispatchAuthenticatedIdentityTest(t, srv, db, admin, method, map[string]any{
				"scope": "organization", "ownerId": store.DefaultOrganizationID,
				"namespace": namespace, "key": "values", "value": map[string]any{"smtp.host": "attacker.example"},
			})
			if response.OK || response.Error == nil || response.Error.Code != "RESERVED_SETTING" {
				t.Fatalf("generic settings method %s was not blocked for service namespace %s: %#v", method, namespace, response)
			}
		}
	}
}

func TestServiceConfigurationAndSecretMethodsAreRegistered(t *testing.T) {
	expected := map[string]struct {
		readOnly    bool
		permissions []string
	}{
		"nar.services.config.get":       {true, []string{"nelvi.organizations.read"}},
		"nar.services.config.set":       {false, []string{"nelvi.organizations.manage"}},
		"nar.services.secrets.bindings": {true, []string{"nelvi.organizations.read", "nelvi.secrets.read"}},
		"nar.services.secrets.bind":     {false, []string{"nelvi.organizations.manage", "nelvi.secrets.manage"}},
	}
	for name, want := range expected {
		got, ok := coreMethods[name]
		if !ok || got.ReadOnly != want.readOnly || !got.AppCallable || len(got.Permissions) != len(want.permissions) {
			t.Fatalf("method %s registration mismatch: got=%+v found=%v", name, got, ok)
		}
		for i, permission := range want.permissions {
			if got.Permissions[i] != permission {
				t.Fatalf("method %s permissions=%v want=%v", name, got.Permissions, want.permissions)
			}
		}
	}
}

func TestServiceConfigurationSchemaChangesAreRepairable(t *testing.T) {
	srv, db, instance := installServiceConfigFixture(t)
	if _, err := db.SetSetting(context.Background(), store.SettingScopeOrganization, instance.OrganizationID, serviceConfigNamespace(instance), serviceConfigSettingKey, map[string]any{
		"smtp.host": "smtp.example.test", "smtp.port": "not-an-integer", "legacy.option": true,
	}); err != nil {
		t.Fatal(err)
	}
	resolved, err := srv.narStore.ServiceComponent(instance.ServiceID, true)
	if err != nil {
		t.Fatal(err)
	}
	values, missing, invalid, err := srv.serviceConfigValues(context.Background(), instance, *resolved.Document.Service, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(missing) != 0 || len(invalid) != 2 || invalid[0] != "legacy.option" || invalid[1] != "smtp.port" {
		t.Fatalf("schema drift was not surfaced to the administrator: values=%#v missing=%v invalid=%v", values, missing, invalid)
	}
	if values["port"] != int64(587) {
		t.Fatalf("invalid stored value did not fall back to the declared default: %#v", values)
	}
	if _, _, _, err := srv.serviceConfigValues(context.Background(), instance, *resolved.Document.Service, false); err == nil {
		t.Fatal("service received a configuration containing obsolete/invalid values")
	}
}

func TestServiceSecretResolveSupportsBinaryBase64WithoutUTF8Corruption(t *testing.T) {
	srv, db, instance := installServiceConfigFixture(t)
	binaryValue := string([]byte{0x00, 0xff, 0x01})
	created, err := srv.secrets.Create(context.Background(), secretservice.CreateInput{Name: "Binary certificate material", Scope: store.SecretScopeOrganization, Value: binaryValue}, store.SecretAuditContext{OrganizationID: instance.OrganizationID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.SetSetting(context.Background(), store.SettingScopeOrganization, instance.OrganizationID, serviceSecretNamespace(instance), serviceSecretBindingsSetting, map[string]any{"smtp.password": created.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.serviceHostCall(context.Background(), instance, "secrets.resolve", map[string]any{"alias": "smtp.password"}); err == nil {
		t.Fatal("binary secret was silently converted to invalid UTF-8")
	}
	resolved, err := srv.serviceHostCall(context.Background(), instance, "secrets.resolve", map[string]any{"alias": "smtp.password", "encoding": "base64"})
	if err != nil {
		t.Fatal(err)
	}
	result := resolved.(map[string]any)
	if result["encoding"] != "base64" || result["value"] != base64.StdEncoding.EncodeToString([]byte(binaryValue)) {
		t.Fatalf("binary secret was not returned losslessly: %#v", result)
	}
	if _, err := srv.serviceHostCall(context.Background(), instance, "secrets.resolve", map[string]any{"alias": "smtp.password", "encoding": "hex"}); err == nil {
		t.Fatal("unsupported secret encoding was accepted")
	}
	if _, err := srv.serviceHostCall(context.Background(), instance, "secrets.resolve", map[string]any{"alias": "smtp.password", "encoding": true}); err == nil {
		t.Fatal("non-string secret encoding was accepted")
	}
}

func TestServiceConfigurationAndSecretBindingAdminRPC(t *testing.T) {
	srv, db, instance := installServiceConfigFixture(t)
	admin := mustListUsers(t, db)[0]
	configGet := dispatchAuthenticatedIdentityTest(t, srv, db, admin, "nar.services.config.get", map[string]any{"id": instance.ID})
	if !configGet.OK {
		t.Fatalf("config.get failed: %+v", configGet.Error)
	}
	initial := configGet.Result.(ServiceConfigView)
	if len(initial.MissingRequired) != 1 || initial.MissingRequired[0] != "smtp.host" {
		t.Fatalf("required configuration was not reported: %#v", initial)
	}
	configSet := dispatchAuthenticatedIdentityTest(t, srv, db, admin, "nar.services.config.set", map[string]any{
		"id": instance.ID, "values": map[string]any{"smtp.host": "smtp.example.test", "port": float64(465)},
	})
	if !configSet.OK {
		t.Fatalf("config.set failed: %+v", configSet.Error)
	}
	configGet = dispatchAuthenticatedIdentityTest(t, srv, db, admin, "nar.services.config.get", map[string]any{"id": instance.ID})
	if !configGet.OK {
		t.Fatalf("config.get after update failed: %+v", configGet.Error)
	}
	updatedValues := configGet.Result.(ServiceConfigView).Values
	if updatedValues["smtp.host"] != "smtp.example.test" || updatedValues["port"] != int64(465) {
		t.Fatalf("configuration was not returned after update: %#v", updatedValues)
	}

	created, err := srv.secrets.Create(context.Background(), secretservice.CreateInput{Name: "SMTP password", Scope: store.SecretScopeOrganization, Value: "rpc-only-secret-value"}, store.SecretAuditContext{OrganizationID: instance.OrganizationID, UserID: admin.ID})
	if err != nil {
		t.Fatal(err)
	}
	before := dispatchAuthenticatedIdentityTest(t, srv, db, admin, "nar.services.secrets.bindings", map[string]any{"id": instance.ID})
	if !before.OK {
		t.Fatalf("secret bindings read failed: %+v", before.Error)
	}
	if missing := before.Result.(ServiceSecretBindingsView).MissingRequired; len(missing) != 1 || missing[0] != "smtp.password" {
		t.Fatalf("required secret alias was not reported before binding: %#v", before.Result)
	}
	bind := dispatchAuthenticatedIdentityTest(t, srv, db, admin, "nar.services.secrets.bind", map[string]any{"id": instance.ID, "alias": "smtp.password", "secretId": created.ID})
	if !bind.OK {
		t.Fatalf("secret binding failed: %+v", bind.Error)
	}
	bindings := bind.Result.(ServiceSecretBindingsView).Bindings
	passwordBinding := ServiceSecretBindingView{}
	for _, item := range bindings {
		if item.ID == "smtp.password" {
			passwordBinding = item
		}
	}
	if len(bindings) != 2 || !passwordBinding.Bound {
		t.Fatalf("secret binding status was not returned: %#v", bind.Result)
	}
	if passwordBinding.Secret == nil {
		t.Fatal("bound secret metadata missing")
	}
	if missing := bind.Result.(ServiceSecretBindingsView).MissingRequired; len(missing) != 0 {
		t.Fatalf("required secret alias still reported missing after binding: %#v", missing)
	}
	encoded, err := json.Marshal(bind.Result)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(encoded, []byte("rpc-only-secret-value")) {
		t.Fatal("secret binding RPC returned the secret plaintext")
	}
	resolved, err := srv.serviceHostCall(context.Background(), instance, "secrets.resolve", map[string]any{"alias": "smtp.password"})
	if err != nil || resolved.(map[string]any)["value"] != "rpc-only-secret-value" {
		t.Fatalf("bound secret was not available to its service: result=%#v err=%v", resolved, err)
	}

	unbind := dispatchAuthenticatedIdentityTest(t, srv, db, admin, "nar.services.secrets.bind", map[string]any{"id": instance.ID, "alias": "smtp.password", "secretId": ""})
	if !unbind.OK {
		t.Fatalf("secret unbind failed: %+v", unbind.Error)
	}
	if _, err := srv.serviceHostCall(context.Background(), instance, "secrets.resolve", map[string]any{"alias": "smtp.password"}); err == nil {
		t.Fatal("service resolved a secret after its binding was removed")
	}
}

func TestConcurrentServiceSecretBindingsDoNotOverwriteEachOther(t *testing.T) {
	srv, db, instance := installServiceConfigFixture(t)
	admin := mustListUsers(t, db)[0]
	password, err := srv.secrets.Create(context.Background(), secretservice.CreateInput{Name: "SMTP password concurrent", Scope: store.SecretScopeOrganization, Value: "password-value"}, store.SecretAuditContext{OrganizationID: instance.OrganizationID, UserID: admin.ID})
	if err != nil {
		t.Fatal(err)
	}
	certificate, err := srv.secrets.Create(context.Background(), secretservice.CreateInput{Name: "SMTP client certificate concurrent", Scope: store.SecretScopeOrganization, Value: "certificate-value"}, store.SecretAuditContext{OrganizationID: instance.OrganizationID, UserID: admin.ID})
	if err != nil {
		t.Fatal(err)
	}
	requests := []struct{ alias, secretID string }{
		{"smtp.password", password.ID},
		{"smtp.client-certificate", certificate.ID},
	}
	var wg sync.WaitGroup
	results := make(chan error, len(requests))
	for _, item := range requests {
		item := item
		wg.Add(1)
		go func() {
			defer wg.Done()
			response := dispatchAuthenticatedIdentityTest(t, srv, db, admin, "nar.services.secrets.bind", map[string]any{"id": instance.ID, "alias": item.alias, "secretId": item.secretID})
			if !response.OK {
				results <- errors.New("secret binding RPC failed: " + response.Error.Message)
				return
			}
			results <- nil
		}()
	}
	wg.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Fatal(err)
		}
	}
	response := dispatchAuthenticatedIdentityTest(t, srv, db, admin, "nar.services.secrets.bindings", map[string]any{"id": instance.ID})
	if !response.OK {
		t.Fatalf("secret bindings read failed: %+v", response.Error)
	}
	bindings := objectList(resultObject(t, response.Result)["bindings"])
	bound := map[string]bool{}
	for _, item := range bindings {
		bound[item["id"].(string)] = item["bound"].(bool)
	}
	if !bound["smtp.password"] || !bound["smtp.client-certificate"] {
		t.Fatalf("concurrent bindings overwrote each other: %#v", bindings)
	}
}

func TestServiceSecretBindingAdminRPCRejectsForeignOrganizationSecret(t *testing.T) {
	srv, db, instance := installServiceConfigFixture(t)
	admin := mustListUsers(t, db)[0]
	foreign, err := srv.secrets.Create(context.Background(), secretservice.CreateInput{Name: "Foreign secret", Scope: store.SecretScopeOrganization, Value: "foreign"}, store.SecretAuditContext{OrganizationID: "org-foreign"})
	if err != nil {
		t.Fatal(err)
	}
	response := dispatchAuthenticatedIdentityTest(t, srv, db, admin, "nar.services.secrets.bind", map[string]any{"id": instance.ID, "alias": "smtp.password", "secretId": foreign.ID})
	if response.OK || response.Error == nil || response.Error.Code != "SECRET_NOT_FOUND" {
		t.Fatalf("cross-organization secret binding was not denied: %#v", response)
	}
}

func TestServiceConfigurationAndSecretBindingRequireOrganizationAdministration(t *testing.T) {
	srv, db, instance := installServiceConfigFixture(t)
	member, err := db.CreateUserInOrganization(context.Background(), "service-config-member", "Service Config Member", "user", "MemberPass123!", nil, instance.OrganizationID, "member", nil)
	if err != nil {
		t.Fatal(err)
	}
	configResponse := dispatchAuthenticatedIdentityTest(t, srv, db, member, "nar.services.config.set", map[string]any{
		"id": instance.ID, "values": map[string]any{"smtp.host": "member.example.test"},
	})
	if configResponse.OK || configResponse.Error == nil || configResponse.Error.Code != "PERMISSION_DENIED" {
		t.Fatalf("organization member could change service config: %#v", configResponse)
	}
	secretResponse := dispatchAuthenticatedIdentityTest(t, srv, db, member, "nar.services.secrets.bind", map[string]any{
		"id": instance.ID, "alias": "smtp.password", "secretId": "sec-not-owned",
	})
	if secretResponse.OK || secretResponse.Error == nil || secretResponse.Error.Code != "PERMISSION_DENIED" {
		t.Fatalf("organization member could change service secret bindings: %#v", secretResponse)
	}
}
