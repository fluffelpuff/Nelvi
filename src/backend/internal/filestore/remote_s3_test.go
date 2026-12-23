package filestore

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"
)

func TestRemoteS3RejectsUnsafeConfigurations(t *testing.T) {
	bad := []string{"http://s3.example.org", "https://localhost", "https://127.0.0.1", "https://user:pass@s3.example.org", "https://s3.example.org/bucket", "https://s3.example.org?token=a"}
	for _, addr := range bad {
		if _, err := NewRemoteS3(addr, "/bucket", "key", "secret", "us-east-1", ""); err == nil {
			t.Fatalf("accepted %s", addr)
		}
	}
	badRoots := []string{"/", "/a", "/bucket/../other", "/bucket/../../etc", "/UPPERCASE", "/bucket\\bad"}
	for _, root := range badRoots {
		if _, err := NewRemoteS3("https://s3.example.org", root, "key", "secret", "us-east-1", ""); err == nil {
			t.Fatalf("accepted root %s", root)
		}
	}
}

type s3MemoryBackend struct {
	mu         sync.Mutex
	objects    map[string]string
	authHeader string
}

func (m *s3MemoryBackend) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=key/20") || r.Header.Get("x-amz-content-sha256") == "" {
		http.Error(w, "missing signing", 403)
		return
	}
	m.authHeader = r.Header.Get("Authorization")
	if r.URL.Path == "/bucket" && r.URL.Query().Get("list-type") == "2" {
		prefix := r.URL.Query().Get("prefix")
		delimiter := r.URL.Query().Get("delimiter")
		max := 1000
		if r.URL.Query().Get("max-keys") == "1" {
			max = 1
		}
		keys := []string{}
		for k := range m.objects {
			if strings.HasPrefix(k, prefix) {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		prefixes := map[string]bool{}
		contents := []string{}
		for _, k := range keys {
			if delimiter != "" && strings.Contains(strings.TrimPrefix(k, prefix), delimiter) {
				x := strings.SplitN(strings.TrimPrefix(k, prefix), delimiter, 2)[0]
				prefixes[prefix+x+delimiter] = true
				continue
			}
			contents = append(contents, k)
		}
		xmlText := `<?xml version="1.0"?><ListBucketResult>`
		count := 0
		for _, k := range contents {
			if count >= max {
				break
			}
			xmlText += fmt.Sprintf("<Contents><Key>%s</Key><Size>%d</Size></Contents>", xmlEscape(url.PathEscape(k)), len(m.objects[k]))
			count++
		}
		for k := range prefixes {
			if count >= max {
				break
			}
			xmlText += fmt.Sprintf("<CommonPrefixes><Prefix>%s</Prefix></CommonPrefixes>", xmlEscape(url.PathEscape(k)))
			count++
		}
		xmlText += "</ListBucketResult>"
		w.Header().Set("Content-Type", "application/xml")
		_, _ = io.WriteString(w, xmlText)
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/bucket/") {
		http.Error(w, "invalid bucket", 404)
		return
	}
	key := strings.TrimPrefix(r.URL.Path, "/bucket/")
	switch r.Method {
	case http.MethodHead:
		data, ok := m.objects[key]
		if !ok {
			http.Error(w, "not found", 404)
			return
		}
		w.Header().Set("Content-Length", fmt.Sprint(len(data)))
		w.WriteHeader(200)
	case http.MethodGet:
		data, ok := m.objects[key]
		if !ok {
			http.Error(w, "not found", 404)
			return
		}
		_, _ = io.WriteString(w, data)
	case http.MethodPut:
		if _, ok := m.objects[key]; ok && r.Header.Get("If-None-Match") == "*" {
			http.Error(w, "exists", 412)
			return
		}
		if source := r.Header.Get("x-amz-copy-source"); source != "" {
			src, _ := url.PathUnescape(strings.TrimPrefix(source, "/bucket/"))
			data, ok := m.objects[src]
			if !ok {
				http.Error(w, "not found", 404)
				return
			}
			m.objects[key] = data
		} else {
			body, _ := io.ReadAll(r.Body)
			m.objects[key] = string(body)
		}
	case http.MethodDelete:
		delete(m.objects, key)
		w.WriteHeader(204)
	default:
		http.Error(w, "invalid method", 405)
	}
}
func xmlEscape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func TestRemoteS3FullFileLifecycle(t *testing.T) {
	backend := &s3MemoryBackend{objects: map[string]string{}}
	srv := httptest.NewTLSServer(backend)
	defer srv.Close()
	adapter, err := NewRemoteS3("https://s3.example.org", "/bucket/root", "key", "secret", "us-east-1", "")
	if err != nil {
		t.Fatal(err)
	}
	adapter.endpoint, _ = url.Parse(srv.URL)
	adapter.client = srv.Client()
	ctx := context.Background()
	if err = adapter.Probe(ctx); err != nil {
		t.Fatal(err)
	}
	if err = adapter.Mkdir(ctx, "/project"); err != nil {
		t.Fatal(err)
	}
	folder, err := adapter.Stat(ctx, "/project")
	if err != nil || folder.Kind != "folder" {
		t.Fatalf("empty folder stat: %v %#v", err, folder)
	}
	if err = adapter.Write(ctx, "/project/report 1.txt", strings.NewReader("hello"), 5, false); err != nil {
		t.Fatal(err)
	}
	if err = adapter.Write(ctx, "/project/report 1.txt", strings.NewReader("hello"), 5, false); err != ErrRemoteConflict {
		t.Fatalf("expected conflict, got %v", err)
	}
	dir, err := adapter.List(ctx, "/project")
	if err != nil || len(dir) != 1 || dir[0].Name != "report 1.txt" {
		t.Fatalf("bad listing: %v %#v", err, dir)
	}
	item, err := adapter.Stat(ctx, "/project/report 1.txt")
	if err != nil || item.Size != 5 {
		t.Fatalf("bad stat: %v %#v", err, item)
	}
	body, err := adapter.Open(ctx, "/project/report 1.txt")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(body)
	body.Close()
	if string(data) != "hello" {
		t.Fatalf("bad body: %s", data)
	}
	if err = adapter.Move(ctx, "/project/report 1.txt", "/project/moved.txt"); err != nil {
		t.Fatal(err)
	}
	if err = adapter.Remove(ctx, "/project"); err != ErrRemoteConflict {
		t.Fatalf("deleted non-empty folder: %v", err)
	}
	if err = adapter.Remove(ctx, "/project/moved.txt"); err != nil {
		t.Fatal(err)
	}
	if err = adapter.Remove(ctx, "/project"); err != nil {
		t.Fatal(err)
	}
	if _, err = adapter.Stat(ctx, "/project"); err != ErrRemoteNotFound {
		t.Fatalf("folder should be gone: %v", err)
	}
	if backend.authHeader == "" {
		t.Fatal("missing auth signing")
	}
}
