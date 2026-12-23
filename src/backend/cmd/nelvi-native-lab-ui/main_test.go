//go:build nelvi_native_lab

package main

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLabUIAuthority(t *testing.T) {
	u := &labUI{host: "127.0.0.1:12345", token: strings.Repeat("a", 64)}
	for _, v := range []struct {
		method, host, path, origin string
		want                       int
	}{{"GET", u.host, "/" + u.token + "/", "", 200}, {"GET", "evil.example", "/" + u.token + "/", "", 404}, {"GET", u.host, "/wrong/", "", 404}, {"POST", u.host, "/" + u.token + "/action/setup", "http://evil.example", 403}, {"POST", u.host, "/" + u.token + "/action/not-allowed", "http://" + u.host, 404}} {
		r := httptest.NewRequest(v.method, "http://"+v.host+v.path, nil)
		r.Header.Set("Origin", v.origin)
		w := httptest.NewRecorder()
		u.ServeHTTP(w, r)
		if w.Code != v.want {
			t.Fatalf("%s %s got %d want %d", v.method, v.path, w.Code, v.want)
		}
	}
}

func TestLabResizeRejectsInvalidRequests(t *testing.T) {
	u := &labUI{host: "127.0.0.1:12345", token: strings.Repeat("a", 64)}
	id := "session-" + strings.Repeat("b", 24)
	path := "/" + u.token + "/action/resize"
	for _, tc := range []struct {
		origin, body string
		want         int
	}{
		{"https://evil.example", `{"session":"` + id + `","width":960,"height":600}`, 403},
		{"http://" + u.host, `{"session":"../../other","width":960,"height":600}`, 400},
		{"http://" + u.host, `{"session":"` + id + `","width":3841,"height":600}`, 400},
		{"http://" + u.host, `{"session":"` + id + `","width":960,"height":239}`, 400},
		{"http://" + u.host, `{"session":"` + id + `","width":960,"height":600,"command":"exec shell"}`, 400},
		{"http://" + u.host, `{"session":"` + id + `","width":960,"height":600} {}`, 400},
	} {
		r := httptest.NewRequest("POST", "http://"+u.host+path, strings.NewReader(tc.body))
		r.Header.Set("Origin", tc.origin)
		w := httptest.NewRecorder()
		u.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatalf("got %d want %d", w.Code, tc.want)
		}
	}
}

func TestGraphicsTestAuthority(t *testing.T) {
	u := &labUI{host: "127.0.0.1:12345", token: strings.Repeat("a", 64)}
	for _, tc := range []struct {
		method, path, origin string
		want                 int
	}{
		{"GET", "graphics-test.js", "", 200},
		{"GET", "ngw-test/prepare", "", 403},
		{"POST", "ngw-test/prepare", "https://evil.example", 403},
		{"GET", "ngw-test/build/frontend/src/app/apps/runtime/ngw/wire.js", "", 404},
		{"GET", "ngw-test/../../VERSION", "", 404},
		{"GET", "ngw-test/build/tools/native-graphics/ngw-browser-test.js", "", 404},
	} {
		r := httptest.NewRequest(tc.method, "http://"+u.host+"/"+u.token+"/"+tc.path, nil)
		r.Header.Set("Origin", tc.origin)
		w := httptest.NewRecorder()
		u.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatalf("%s %s: %d want %d", tc.method, tc.path, w.Code, tc.want)
		}
	}
}

func TestGraphicsTestAssetAllowlist(t *testing.T) {
	root := t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	u := &labUI{host: "127.0.0.1:12345", token: strings.Repeat("a", 64), graphicsRoot: root}
	if err = os.Mkdir(filepath.Join(root, "vectors"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "vectors", "full.bin"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "vectors", "initial.bin"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(filepath.Join(root, "vectors", "full.bin"), filepath.Join(root, "vectors", "damage.bin")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		want int
	}{{"full.bin", 200}, {"initial.bin", 200}, {"damage.bin", 404}, {"unknown.bin", 404}} {
		r := httptest.NewRequest("GET", "http://"+u.host+"/"+u.token+"/ngw-test/vectors/"+tc.name, nil)
		w := httptest.NewRecorder()
		u.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatalf("%s got %d want %d", tc.name, w.Code, tc.want)
		}
		if tc.want == 200 && (w.Body.String() != "fixture" || w.Header().Get("Content-Type") != "application/octet-stream") {
			t.Fatal("wrong bytes or content type")
		}
	}
}

func TestGraphicsRejectsMismatchedSourceVersion(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "VERSION"), []byte("old\n"), 0600); err != nil {
		t.Fatal(err)
	}
	u := &labUI{root: root, host: "127.0.0.1:12345", token: strings.Repeat("a", 64), graphicsRoot: root}
	r := httptest.NewRequest("POST", "http://"+u.host+"/"+u.token+"/ngw-test/prepare", nil)
	r.Header.Set("Origin", "http://"+u.host)
	w := httptest.NewRecorder()
	u.ServeHTTP(w, r)
	if w.Code != 503 || !strings.Contains(w.Body.String(), "version mismatch") {
		t.Fatalf("stale source accepted: %d %s", w.Code, w.Body.String())
	}
}
