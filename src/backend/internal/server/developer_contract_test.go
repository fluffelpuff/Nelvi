package server

import (
	"nelvi/internal/buildinfo"
	"testing"
)

func TestDeveloperConsoleBuildContract(t *testing.T) {
	for _, name := range []string{"developer.access", "developer.logs.stream"} {
		def, ok := coreMethod(name)
		if ok != (buildinfo.BuildMode == "DEV") {
			t.Fatalf("%s: unexpected registration in %s", name, buildinfo.BuildMode)
		}
		if ok && (def.AppCallable || def.ConsumerAllowed || !def.ReadOnly || len(def.Permissions) != 1 || def.Permissions[0] != "nelvi.system.read") {
			t.Fatalf("%s: invalid private method contract: %+v", name, def)
		}
	}
	for _, def := range describeCoreMethods(true) {
		if def.Name == "developer.access" || def.Name == "developer.logs.stream" {
			t.Fatalf("developer method published to apps: %s", def.Name)
		}
	}
	for _, name := range []string{"system.tests.catalog", "system.performance.snapshot"} {
		if _, ok := coreMethod(name); !ok {
			t.Fatalf("administrative diagnostics missing: %s", name)
		}
	}
}
