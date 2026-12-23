package distribution

import (
	"strings"
	"testing"
)

func TestDistributionSystemImageRequiresImmutablePinnedArtifact(t *testing.T) {
	build := func() Manifest {
		m := validTestSystemSurfaceManifest()
		m.SystemServiceImages = []SystemServiceImage{{ServiceID: "org.example.editor", ServiceArtifactPath: "artifacts/editor.nservice", ServiceSHA256: strings.Repeat("a", 64), Image: "registry.example.org/nelvi/editor@sha256:" + strings.Repeat("b", 64), DataPath: "/var/lib/editor"}}
		return m
	}
	m := build()
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	if got, ok := m.SystemServiceImage("org.example.editor"); !ok || got.DataPath != "/var/lib/editor" {
		t.Fatalf("image not registered: %#v %t", got, ok)
	}
	for _, tc := range []struct {
		name   string
		change func(*Manifest)
	}{
		{"mutable artifact", func(m *Manifest) { m.Artifacts[1].Policy.Removable = true }},
		{"foreign artifact", func(m *Manifest) { m.SystemServiceImages[0].ServiceArtifactPath = "artifacts/foreign.nservice" }},
		{"unpinned artifact", func(m *Manifest) { m.SystemServiceImages[0].ServiceSHA256 = "invalid" }},
		{"tag is mutable", func(m *Manifest) { m.SystemServiceImages[0].Image = "registry.example.org/nelvi/editor:latest" }},
		{"invalid image", func(m *Manifest) {
			m.SystemServiceImages[0].Image = "https://evil/abc@sha256:" + strings.Repeat("b", 64)
		}},
		{"duplicate image", func(m *Manifest) { m.SystemServiceImages = append(m.SystemServiceImages, m.SystemServiceImages[0]) }},
		{"unsafe data path", func(m *Manifest) { m.SystemServiceImages[0].DataPath = "/etc/shadow" }},
		{"traversal", func(m *Manifest) { m.SystemServiceImages[0].DataPath = "/var/lib/../secret" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := build()
			tc.change(&m)
			if err := m.Validate(); err == nil {
				t.Fatalf("unsafe system image accepted: %+v", m.SystemServiceImages)
			}
		})
	}
}
