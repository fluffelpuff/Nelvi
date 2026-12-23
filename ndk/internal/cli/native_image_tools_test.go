package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestNativeImageBuildPublish(t *testing.T) {
	tag := "registry.example:5000/native/browser:dev"
	digest := "sha256:" + strings.Repeat("a", 64)
	ref := "registry.example:5000/native/browser@" + digest
	id := "sha256:" + strings.Repeat("b", 64)
	local := func(repo string, user string) []byte {
		raw, _ := json.Marshal([]any{map[string]any{"Id": id, "RepoDigests": []string{repo}, "Os": "linux", "Architecture": "amd64", "Config": map[string]any{"Labels": map[string]string{"org.nelvi.component": "native-runtime-base"}, "User": user, "Entrypoint": []string{"/usr/local/bin/nelvi-native-start"}}}})
		return raw
	}
	var calls []string
	run := func(args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		switch args[0] {
		case "build":
			return nil, nil
		case "image":
			if args[1] == "push" {
				return []byte("dev: digest: " + digest + " size: 1234\n"), nil
			}
			if args[2] == ref {
				return local(ref, "65532:65532"), nil
			}
			return local("", "65532:65532"), nil
		}
		t.Fatal(args)
		return nil, nil
	}
	var out bytes.Buffer
	if err := nativeImageCommand([]string{"build", tag, "linux/amd64", "."}, &out, run); err != nil || !strings.Contains(out.String(), id) {
		t.Fatal(err, out.String())
	}
	if calls[0] != "build --platform linux/amd64 --tag "+tag+" -- ." {
		t.Fatal(calls)
	}
	out.Reset()
	if err := nativeImageCommand([]string{"publish", tag}, &out, run); err != nil || !strings.Contains(out.String(), ref) {
		t.Fatal(err, out.String())
	}
	if !strings.Contains(strings.Join(calls, "\n"), "image inspect "+ref) {
		t.Fatal(calls)
	}
	if err := nativeImageCommand([]string{"build", tag, "linux/arm64", "."}, &out, run); err == nil {
		t.Fatal("wrong platform accepted")
	}
	for _, bad := range []string{"-x", "registry.example/native/browser", "registry.example/native/browser@" + digest, "https://registry.example/native/browser:tag"} {
		if _, err := nativeTaggedRepository(bad); err == nil {
			t.Fatal("invalid tag accepted", bad)
		}
	}
	if err := nativeImageCommand([]string{"publish", tag}, &out, func(args ...string) ([]byte, error) {
		if args[1] == "push" {
			t.Fatal("invalid runtime pushed")
		}
		return local("", "root"), nil
	}); err == nil {
		t.Fatal("invalid config accepted")
	}
}
