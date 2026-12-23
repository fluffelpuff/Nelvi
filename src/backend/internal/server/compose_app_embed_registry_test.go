package server

import "testing"

func TestComposeV1AppChooserCatalogCoreRegistry(t *testing.T) {
	def, ok := coreMethods["apps.catalog"]
	if !ok || !def.AppCallable || !def.ReadOnly || len(def.Permissions) != 0 {
		t.Fatalf("apps.catalog must be a user-filtered app-callable read method, got %+v registered=%v", def, ok)
	}
}
