package filestore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeS3Object struct {
	data []byte
	sha  string
	mod  time.Time
}
type fakeMultipart struct {
	key   string
	sha   string
	parts map[int][]byte
}
type fakeS3 struct {
	mu      sync.Mutex
	objects map[string]fakeS3Object
	uploads map[string]*fakeMultipart
	next    int
}

func newFakeS3() *fakeS3 {
	return &fakeS3{objects: map[string]fakeS3Object{}, uploads: map[string]*fakeMultipart{}}
}
func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.Contains(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256") {
		http.Error(w, "missing sigv4", http.StatusForbidden)
		return
	}
	if strings.TrimSpace(r.Header.Get("x-amz-content-sha256")) == "" {
		http.Error(w, "missing x-amz-content-sha256", http.StatusForbidden)
		return
	}
	const bucketPrefix = "/nelvi-test"
	if !strings.HasPrefix(r.URL.Path, bucketPrefix) {
		http.NotFound(w, r)
		return
	}
	key := strings.TrimPrefix(r.URL.Path, bucketPrefix)
	key = strings.TrimPrefix(key, "/")
	if key == "" {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		if r.Method == http.MethodGet && r.URL.Query().Get("list-type") == "2" {
			f.list(w, r)
			return
		}
		http.Error(w, "unsupported bucket operation", http.StatusBadRequest)
		return
	}
	q := r.URL.Query()
	if _, ok := q["uploads"]; ok && r.Method == http.MethodPost {
		f.initiate(w, r, key)
		return
	}
	if uploadID := q.Get("uploadId"); uploadID != "" {
		if part := q.Get("partNumber"); part != "" && r.Method == http.MethodPut {
			f.part(w, r, uploadID, part)
			return
		}
		if r.Method == http.MethodPost {
			f.complete(w, r, uploadID)
			return
		}
		if r.Method == http.MethodDelete {
			f.mu.Lock()
			delete(f.uploads, uploadID)
			f.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	switch r.Method {
	case http.MethodHead:
		f.head(w, key)
	case http.MethodPut:
		f.put(w, r, key)
	case http.MethodGet:
		f.get(w, r, key)
	case http.MethodDelete:
		f.mu.Lock()
		delete(f.objects, key)
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "unsupported", http.StatusMethodNotAllowed)
	}
}
func (f *fakeS3) put(w http.ResponseWriter, r *http.Request, key string) {
	raw, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.objects[key] = fakeS3Object{data: raw, sha: r.Header.Get("x-amz-meta-sha256"), mod: time.Now().UTC()}
	f.mu.Unlock()
	w.Header().Set("ETag", `"single"`)
	w.WriteHeader(http.StatusOK)
}
func (f *fakeS3) head(w http.ResponseWriter, key string) {
	f.mu.Lock()
	obj, ok := f.objects[key]
	f.mu.Unlock()
	if !ok {
		http.NotFound(w, nil)
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(obj.data)))
	w.Header().Set("Last-Modified", obj.mod.Format(http.TimeFormat))
	w.Header().Set("x-amz-meta-sha256", obj.sha)
	w.Header().Set("x-amz-meta-size", strconv.Itoa(len(obj.data)))
	w.WriteHeader(http.StatusOK)
}
func (f *fakeS3) get(w http.ResponseWriter, r *http.Request, key string) {
	f.mu.Lock()
	obj, ok := f.objects[key]
	f.mu.Unlock()
	if !ok {
		http.NotFound(w, nil)
		return
	}
	raw := obj.data
	if rg := r.Header.Get("Range"); strings.HasPrefix(rg, "bytes=") {
		pieces := strings.Split(strings.TrimPrefix(rg, "bytes="), "-")
		start, _ := strconv.Atoi(pieces[0])
		end := len(raw) - 1
		if len(pieces) > 1 && pieces[1] != "" {
			end, _ = strconv.Atoi(pieces[1])
		}
		if end >= len(raw) {
			end = len(raw) - 1
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(raw)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(raw[start : end+1])
		return
	}
	_, _ = w.Write(raw)
}
func (f *fakeS3) initiate(w http.ResponseWriter, r *http.Request, key string) {
	f.mu.Lock()
	f.next++
	id := fmt.Sprintf("u-%d", f.next)
	f.uploads[id] = &fakeMultipart{key: key, sha: r.Header.Get("x-amz-meta-sha256"), parts: map[int][]byte{}}
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/xml")
	_, _ = fmt.Fprintf(w, "<InitiateMultipartUploadResult><UploadId>%s</UploadId></InitiateMultipartUploadResult>", id)
}
func (f *fakeS3) part(w http.ResponseWriter, r *http.Request, id, part string) {
	n, _ := strconv.Atoi(part)
	raw, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	up := f.uploads[id]
	if up != nil {
		up.parts[n] = raw
	}
	f.mu.Unlock()
	if up == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("ETag", fmt.Sprintf(`"part-%d"`, n))
	w.WriteHeader(http.StatusOK)
}
func (f *fakeS3) complete(w http.ResponseWriter, r *http.Request, id string) {
	f.mu.Lock()
	up := f.uploads[id]
	if up == nil {
		f.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	nums := make([]int, 0, len(up.parts))
	for n := range up.parts {
		nums = append(nums, n)
	}
	sort.Ints(nums)
	var all []byte
	for _, n := range nums {
		all = append(all, up.parts[n]...)
	}
	f.objects[up.key] = fakeS3Object{data: all, sha: up.sha, mod: time.Now().UTC()}
	delete(f.uploads, id)
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/xml")
	_, _ = io.WriteString(w, "<CompleteMultipartUploadResult><ETag>done</ETag></CompleteMultipartUploadResult>")
}
func (f *fakeS3) list(w http.ResponseWriter, r *http.Request) {
	prefix := r.URL.Query().Get("prefix")
	f.mu.Lock()
	objects := make(map[string]fakeS3Object, len(f.objects))
	for k, v := range f.objects {
		objects[k] = v
	}
	f.mu.Unlock()
	type content struct {
		Key          string `xml:"Key"`
		LastModified string `xml:"LastModified"`
	}
	result := struct {
		XMLName     xml.Name  `xml:"ListBucketResult"`
		IsTruncated bool      `xml:"IsTruncated"`
		Contents    []content `xml:"Contents"`
	}{}
	keys := make([]string, 0)
	for k := range objects {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		result.Contents = append(result.Contents, content{Key: k, LastModified: objects[k].mod.Format(time.RFC3339)})
	}
	raw, _ := xml.Marshal(result)
	w.Header().Set("Content-Type", "application/xml")
	_, _ = w.Write(raw)
}

func newTestS3(t *testing.T, multipart bool) (*S3BlobStore, *fakeS3) {
	t.Helper()
	fake := newFakeS3()
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	threshold := int64(64 * 1024 * 1024)
	if multipart {
		threshold = 5 * 1024 * 1024
	}
	store, err := NewS3BlobStore(S3Config{Endpoint: srv.URL, Region: "us-east-1", Bucket: "nelvi-test", Prefix: "root", AccessKey: "test-access", SecretKey: "test-secret", PathStyle: true, TempDir: t.TempDir(), MultipartThreshold: threshold, MultipartPartSize: 5 * 1024 * 1024})
	if err != nil {
		t.Fatal(err)
	}
	return store, fake
}

func TestS3BlobStorePutRangeDeduplicateAndDelete(t *testing.T) {
	store, _ := newTestS3(t, false)
	if err := store.Health(context.Background()); err != nil {
		t.Fatal(err)
	}
	payload := []byte("hello from nelvi s3 object storage")
	first, err := store.Put(bytes.NewReader(payload), 1024)
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.Put(bytes.NewReader(payload), 1024)
	if err != nil {
		t.Fatal(err)
	}
	if first.BlobKey != second.BlobKey {
		t.Fatalf("dedupe failed: %s %s", first.BlobKey, second.BlobKey)
	}
	r, err := store.Open(first.BlobKey)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := r.Seek(6, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(r, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "from" {
		t.Fatalf("range=%q", buf)
	}
	if err := store.Delete(first.BlobKey); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Open(first.BlobKey); !errorsIsNotExist(err) {
		t.Fatalf("expected missing object, got %v", err)
	}
}

func TestS3BlobStoreMultipartAndGarbageCollection(t *testing.T) {
	store, fake := newTestS3(t, true)
	payload := bytes.Repeat([]byte("nelvi-multipart-"), 700000) // > 10 MiB
	put, err := store.Put(bytes.NewReader(payload), int64(len(payload))+1)
	if err != nil {
		t.Fatal(err)
	}
	r, err := store.Open(put.BlobKey)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(r)
	_ = r.Close()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, payload) {
		t.Fatal("multipart payload mismatch")
	}
	orphan := sha256.Sum256([]byte("orphan"))
	orphanKey := hex.EncodeToString(orphan[:])
	objectKey := store.objectKey(orphanKey)
	fake.mu.Lock()
	fake.objects[objectKey] = fakeS3Object{data: []byte("orphan"), sha: orphanKey, mod: time.Now().UTC().Add(-48 * time.Hour)}
	fake.mu.Unlock()
	gc, err := store.GarbageCollect(context.Background(), func(key string, remove func() error) (bool, error) {
		if key == put.BlobKey {
			return false, nil
		}
		err := remove()
		return err == nil, err
	}, GCOptions{Before: time.Now().UTC().Add(-24 * time.Hour), Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if gc.Deleted != 1 {
		t.Fatalf("gc=%+v", gc)
	}
}

func errorsIsNotExist(err error) bool {
	return err != nil && (strings.Contains(err.Error(), "file does not exist") || strings.Contains(err.Error(), "no such file"))
}
