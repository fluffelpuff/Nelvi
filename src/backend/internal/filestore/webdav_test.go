package filestore

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestRemotePathsRejectTraversal(t *testing.T) {
	for _, candidate := range []string{"/a/../b", "/./x", "/a\\b", "relative/path", "/a\x00b", "/foo\rbar"} {
		if _, err := CleanRemotePath(candidate); err == nil {
			t.Fatalf("accepted dangerous path %q", candidate)
		}
	}
	if got, err := CleanRemotePath("/safe/Folder name"); err != nil || got != "/safe/Folder name" {
		t.Fatalf("unexpected valid path %q: %v", got, err)
	}
	for _, host := range []string{"127.0.0.1", "[::1]", "169.254.169.254", "localhost", "metadata.google.internal", "0.0.0.0"} {
		if _, err := NewWebDAV("https://"+host+"/dav", "/", "", "", ""); err == nil {
			t.Fatalf("accepted prohibited host %s", host)
		}
	}
	for _, endpoint := range []string{"http://example.com/dav", "https://user:pass@example.com/dav", "https://example.com/dav?token=foo", "https://example.com/dav#fragment"} {
		if _, err := NewWebDAV(endpoint, "/", "", "", ""); err == nil {
			t.Fatalf("accepted insecure endpoint %s", endpoint)
		}
	}
}

func TestWebDAVListAndOperations(t *testing.T) {
	calls := []string{}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.EscapedPath())
		if user, pass, ok := r.BasicAuth(); !ok || user != "employee" || pass != "correct" {
			http.Error(w, "no auth", 401)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/dav/root/") {
			http.Error(w, "escaped root", 403)
			return
		}
		switch r.Method {
		case "PROPFIND":
			w.WriteHeader(207)
			if r.Header.Get("Depth") == "1" {
				_, _ = io.WriteString(w, `<?xml version="1.0"?><d:multistatus xmlns:d="DAV:"><d:response><d:href>/dav/root/folder%20name/</d:href><d:propstat><d:prop><d:resourcetype><d:collection/></d:resourcetype></d:prop></d:propstat></d:response><d:response><d:href>/dav/root/folder%20name/report.txt</d:href><d:propstat><d:prop><d:resourcetype/><d:getcontentlength>4</d:getcontentlength></d:prop></d:propstat></d:response><d:response><d:href>/dav/other/secret.txt</d:href></d:response></d:multistatus>`)
			} else {
				_, _ = io.WriteString(w, `<d:multistatus xmlns:d="DAV:"><d:response><d:href>/dav/root/folder%20name/report.txt</d:href><d:propstat><d:prop><d:resourcetype/><d:getcontentlength>4</d:getcontentlength></d:prop></d:propstat></d:response></d:multistatus>`)
			}
		case "GET":
			_, _ = io.WriteString(w, "DATA")
		case "PUT":
			if r.ContentLength != 4 {
				t.Errorf("wrong upload content-length: %d", r.ContentLength)
			}
			if r.Header.Get("If-None-Match") != "*" {
				t.Error("missing no-overwrite precondition")
			}
			b, _ := io.ReadAll(r.Body)
			if string(b) != "data" {
				t.Errorf("wrong body: %q", b)
			}
			w.WriteHeader(201)
		case "MKCOL":
			w.WriteHeader(201)
		case "MOVE":
			if r.Header.Get("Destination") != srvURLForTest(r, "/dav/root/folder%20name/moved.txt") {
				t.Errorf("bad destination: %s", r.Header.Get("Destination"))
			}
			w.WriteHeader(201)
		case "DELETE":
			w.WriteHeader(204)
		default:
			t.Errorf("unexpected method %s", r.Method)
		}
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL + "/dav")
	adapter := &WebDAV{base: u, root: "/root", username: "employee", password: "correct", client: srv.Client()}
	ctx := context.Background()
	list, err := adapter.List(ctx, "/folder name")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Name != "report.txt" || list[0].Size != 4 {
		t.Fatalf("bad listing %#v", list)
	}
	stat, err := adapter.Stat(ctx, "/folder name/report.txt")
	if err != nil || stat.Kind != "file" {
		t.Fatalf("bad stat %#v %v", stat, err)
	}
	reader, err := adapter.Open(ctx, "/folder name/report.txt")
	if err != nil {
		t.Fatal(err)
	}
	content, _ := io.ReadAll(reader)
	reader.Close()
	if string(content) != "DATA" {
		t.Fatalf("bad GET %s", content)
	}
	if err = adapter.Write(ctx, "/folder name/report.txt", strings.NewReader("data"), 4, false); err != nil {
		t.Fatal(err)
	}
	if err = adapter.Mkdir(ctx, "/folder name/new"); err != nil {
		t.Fatal(err)
	}
	if err = adapter.Move(ctx, "/folder name/report.txt", "/folder name/moved.txt"); err != nil {
		t.Fatal(err)
	}
	if err = adapter.Remove(ctx, "/folder name/report.txt"); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 7 {
		t.Fatalf("unexpected request count %d: %v", len(calls), calls)
	}
}
func srvURLForTest(r *http.Request, path string) string { return "https://" + r.Host + path }
