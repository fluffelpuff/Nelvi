package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeNexaGitHub serves /releases/latest and SHA256SUMS for one release.
func fakeNexaGitHub(t *testing.T, tag string, sums string, digest func(string) string, assets []string) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/owner/Nexa/releases":
			list := []map[string]string{}
			for _, name := range assets {
				list = append(list, map[string]string{"name": name, "digest": digest(name)})
			}
			// An older release and a newer draft must both be passed over.
			json.NewEncoder(w).Encode([]map[string]any{
				{"tag_name": "v0.9.0", "draft": false, "prerelease": false, "published_at": "2026-01-01T00:00:00Z", "assets": list},
				{"tag_name": tag, "draft": false, "prerelease": true, "published_at": "2026-06-01T00:00:00Z", "assets": list},
				{"tag_name": "v9.0.0", "draft": true, "published_at": "2026-12-01T00:00:00Z", "assets": list},
			})
		case "/owner/Nexa/releases/download/" + tag + "/SHA256SUMS":
			w.Write([]byte(sums))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	api, download := nexaAPIBase, nexaDownloadBase
	nexaAPIBase, nexaDownloadBase = server.URL, server.URL
	t.Cleanup(func() { nexaAPIBase, nexaDownloadBase = api, download })
}

func nexaSums(version string) (string, []string) {
	r := nexaRelease{Version: version}
	names := r.fileNames()
	lines := []string{}
	for i, name := range names {
		lines = append(lines, strings.Repeat(string("abcd"[i]), 64)+"  "+name)
	}
	return strings.Join(lines, "\n") + "\n", append(names, "SHA256SUMS")
}

func TestLatestNexaReleaseTakesChecksumsFromSHA256SUMS(t *testing.T) {
	sums, assets := nexaSums("1.2.0")
	sum := sha256.Sum256([]byte(sums))
	fakeNexaGitHub(t, "v1.2.0", sums, func(name string) string {
		if name == "SHA256SUMS" {
			return "sha256:" + hex.EncodeToString(sum[:])
		}
		return ""
	}, assets)
	next, err := latestNexaRelease(context.Background(), "owner/Nexa")
	if err != nil {
		t.Fatal(err)
	}
	if next.Tag != "v1.2.0" || next.Version != "1.2.0" || len(next.Files) != 4 {
		t.Fatalf("unexpected release %+v", next)
	}
	if next.Files[2].Name != "nexa-web-1.2.0.tgz" || next.Files[2].SHA256 != strings.Repeat("c", 64) {
		t.Fatalf("checksum not taken from SHA256SUMS: %+v", next.Files[2])
	}
}

func TestLatestNexaReleaseLabelledTag(t *testing.T) {
	none := func(string) string { return "" }
	for _, c := range []struct{ tag, files, want string }{
		// Nexa's beta: the tag carries the label, the files keep the version.
		{"v1.0.0-beta.2", "1.0.0", "1.0.0"},
		// A release candidate that names its files with the full version.
		{"v1.0.0-rc.1", "1.0.0-rc.1", "1.0.0-rc.1"},
	} {
		sums, assets := nexaSums(c.files)
		fakeNexaGitHub(t, c.tag, sums, none, assets)
		next, err := latestNexaRelease(context.Background(), "owner/Nexa")
		if err != nil {
			t.Fatalf("%s: %v", c.tag, err)
		}
		if next.Tag != c.tag || next.Version != c.want || next.Files[0].Name != "nexa-"+c.want+"-x86_64-unknown-linux-gnu.tar.gz" {
			t.Fatalf("%s: unexpected release %+v", c.tag, next)
		}
		if got := next.downloadURL(next.Files[2].Name); got != "https://github.com/owner/Nexa/releases/download/"+c.tag+"/nexa-web-"+c.want+".tgz" {
			t.Fatalf("%s: download URL %s", c.tag, got)
		}
	}
}

func TestNexaTagMatches(t *testing.T) {
	for _, c := range []struct {
		tag, version string
		ok           bool
	}{
		{"v1.0.0", "1.0.0", true},
		{"v1.0.0-beta.2", "1.0.0", true},
		{"v1.0.0-rc.1", "1.0.0-rc.1", true},
		{"v1.0.0-beta.2", "1.0.0-rc.1", false},
		{"v1.0.1", "1.0.0", false},
		{"v1.0.0-", "1.0.0", false},
		{"v1.0.0-beta 2", "1.0.0", false},
		{"1.0.0", "1.0.0", false},
	} {
		if got := nexaTagMatches(c.tag, c.version); got != c.ok {
			t.Errorf("nexaTagMatches(%q, %q) = %v", c.tag, c.version, got)
		}
	}
}

func TestLatestNexaReleaseRefusesBadReleases(t *testing.T) {
	sums, assets := nexaSums("1.2.0")
	none := func(string) string { return "" }
	cases := map[string]func(t *testing.T){
		"digest mismatch": func(t *testing.T) {
			fakeNexaGitHub(t, "v1.2.0", sums, func(name string) string { return "sha256:" + strings.Repeat("0", 64) }, assets)
		},
		"file missing from SHA256SUMS": func(t *testing.T) {
			fakeNexaGitHub(t, "v1.2.0", strings.SplitN(sums, "\n", 2)[1], none, assets)
		},
		"file not published": func(t *testing.T) { fakeNexaGitHub(t, "v1.2.0", sums, none, assets[1:]) },
		"no SHA256SUMS":      func(t *testing.T) { fakeNexaGitHub(t, "v1.2.0", sums, none, assets[:4]) },
		"malformed line":     func(t *testing.T) { fakeNexaGitHub(t, "v1.2.0", sums+"not a checksum\n", none, assets) },
		"invalid tag":        func(t *testing.T) { fakeNexaGitHub(t, "release-2", sums, none, assets) },
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			setup(t)
			if _, err := latestNexaRelease(context.Background(), "owner/Nexa"); err == nil {
				t.Fatal("bad release accepted")
			}
		})
	}
}

func TestPinNexaPackagesChangesOnlyTheTwoURLs(t *testing.T) {
	pkg := []byte("{\n  \"dependencies\": {\n    \"@angular/core\": \"21.0.0\",\n    \"@nexa/angular\": \"https://github.com/owner/Nexa/releases/download/v1.0.0/nexa-angular-1.0.0.tgz\",\n    \"@nexa/web\": \"https://github.com/owner/Nexa/releases/download/v1.0.0/nexa-web-1.0.0.tgz\"\n  }\n}\n")
	next := nexaRelease{Repository: "owner/Nexa", Tag: "v1.2.0", Version: "1.2.0"}
	if nexaPackagesPinned(pkg, next) {
		t.Fatal("old pins reported as current")
	}
	out, err := pinNexaPackages(pkg, next)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.ReplaceAll(strings.ReplaceAll(string(pkg), "v1.0.0", "v1.2.0"), "-1.0.0.tgz", "-1.2.0.tgz")
	if string(out) != want || !nexaPackagesPinned(out, next) {
		t.Fatalf("package.json rewritten wrongly:\n%s", out)
	}
	if _, err := pinNexaPackages([]byte(`{"dependencies":{"@nexa/web":"x"}}`), next); err == nil {
		t.Fatal("missing @nexa/angular accepted")
	}
}

func TestCheckedNexaLockRequiresTheNewPackages(t *testing.T) {
	next := nexaRelease{Repository: "owner/Nexa", Tag: "v1.2.0", Version: "1.2.0"}
	dir := t.TempDir()
	write := func(web string) string {
		lock := map[string]any{"packages": map[string]any{
			"node_modules/@nexa/web":     map[string]string{"resolved": web, "integrity": "sha512-AAAA"},
			"node_modules/@nexa/angular": map[string]string{"resolved": next.downloadURL("nexa-angular-1.2.0.tgz"), "integrity": "sha512-BBBB"},
		}}
		raw, _ := json.Marshal(lock)
		path := filepath.Join(dir, "package-lock.json")
		os.WriteFile(path, raw, 0600)
		return path
	}
	if _, err := checkedNexaLock(write(next.downloadURL("nexa-web-1.2.0.tgz")), next); err != nil {
		t.Fatal(err)
	}
	if _, err := checkedNexaLock(write(next.downloadURL("nexa-web-1.0.0.tgz")), next); err == nil {
		t.Fatal("stale lock accepted")
	}
}

func TestReplaceFileKeepsModeAndLeavesNoTemporaryFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nexa-release.json")
	if err := os.WriteFile(path, []byte("old"), 0640); err != nil {
		t.Fatal(err)
	}
	if err := replaceFile(path, []byte("new")); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	info, _ := os.Stat(path)
	entries, _ := os.ReadDir(dir)
	if string(raw) != "new" || info.Mode().Perm() != 0640 || len(entries) != 1 {
		t.Fatalf("replace failed: %q %v %d", raw, info.Mode(), len(entries))
	}
}

func TestParseNexaReleaseMatchesTheSourceTree(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "src", "nexa-release.json"))
	if err != nil {
		t.Skip("source tree not present")
	}
	current, err := parseNexaRelease(raw)
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := os.ReadFile(filepath.Join("..", "..", "..", "src", "package.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !nexaPackagesPinned(pkg, current) {
		t.Fatal("package.json does not pin the Nexa packages of nexa-release.json")
	}
	if string(current.encode()) != string(raw) {
		t.Fatalf("encode does not reproduce nexa-release.json:\n%s", current.encode())
	}
	for i, name := range current.fileNames() {
		if current.Files[i].Name != name {
			t.Fatalf("file order of nexa-release.json differs: %s", current.Files[i].Name)
		}
	}
}
