package distribution

import (
	"strings"
	"testing"
)

func validTestSystemSurfaceManifest() Manifest {
	return Manifest{Schema: SchemaV1, ID: "nelvi.test", Name: "Test", Version: "1.0.0", Branding: Branding{ProductName: "Test", Logo: "branding/logo.png", Icon: "branding/icon.png", AccentColor: "#112233"}, Defaults: Defaults{Theme: "system", BackgroundColor: "#ffffff"}, Artifacts: []Artifact{{Path: "artifacts/editor.napp", Policy: testPolicy()}, {Path: "artifacts/editor.nservice", Policy: testPolicy()}}, SystemUISurfaces: []SystemUISurface{{SurfaceID: "editor", ServiceID: "org.example.editor", ServiceArtifactPath: "artifacts/editor.nservice", ServiceSHA256: strings.Repeat("a", 64), AppID: "org.example.editor-ui", AppArtifactPath: "artifacts/editor.napp", AppSHA256: strings.Repeat("b", 64), Route: "/ui/", Permission: "nelvi.files.use"}}}
}

func TestSystemUISurfacePinsAndImmutableArtifactPolicy(t *testing.T) {
	valid := validTestSystemSurfaceManifest()
	if err := valid.Validate(); err != nil {
		t.Fatalf("legitimate declaration rejected: %v", err)
	}
	if surface, ok := valid.SystemUISurface("org.example.editor", "editor"); !ok || surface.AppID != "org.example.editor-ui" {
		t.Fatalf("bad surface lookup: %#v %v", surface, ok)
	}
	for _, tc := range []struct {
		name   string
		change func(*Manifest)
	}{
		{"unknown service artifact", func(m *Manifest) { m.SystemUISurfaces[0].ServiceArtifactPath = "artifacts/evil.nservice" }},
		{"mutable service artifact", func(m *Manifest) { m.Artifacts[1].Policy.Disableable = true }},
		{"unsigned-digest spelling", func(m *Manifest) { m.SystemUISurfaces[0].ServiceSHA256 = strings.Repeat("Z", 64) }},
		{"path traversal", func(m *Manifest) { m.SystemUISurfaces[0].AppArtifactPath = "../evil.napp" }},
		{"empty permission", func(m *Manifest) { m.SystemUISurfaces[0].Permission = "" }},
		{"absolute upstream", func(m *Manifest) { m.SystemUISurfaces[0].Route = "https://evil.example/" }},
		{"authority route", func(m *Manifest) { m.SystemUISurfaces[0].Route = "//evil.example/" }},
		{"encoded traversal", func(m *Manifest) { m.SystemUISurfaces[0].Route = "/%2e%2e/admin" }},
		{"relative traversal", func(m *Manifest) { m.SystemUISurfaces[0].Route = "/../admin" }},
		{"query injection", func(m *Manifest) { m.SystemUISurfaces[0].Route = "/ui?target=evil" }},
		{"duplicate surface", func(m *Manifest) { m.SystemUISurfaces = append(m.SystemUISurfaces, m.SystemUISurfaces[0]) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := validTestSystemSurfaceManifest()
			tc.change(&m)
			if err := m.Validate(); err == nil {
				t.Fatalf("unsafe surface passed manifest validation: %+v", m.SystemUISurfaces)
			}
		})
	}
}
