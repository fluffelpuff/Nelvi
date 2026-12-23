package nar

import "testing"

func systemImageTestService() *Document {
	doc := NewDocument(FormatService, "org.example.sys.image", "1.0.0", "Image")
	// A minimal signed descriptor still has an entry resource; executable files
	// and image references may not be supplied by this untrusted NAR.
	doc.Resources = []Resource{NewResource("service.descriptor", "text", "text/plain", []byte("nelvi system image descriptor"))}
	doc.Service = &ServiceSpec{Execution: "container", Runtime: "system-image", Entry: "service.descriptor", Scope: "organization", Start: "automatic", Restart: "always", Container: &ServiceContainerSpec{Protocol: "nelvi.service/1", NetworkPolicy: "core-only", APIPort: 8100, Healthcheck: &ServiceHealthcheck{Kind: "image", IntervalMs: 5000, TimeoutMs: 1000, Retries: 3}}}
	return doc
}
func TestSystemImageNARCannotSpecifyExecutableOrImageReference(t *testing.T) {
	doc := systemImageTestService()
	raw, err := Encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := Decode(raw)
	if err != nil || parsed.Service.Runtime != "system-image" {
		t.Fatalf("decode: %v, %#v", err, parsed.Service)
	}
	rawAgain, err := Encode(parsed)
	if err != nil || string(rawAgain) != string(raw) {
		t.Fatal("system-image NAR is not canonically stable")
	}
	doc.Service.Container.Files = []ServiceContainerFile{{Resource: "service.descriptor", Path: "descriptor"}}
	if _, err := Encode(doc); err == nil {
		t.Fatal("system image NAR may not bundle a file into prebuilt image")
	}
	doc.Service.Container.Files = nil
	doc.Service.Container.Args = []string{"/bin/sh"}
	if _, err := Encode(doc); err == nil {
		t.Fatal("system image NAR may not override image command")
	}
	doc.Service.Container.Args = nil
	doc.Service.Container.Healthcheck.Kind = "process"
	if _, err := Encode(doc); err == nil {
		t.Fatal("system image NAR must demand an image-embedded healthcheck")
	}
}
