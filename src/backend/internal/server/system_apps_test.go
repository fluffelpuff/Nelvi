package server

import (
	"strings"

	"nelvi/internal/protocol"
	"nelvi/internal/systemapps"
	"testing"
)

func TestSystemAppDefinitionsHaveShellIconsAndNexaPrograms(t *testing.T) {
	for _, definition := range systemapps.All() {
		if strings.TrimSpace(definition.Icon) == "" {
			t.Fatalf("system app %s has no shell icon", definition.ID)
		}
		if !strings.HasSuffix(definition.Entry, ".nxsh") {
			t.Fatalf("system app %s has no Nexa entry: %s", definition.ID, definition.Entry)
		}
	}
}

func TestCoreMethodsRespectProtocolMethodGrammar(t *testing.T) {
	for name := range coreMethods {
		if !protocol.ValidateMethod(name) {
			t.Fatalf("core method %q violates Nelvi Protocol method grammar", name)
		}
	}
}
