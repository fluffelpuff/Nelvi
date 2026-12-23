package nar

import (
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"
)

func buildTestRecipe() NativeBuildRecipe {
	return NativeBuildRecipe{BaseContract: NativeRuntimeContractV1, Snapshot: "20261126T000000Z", Packages: []string{"firefox-esr"}, Launcher: []byte("#!/bin/bash\nexec /usr/bin/firefox-esr\n"), Files: map[string][]byte{"user.js": []byte("// profile")}}
}
func TestNativeBuildRecipeSignatureAndIdentity(t *testing.T) {
	recipe := buildTestRecipe()
	res, ref, err := NativeBuildResource(recipe)
	if err != nil {
		t.Fatal(err)
	}
	doc := nativeTestDocument()
	doc.App.Native.Image = ref
	doc.Resources = []Resource{res}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err = Sign(doc, priv, "test"); err != nil {
		t.Fatal(err)
	}
	raw, err := Encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	got, err := decoded.NativeBuildRecipe()
	if err != nil || got.Snapshot != recipe.Snapshot || string(got.Launcher) != string(recipe.Launcher) {
		t.Fatal(got, err)
	}
	// A new content hash cannot be substituted without the signed recipe identity.
	changed := recipe
	changed.Launcher = []byte("#!/bin/bash\nexit 0\n")
	altered, _, _ := NativeBuildResource(changed)
	doc.Signature = nil
	doc.Resources = []Resource{altered}
	if _, err = Encode(doc); err == nil {
		t.Fatal("changed recipe accepted under original build identity")
	}
	doc.Resources = []Resource{res}
	doc.App.Native.ImageID = "sha256:" + strings.Repeat("a", 64)
	if _, err = Encode(doc); err == nil {
		t.Fatal("developer supplied image output ID accepted")
	}
	doc.App.Native.ImageID = ""
	doc.Resources = nil
	if _, err = Encode(doc); err == nil {
		t.Fatal("missing signed recipe accepted")
	}
	doc.App.Native.Image = nativeTestDocument().App.Native.Image
	doc.Resources = []Resource{res}
	if _, err = Encode(doc); err == nil {
		t.Fatal("recipe on registry app accepted")
	}
}
func TestNativeBuildRejectsUnboundedOrInjectedInputs(t *testing.T) {
	for name, change := range map[string]func(*NativeBuildRecipe){
		"base flag":          func(r *NativeBuildRecipe) { r.BaseContract = "latest" },
		"package injection":  func(r *NativeBuildRecipe) { r.Packages = []string{"firefox-esr; id"} },
		"package flag":       func(r *NativeBuildRecipe) { r.Packages = []string{"--allow-unauthenticated"} },
		"package removal":    func(r *NativeBuildRecipe) { r.Packages = []string{"firefox-esr-"} },
		"URL":                func(r *NativeBuildRecipe) { r.Packages = []string{"https://example.org/file.deb"} },
		"snapshot injection": func(r *NativeBuildRecipe) { r.Snapshot = "latest" },
		"file escape":        func(r *NativeBuildRecipe) { r.Files = map[string][]byte{"../Dockerfile": []byte("x")} },
		"launcher too large": func(r *NativeBuildRecipe) { r.Launcher = make([]byte, 129<<10) },
		"duplicate package":  func(r *NativeBuildRecipe) { r.Packages = []string{"firefox-esr", "firefox-esr"} },
	} {
		t.Run(name, func(t *testing.T) {
			r := buildTestRecipe()
			change(&r)
			if _, _, err := NativeBuildResource(r); err == nil {
				t.Fatal("invalid recipe accepted")
			}
		})
	}
}

func TestNativeBuildStableBaseContract(t *testing.T) {
	recipe := buildTestRecipe()
	recipe.BaseContract = NativeRuntimeContractV1
	if _, _, err := NativeBuildResource(recipe); err != nil {
		t.Fatal(err)
	}
	recipe.BaseContract = ""
	if recipe.Validate() == nil {
		t.Fatal("missing runtime contract accepted")
	}
	recipe.BaseContract = "nelvi.native-runtime/v99"
	if recipe.Validate() == nil {
		t.Fatal("unknown runtime contract accepted")
	}
}

func TestNativeBuildRejectsLegacyReleaseJSON(t *testing.T) {
	recipe := buildTestRecipe()
	res, ref, err := NativeBuildResource(recipe)
	if err != nil {
		t.Fatal(err)
	}
	res.Content = append([]byte(`{"baseRelease":"26.11.0.26112631",`), res.Content[1:]...)
	if _, err := decodeNativeBuildResource(res, ref); err == nil {
		t.Fatal("legacy release field accepted")
	}
}
