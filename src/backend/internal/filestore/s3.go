package filestore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultS3MultipartThreshold = int64(64 * 1024 * 1024)
	defaultS3MultipartPartSize  = int64(16 * 1024 * 1024)
	s3ReadChunkSize             = int64(4 * 1024 * 1024)
)

type S3Config struct {
	Endpoint           string
	Region             string
	Bucket             string
	Prefix             string
	AccessKey          string
	SecretKey          string
	SessionToken       string
	PathStyle          bool
	InsecureSkipVerify bool
	TempDir            string
	MultipartThreshold int64
	MultipartPartSize  int64
}

type S3BlobStore struct {
	cfg            S3Config
	endpoint       *url.URL
	client         *curlS3Client
	gcMu           sync.Mutex
	gcContinuation string
}

type s3ObjectInfo struct {
	Size         int64
	LastModified time.Time
	SHA256       string
}

func NewS3BlobStore(cfg S3Config) (*S3BlobStore, error) {
	cfg.Endpoint = strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/")
	cfg.Region = strings.TrimSpace(cfg.Region)
	cfg.Bucket = strings.TrimSpace(cfg.Bucket)
	cfg.Prefix = strings.Trim(strings.TrimSpace(cfg.Prefix), "/")
	cfg.TempDir = strings.TrimSpace(cfg.TempDir)
	if cfg.Endpoint == "" {
		return nil, errors.New("S3 endpoint is required")
	}
	if cfg.Region == "" {
		cfg.Region = "us-east-1"
	}
	if cfg.Bucket == "" || strings.ContainsAny(cfg.Bucket, "/\\?#") {
		return nil, errors.New("S3 bucket is invalid")
	}
	if cfg.TempDir == "" {
		return nil, errors.New("S3 temp dir is required")
	}
	if cfg.MultipartThreshold <= 0 {
		cfg.MultipartThreshold = defaultS3MultipartThreshold
	}
	if cfg.MultipartPartSize <= 0 {
		cfg.MultipartPartSize = defaultS3MultipartPartSize
	}
	if cfg.MultipartPartSize < 5*1024*1024 {
		return nil, errors.New("S3 multipart part size must be at least 5 MiB")
	}
	if cfg.MultipartThreshold < cfg.MultipartPartSize {
		cfg.MultipartThreshold = cfg.MultipartPartSize
	}
	endpoint, err := url.Parse(cfg.Endpoint)
	if err != nil || (endpoint.Scheme != "http" && endpoint.Scheme != "https") || endpoint.Host == "" || endpoint.RawQuery != "" || endpoint.Fragment != "" || endpoint.User != nil {
		return nil, errors.New("S3 endpoint must be an http(s) URL without credentials, query or fragment")
	}
	client, err := newCurlS3Client(strings.TrimSpace(cfg.AccessKey), strings.TrimSpace(cfg.SecretKey), cfg.Region, strings.TrimSpace(cfg.SessionToken), cfg.TempDir, cfg.InsecureSkipVerify)
	if err != nil {
		return nil, err
	}
	return &S3BlobStore{cfg: cfg, endpoint: endpoint, client: client}, nil
}

func (s *S3BlobStore) Backend() string { return "s3" }

func (s *S3BlobStore) Put(r io.Reader, maxBytes int64) (PutResult, error) {
	if maxBytes <= 0 {
		return PutResult{}, errors.New("maxBytes must be positive")
	}
	if err := os.MkdirAll(s.cfg.TempDir, 0700); err != nil {
		return PutResult{}, err
	}
	f, err := os.CreateTemp(s.cfg.TempDir, "blob-upload-*")
	if err != nil {
		return PutResult{}, err
	}
	name := f.Name()
	defer os.Remove(name)
	h := sha256.New()
	prefix := make([]byte, 0, 512)
	buf := make([]byte, 128*1024)
	var total int64
	for {
		n, readErr := r.Read(buf)
		if n > 0 {
			if total+int64(n) > maxBytes {
				f.Close()
				return PutResult{}, fmt.Errorf("file exceeds %d bytes", maxBytes)
			}
			if len(prefix) < 512 {
				take := n
				if take > 512-len(prefix) {
					take = 512 - len(prefix)
				}
				prefix = append(prefix, buf[:take]...)
			}
			if _, err := f.Write(buf[:n]); err != nil {
				f.Close()
				return PutResult{}, err
			}
			if _, err := h.Write(buf[:n]); err != nil {
				f.Close()
				return PutResult{}, err
			}
			total += int64(n)
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			f.Close()
			return PutResult{}, readErr
		}
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return PutResult{}, err
	}
	if err := f.Close(); err != nil {
		return PutResult{}, err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	result := PutResult{SHA256: sum, BlobKey: sum, Size: total, Prefix: prefix}
	if info, err := s.stat(sum); err == nil {
		if info.Size != total {
			return PutResult{}, fmt.Errorf("S3 content-address collision for %s: remote size %d, upload size %d", sum, info.Size, total)
		}
		if info.SHA256 != "" && !strings.EqualFold(info.SHA256, sum) {
			return PutResult{}, fmt.Errorf("S3 blob metadata digest mismatch for %s", sum)
		}
		return result, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return PutResult{}, err
	}

	if total >= s.cfg.MultipartThreshold && total > 0 {
		err = s.multipartUpload(name, total, sum)
	} else {
		err = s.singleUpload(name, total, sum)
	}
	if err != nil {
		return PutResult{}, err
	}
	info, err := s.stat(sum)
	if err != nil {
		return PutResult{}, fmt.Errorf("S3 upload verification: %w", err)
	}
	if info.Size != total || (info.SHA256 != "" && !strings.EqualFold(info.SHA256, sum)) {
		_ = s.Delete(sum)
		return PutResult{}, errors.New("S3 upload verification failed")
	}
	return result, nil
}

func (s *S3BlobStore) singleUpload(filename string, size int64, sum string) error {
	headers := map[string]string{"Content-Type": "application/octet-stream", "x-amz-meta-sha256": sum, "x-amz-meta-size": strconv.FormatInt(size, 10)}
	res, err := s.client.request(http.MethodPut, s.objectURL(sum, nil), headers, "", filename, 0, size, nil)
	if err != nil {
		return err
	}
	if res.Status < 200 || res.Status >= 300 {
		return s3HTTPError("put object", res)
	}
	return nil
}

func (s *S3BlobStore) multipartUpload(filename string, size int64, sum string) (retErr error) {
	q := url.Values{}
	q.Set("uploads", "")
	headers := map[string]string{"Content-Type": "application/octet-stream", "x-amz-meta-sha256": sum, "x-amz-meta-size": strconv.FormatInt(size, 10)}
	res, err := s.client.request(http.MethodPost, s.objectURL(sum, q), headers, "", "", 0, 0, nil)
	if err != nil {
		return err
	}
	if res.Status < 200 || res.Status >= 300 {
		return s3HTTPError("create multipart upload", res)
	}
	var initiated struct {
		UploadID string `xml:"UploadId"`
	}
	if err := xml.Unmarshal(res.Body, &initiated); err != nil || strings.TrimSpace(initiated.UploadID) == "" {
		return errors.New("S3 multipart response did not contain UploadId")
	}
	uploadID := strings.TrimSpace(initiated.UploadID)
	completed := false
	defer func() {
		if completed {
			return
		}
		abortQ := url.Values{"uploadId": []string{uploadID}}
		_, _ = s.client.request(http.MethodDelete, s.objectURL(sum, abortQ), nil, "", "", 0, 0, nil)
	}()

	type completedPart struct {
		Number int
		ETag   string
	}
	parts := []completedPart{}
	for offset, number := int64(0), 1; offset < size; offset, number = offset+s.cfg.MultipartPartSize, number+1 {
		partSize := s.cfg.MultipartPartSize
		if remaining := size - offset; remaining < partSize {
			partSize = remaining
		}
		partQ := url.Values{"partNumber": []string{strconv.Itoa(number)}, "uploadId": []string{uploadID}}
		partRes, err := s.client.request(http.MethodPut, s.objectURL(sum, partQ), map[string]string{"Content-Type": "application/octet-stream"}, "", filename, offset, partSize, nil)
		if err != nil {
			return err
		}
		if partRes.Status < 200 || partRes.Status >= 300 {
			return s3HTTPError("upload multipart part", partRes)
		}
		etag := strings.TrimSpace(partRes.Headers["etag"])
		if etag == "" {
			return errors.New("S3 multipart part response has no ETag")
		}
		parts = append(parts, completedPart{Number: number, ETag: etag})
	}
	var body strings.Builder
	body.WriteString("<CompleteMultipartUpload>")
	for _, part := range parts {
		body.WriteString("<Part><PartNumber>")
		body.WriteString(strconv.Itoa(part.Number))
		body.WriteString("</PartNumber><ETag>")
		_ = xml.EscapeText(&body, []byte(part.ETag))
		body.WriteString("</ETag></Part>")
	}
	body.WriteString("</CompleteMultipartUpload>")
	completeQ := url.Values{"uploadId": []string{uploadID}}
	completeRes, err := s.client.request(http.MethodPost, s.objectURL(sum, completeQ), map[string]string{"Content-Type": "application/xml"}, "", "", 0, 0, []byte(body.String()))
	if err != nil {
		return err
	}
	if completeRes.Status < 200 || completeRes.Status >= 300 {
		return s3HTTPError("complete multipart upload", completeRes)
	}
	completed = true
	return nil
}

func (s *S3BlobStore) Open(key string) (BlobReader, error) {
	if !validKey(key) {
		return nil, errors.New("invalid blob key")
	}
	info, err := s.stat(key)
	if err != nil {
		return nil, err
	}
	return &s3BlobReader{store: s, key: key, info: info}, nil
}

func (s *S3BlobStore) Delete(key string) error {
	if !validKey(key) {
		return errors.New("invalid blob key")
	}
	res, err := s.client.request(http.MethodDelete, s.objectURL(key, nil), nil, "", "", 0, 0, nil)
	if err != nil {
		return err
	}
	if res.Status == http.StatusNotFound || res.Status == http.StatusNoContent || (res.Status >= 200 && res.Status < 300) {
		return nil
	}
	return s3HTTPError("delete object", res)
}

func (s *S3BlobStore) Health(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	res, err := s.client.request(http.MethodHead, s.bucketURL(nil), nil, "", "", 0, 0, nil)
	if err != nil {
		return err
	}
	if res.Status < 200 || res.Status >= 300 {
		return s3HTTPError("head bucket", res)
	}
	return nil
}

func (s *S3BlobStore) stat(key string) (s3ObjectInfo, error) {
	res, err := s.client.request(http.MethodHead, s.objectURL(key, nil), nil, "", "", 0, 0, nil)
	if err != nil {
		return s3ObjectInfo{}, err
	}
	if res.Status == http.StatusNotFound {
		return s3ObjectInfo{}, os.ErrNotExist
	}
	if res.Status < 200 || res.Status >= 300 {
		return s3ObjectInfo{}, s3HTTPError("head object", res)
	}
	size, err := strconv.ParseInt(strings.TrimSpace(res.Headers["content-length"]), 10, 64)
	if err != nil {
		return s3ObjectInfo{}, errors.New("S3 object has invalid Content-Length")
	}
	modified, _ := http.ParseTime(strings.TrimSpace(res.Headers["last-modified"]))
	sha := strings.ToLower(strings.TrimSpace(res.Headers["x-amz-meta-sha256"]))
	if sha != "" && (!validKey(sha) || !strings.EqualFold(sha, key)) {
		return s3ObjectInfo{}, errors.New("S3 object integrity metadata does not match blob key")
	}
	if metaSize := strings.TrimSpace(res.Headers["x-amz-meta-size"]); metaSize != "" {
		v, err := strconv.ParseInt(metaSize, 10, 64)
		if err != nil || v != size {
			return s3ObjectInfo{}, errors.New("S3 object size metadata mismatch")
		}
	}
	return s3ObjectInfo{Size: size, LastModified: modified, SHA256: sha}, nil
}

func (s *S3BlobStore) readRange(key string, start, end int64) ([]byte, error) {
	if start < 0 || end < start {
		return nil, errors.New("invalid S3 range")
	}
	res, err := s.client.request(http.MethodGet, s.objectURL(key, nil), nil, fmt.Sprintf("%d-%d", start, end), "", 0, 0, nil)
	if err != nil {
		return nil, err
	}
	if res.Status != http.StatusPartialContent && res.Status != http.StatusOK {
		if res.Status == http.StatusNotFound {
			return nil, os.ErrNotExist
		}
		return nil, s3HTTPError("get object range", res)
	}
	return res.Body, nil
}

func (s *S3BlobStore) GarbageCollect(ctx context.Context, guardedDelete BlobDeletionGuard, opts GCOptions) (GCResult, error) {
	if guardedDelete == nil {
		return GCResult{}, errors.New("blob garbage collection requires reference resolver")
	}
	if opts.Limit <= 0 {
		opts.Limit = 256
	}
	s.gcMu.Lock()
	defer s.gcMu.Unlock()
	result := GCResult{}
	continuation := s.gcContinuation
	for result.Scanned < opts.Limit {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		q := url.Values{"list-type": []string{"2"}, "prefix": []string{s.listPrefix()}, "max-keys": []string{strconv.Itoa(minInt(1000, opts.Limit-result.Scanned))}}
		if continuation != "" {
			q.Set("continuation-token", continuation)
		}
		res, err := s.client.request(http.MethodGet, s.bucketURL(q), nil, "", "", 0, 0, nil)
		if err != nil {
			return result, err
		}
		if res.Status < 200 || res.Status >= 300 {
			return result, s3HTTPError("list objects", res)
		}
		var listing struct {
			IsTruncated bool   `xml:"IsTruncated"`
			Next        string `xml:"NextContinuationToken"`
			Contents    []struct {
				Key          string `xml:"Key"`
				LastModified string `xml:"LastModified"`
			} `xml:"Contents"`
		}
		if err := xml.Unmarshal(res.Body, &listing); err != nil {
			return result, err
		}
		for _, object := range listing.Contents {
			key, ok := s.blobKeyFromObject(object.Key)
			if !ok {
				continue
			}
			result.Scanned++
			modified, err := time.Parse(time.RFC3339, strings.TrimSpace(object.LastModified))
			if err == nil && (opts.Before.IsZero() || modified.Before(opts.Before)) {
				deleted, err := guardedDelete(key, func() error {
					if err := ctx.Err(); err != nil {
						return err
					}
					return s.Delete(key)
				})
				if err != nil {
					return result, err
				}
				if deleted {
					result.Deleted++
				}
			}
			if result.Scanned >= opts.Limit {
				break
			}
		}
		if listing.IsTruncated && strings.TrimSpace(listing.Next) != "" {
			continuation = strings.TrimSpace(listing.Next)
			s.gcContinuation = continuation
			result.HasMore = true
			if result.Scanned >= opts.Limit {
				return result, nil
			}
			continue
		}
		s.gcContinuation = ""
		result.HasMore = false
		return result, nil
	}
	result.HasMore = s.gcContinuation != ""
	return result, nil
}

func (s *S3BlobStore) bucketURL(q url.Values) string {
	u := *s.endpoint
	if s.cfg.PathStyle {
		u.Path = joinURLPath(u.Path, s.cfg.Bucket)
	} else {
		u.Host = s.cfg.Bucket + "." + u.Host
	}
	u.RawQuery = encodeS3Query(q)
	return u.String()
}
func (s *S3BlobStore) objectURL(key string, q url.Values) string {
	u := *s.endpoint
	object := s.objectKey(key)
	if s.cfg.PathStyle {
		u.Path = joinURLPath(u.Path, s.cfg.Bucket, object)
	} else {
		u.Host = s.cfg.Bucket + "." + u.Host
		u.Path = joinURLPath(u.Path, object)
	}
	u.RawQuery = encodeS3Query(q)
	return u.String()
}
func (s *S3BlobStore) objectKey(key string) string {
	if s.cfg.Prefix == "" {
		return "sha256/" + key[:2] + "/" + key[2:]
	}
	return s.cfg.Prefix + "/sha256/" + key[:2] + "/" + key[2:]
}
func (s *S3BlobStore) listPrefix() string {
	if s.cfg.Prefix == "" {
		return "sha256/"
	}
	return s.cfg.Prefix + "/sha256/"
}
func (s *S3BlobStore) blobKeyFromObject(object string) (string, bool) {
	prefix := s.listPrefix()
	if !strings.HasPrefix(object, prefix) {
		return "", false
	}
	rel := strings.TrimPrefix(object, prefix)
	parts := strings.Split(rel, "/")
	if len(parts) != 2 {
		return "", false
	}
	key := parts[0] + parts[1]
	return key, validKey(key)
}
func joinURLPath(base string, parts ...string) string {
	out := strings.TrimRight(base, "/")
	for _, part := range parts {
		for _, segment := range strings.Split(strings.Trim(part, "/"), "/") {
			if segment != "" {
				out += "/" + url.PathEscape(segment)
			}
		}
	}
	if out == "" {
		out = "/"
	}
	return out
}
func encodeS3Query(q url.Values) string {
	if len(q) == 0 {
		return ""
	}
	// net/url's canonical sorting is also what SigV4 expects. Preserve ?uploads=
	// as an explicit empty value rather than dropping the query key.
	return q.Encode()
}
func s3HTTPError(op string, res curlResult) error {
	body := strings.TrimSpace(string(res.Body))
	if len(body) > 512 {
		body = body[:512]
	}
	if body == "" {
		return fmt.Errorf("S3 %s failed with HTTP %d", op, res.Status)
	}
	return fmt.Errorf("S3 %s failed with HTTP %d: %s", op, res.Status, body)
}
func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// s3BlobReader provides a seekable view over S3 using bounded HTTP Range GETs.
// This keeps http.ServeContent and bundle validation unchanged without caching
// whole large objects in memory.
type s3BlobReader struct {
	store    *S3BlobStore
	key      string
	info     s3ObjectInfo
	mu       sync.Mutex
	pos      int64
	buf      []byte
	bufStart int64
	closed   bool
}

func (r *s3BlobReader) Read(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return 0, os.ErrClosed
	}
	if len(p) == 0 {
		return 0, nil
	}
	if r.pos >= r.info.Size {
		return 0, io.EOF
	}
	if !(r.pos >= r.bufStart && r.pos < r.bufStart+int64(len(r.buf))) {
		end := r.pos + s3ReadChunkSize - 1
		if need := int64(len(p)); need > s3ReadChunkSize {
			end = r.pos + need - 1
		}
		if end >= r.info.Size {
			end = r.info.Size - 1
		}
		data, err := r.store.readRange(r.key, r.pos, end)
		if err != nil {
			return 0, err
		}
		r.buf = data
		r.bufStart = r.pos
	}
	offset := r.pos - r.bufStart
	available := int64(len(r.buf)) - offset
	if available <= 0 {
		return 0, io.EOF
	}
	n := len(p)
	if int64(n) > available {
		n = int(available)
	}
	copy(p, r.buf[offset:offset+int64(n)])
	r.pos += int64(n)
	if r.pos >= r.info.Size {
		return n, io.EOF
	}
	return n, nil
}
func (r *s3BlobReader) Seek(offset int64, whence int) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return 0, os.ErrClosed
	}
	var next int64
	switch whence {
	case io.SeekStart:
		next = offset
	case io.SeekCurrent:
		next = r.pos + offset
	case io.SeekEnd:
		next = r.info.Size + offset
	default:
		return 0, errors.New("invalid seek whence")
	}
	if next < 0 {
		return 0, errors.New("negative seek")
	}
	r.pos = next
	return r.pos, nil
}
func (r *s3BlobReader) Close() error {
	r.mu.Lock()
	r.closed = true
	r.buf = nil
	r.mu.Unlock()
	return nil
}
func (r *s3BlobReader) Stat() (os.FileInfo, error) {
	return blobFileInfo{name: r.key, size: r.info.Size, mod: r.info.LastModified}, nil
}

type blobFileInfo struct {
	name string
	size int64
	mod  time.Time
}

func (i blobFileInfo) Name() string       { return path.Base(i.name) }
func (i blobFileInfo) Size() int64        { return i.size }
func (i blobFileInfo) Mode() os.FileMode  { return 0600 }
func (i blobFileInfo) ModTime() time.Time { return i.mod }
func (i blobFileInfo) IsDir() bool        { return false }
func (i blobFileInfo) Sys() any           { return nil }
