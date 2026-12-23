package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGeneratePinnedDeterministic(t *testing.T) {
	fixture := []byte(`<protocol name="fixture"><interface name="wl_display" version="1"><request name="sync"><arg name="callback" type="new_id" interface="fixture_callback"/></request><event name="delete_id"><arg name="id" type="uint"/></event></interface><interface name="fixture_callback" version="2"><request name="destroy" since="2" type="destructor"/><event name="done"><arg name="time" type="uint"/></event></interface></protocol>`)
	p := filepath.Join(t.TempDir(), "fixture.xml")
	if e := os.WriteFile(p, fixture, 0600); e != nil {
		t.Fatal(e)
	}
	input := fmt.Sprintf("%x:%s", sha256.Sum256(fixture), p)
	a, e := generate([]string{input})
	if e != nil {
		t.Fatal(e)
	}
	b, e := generate([]string{input})
	if e != nil || !bytes.Equal(a, b) {
		t.Fatal("nondeterministic", e)
	}
	if _, e = parser.ParseFile(token.NewFileSet(), "generated.go", a, parser.AllErrors); e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(string(a), `Name: "destroy", Since: 2, Destructor: true`) {
		t.Fatal(string(a))
	}
	if _, e = generate([]string{strings.Repeat("0", 64) + ":" + p}); e == nil {
		t.Fatal("accepted wrong hash")
	}
	if _, e = generate([]string{input, input}); e == nil {
		t.Fatal("accepted duplicate interfaces")
	}
}
