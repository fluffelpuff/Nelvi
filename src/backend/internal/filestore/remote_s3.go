package filestore

// S3Remote exposes an existing S3 bucket as a directory-oriented remote source.
// It deliberately does not reuse the content-addressed S3BlobStore: external
// objects belong to their provider and must retain their original keys.
// Requests use SigV4 over HTTPS and never mount the host filesystem.
import (
	"context"
	"crypto/hmac"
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
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const maxS3DirectoryEntries = 2000

var s3BucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)

type RemoteS3 struct {
	endpoint     *url.URL
	bucket       string
	prefix       string
	region       string
	accessKey    string
	secretKey    string
	sessionToken string
	client       *http.Client
}

// root is /bucket[/prefix]. This makes the bucket and optionally a subtree
// part of the administrator-controlled source configuration, never a user path.
func NewRemoteS3(endpoint, root, accessKey, secretKey, region, sessionToken string) (*RemoteS3, error) {
	u, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, errors.New("S3 requires a secure HTTPS service endpoint without path, credentials or query")
	}
	if err = checkStorageHostname(u.Hostname()); err != nil {
		return nil, err
	}
	p, err := CleanRemotePath(root)
	if err != nil {
		return nil, err
	}
	segments := strings.Split(strings.TrimPrefix(p, "/"), "/")
	if len(segments) == 0 || len(segments[0]) < 3 || !s3BucketName.MatchString(segments[0]) || strings.Contains(segments[0], "..") {
		return nil, errors.New("S3 root must start with a valid bucket name: /bucket[/folder]")
	}
	if strings.TrimSpace(accessKey) == "" || strings.TrimSpace(secretKey) == "" {
		return nil, errors.New("S3 requires an access key and secret key in a Nelvi Secret")
	}
	if strings.ContainsAny(accessKey+secretKey+sessionToken, "\r\n\x00") {
		return nil, errors.New("invalid S3 credentials")
	}
	region = strings.TrimSpace(region)
	if region == "" {
		region = "us-east-1"
	}
	if strings.ContainsAny(region, "\r\n/\x00") {
		return nil, errors.New("invalid S3 region")
	}
	prefix := ""
	if len(segments) > 1 {
		prefix = strings.Join(segments[1:], "/") + "/"
	}
	u.Path = ""
	u.RawPath = ""
	return &RemoteS3{endpoint: u, bucket: segments[0], prefix: prefix, region: region, accessKey: accessKey, secretKey: secretKey, sessionToken: sessionToken, client: newRemoteStorageHTTPClient()}, nil
}

func s3EscapePath(p string) string {
	parts := strings.Split(p, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return strings.Join(parts, "/")
}
func (s *RemoteS3) key(p string) (string, error) {
	clean, err := CleanRemotePath(p)
	if err != nil {
		return "", err
	}
	if clean == "/" {
		return s.prefix, nil
	}
	return s.prefix + strings.TrimPrefix(clean, "/"), nil
}
func s3SHA(body []byte) string { hash := sha256.Sum256(body); return hex.EncodeToString(hash[:]) }
func s3MAC(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(data))
	return mac.Sum(nil)
}
func s3SigningKey(secret, day, region string) []byte {
	k := s3MAC([]byte("AWS4"+secret), day)
	k = s3MAC(k, region)
	k = s3MAC(k, "s3")
	return s3MAC(k, "aws4_request")
}
func (s *RemoteS3) request(ctx context.Context, method, key string, query url.Values, headers map[string]string, body io.Reader, size int64, digest string) (*http.Response, error) {
	if digest == "" {
		digest = s3SHA(nil)
	}
	u := *s.endpoint
	u.Path = "/" + s.bucket
	if key != "" {
		u.Path += "/" + key
	}
	u.RawPath = s3EscapePath(u.Path)
	if len(query) != 0 {
		u.RawQuery = strings.ReplaceAll(query.Encode(), "+", "%20")
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.ContentLength = size
	}
	moment := time.Now().UTC()
	stamp := moment.Format("20060102T150405Z")
	day := moment.Format("20060102")
	req.Header.Set("x-amz-date", stamp)
	req.Header.Set("x-amz-content-sha256", digest)
	if s.sessionToken != "" {
		req.Header.Set("x-amz-security-token", s.sessionToken)
	}
	for k, v := range headers {
		if strings.ContainsAny(v, "\r\n") {
			return nil, errors.New("invalid S3 header")
		}
		req.Header.Set(k, v)
	}
	signedNames := []string{"host"}
	all := map[string]string{"host": req.URL.Host}
	for name, values := range req.Header {
		n := strings.ToLower(name)
		if strings.HasPrefix(n, "x-amz-") || n == "content-type" || n == "if-none-match" {
			signedNames = append(signedNames, n)
			all[n] = strings.TrimSpace(strings.Join(values, ","))
		}
	}
	sort.Strings(signedNames)
	var canonical strings.Builder
	for _, name := range signedNames {
		canonical.WriteString(name)
		canonical.WriteByte(':')
		canonical.WriteString(all[name])
		canonical.WriteByte('\n')
	}
	names := strings.Join(signedNames, ";")
	canonicalRequest := strings.Join([]string{method, req.URL.EscapedPath(), req.URL.RawQuery, canonical.String(), names, digest}, "\n")
	scope := day + "/" + s.region + "/s3/aws4_request"
	toSign := "AWS4-HMAC-SHA256\n" + stamp + "\n" + scope + "\n" + s3SHA([]byte(canonicalRequest))
	signature := hex.EncodeToString(s3MAC(s3SigningKey(s.secretKey, day, s.region), toSign))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+s.accessKey+"/"+scope+", SignedHeaders="+names+", Signature="+signature)
	return s.client.Do(req)
}
func s3ResponseError(resp *http.Response) error {
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return ErrRemoteNotFound
	}
	if resp.StatusCode == http.StatusConflict || resp.StatusCode == http.StatusPreconditionFailed {
		return ErrRemoteConflict
	}
	return fmt.Errorf("S3 operation failed (HTTP %d)", resp.StatusCode)
}
func s3CheckResponse(resp *http.Response) error {
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	return s3ResponseError(resp)
}

type s3ListResult struct {
	Contents []struct {
		Key      string `xml:"Key"`
		Size     int64  `xml:"Size"`
		Modified string `xml:"LastModified"`
	} `xml:"Contents"`
	Prefixes []struct {
		Prefix string `xml:"Prefix"`
	} `xml:"CommonPrefixes"`
	Truncated bool   `xml:"IsTruncated"`
	NextToken string `xml:"NextContinuationToken"`
}

func (s *RemoteS3) listRaw(ctx context.Context, prefix, delimiter string, limit int) ([]RemoteEntry, error) {
	out := []RemoteEntry{}
	continuation := ""
	for {
		q := url.Values{"list-type": {"2"}, "prefix": {prefix}, "encoding-type": {"url"}, "max-keys": {"1000"}}
		if delimiter != "" {
			q.Set("delimiter", delimiter)
		}
		if continuation != "" {
			q.Set("continuation-token", continuation)
		}
		resp, err := s.request(ctx, http.MethodGet, "", q, nil, nil, 0, "")
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			return nil, s3ResponseError(resp)
		}
		var page s3ListResult
		err = xml.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&page)
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("invalid S3 listing: %w", err)
		}
		for _, item := range page.Contents {
			key, err := url.PathUnescape(item.Key)
			if err != nil || !strings.HasPrefix(key, prefix) {
				continue
			}
			if key == prefix && strings.HasSuffix(key, "/") {
				continue
			}
			rel := strings.TrimPrefix(key, s.prefix)
			if rel == "" {
				continue
			}
			candidate := "/" + strings.TrimSuffix(rel, "/")
			if cleaned, err := CleanRemotePath(candidate); err != nil || cleaned != candidate {
				continue // provider keys must not escape the configured namespace
			}
			out = append(out, RemoteEntry{Path: candidate, Name: path.Base(candidate), Kind: "file", Size: item.Size, UpdatedAt: item.Modified})
		}
		for _, item := range page.Prefixes {
			key, err := url.PathUnescape(item.Prefix)
			if err != nil || !strings.HasPrefix(key, s.prefix) {
				continue
			}
			rel := strings.TrimPrefix(key, s.prefix)
			if rel == "" {
				continue
			}
			candidate := "/" + strings.TrimSuffix(rel, "/")
			if cleaned, err := CleanRemotePath(candidate); err != nil || cleaned != candidate {
				continue
			}
			out = append(out, RemoteEntry{Path: candidate, Name: path.Base(candidate), Kind: "folder"})
		}
		if len(out) > limit {
			return nil, errors.New("S3 directory exceeds maximum entry count")
		}
		if !page.Truncated {
			break
		}
		if page.NextToken == "" || page.NextToken == continuation {
			return nil, errors.New("S3 pagination did not progress")
		}
		continuation = page.NextToken
	}
	return out, nil
}
func (s *RemoteS3) List(ctx context.Context, p string) ([]RemoteEntry, error) {
	key, err := s.key(p)
	if err != nil {
		return nil, err
	}
	if key != "" && !strings.HasSuffix(key, "/") {
		key += "/"
	}
	rows, err := s.listRaw(ctx, key, "/", maxS3DirectoryEntries)
	if err != nil {
		return nil, err
	}
	return rows, nil
}
func (s *RemoteS3) Stat(ctx context.Context, p string) (RemoteEntry, error) {
	clean, err := CleanRemotePath(p)
	if err != nil {
		return RemoteEntry{}, err
	}
	if clean == "/" {
		return RemoteEntry{Path: "/", Name: "/", Kind: "folder"}, nil
	}
	key, _ := s.key(clean)
	resp, err := s.request(ctx, http.MethodHead, key, nil, nil, nil, 0, "")
	if err != nil {
		return RemoteEntry{}, err
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		resp.Body.Close()
		n, _ := strconv.ParseInt(resp.Header.Get("Content-Length"), 10, 64)
		return RemoteEntry{Path: clean, Name: path.Base(clean), Kind: "file", Size: n, UpdatedAt: resp.Header.Get("Last-Modified")}, nil
	}
	if resp.StatusCode != http.StatusNotFound {
		return RemoteEntry{}, s3ResponseError(resp)
	}
	resp.Body.Close()
	// An empty S3 directory is represented by a trailing-slash marker. A
	// populated directory might not have a marker, so check both cases.
	marker, err := s.request(ctx, http.MethodHead, key+"/", nil, nil, nil, 0, "")
	if err != nil {
		return RemoteEntry{}, err
	}
	if marker.StatusCode >= 200 && marker.StatusCode < 300 {
		marker.Body.Close()
		return RemoteEntry{Path: clean, Name: path.Base(clean), Kind: "folder"}, nil
	}
	if marker.StatusCode != http.StatusNotFound {
		return RemoteEntry{}, s3ResponseError(marker)
	}
	marker.Body.Close()
	found, err := s.prefixExists(ctx, key+"/")
	if err != nil {
		return RemoteEntry{}, err
	}
	if found {
		return RemoteEntry{Path: clean, Name: path.Base(clean), Kind: "folder"}, nil
	}
	return RemoteEntry{}, ErrRemoteNotFound
}

// prefixExists is a cheap bound-limited query and does not enumerate an
// entire folder just to establish that it exists.
func (s *RemoteS3) prefixExists(ctx context.Context, prefix string) (bool, error) {
	q := url.Values{"list-type": {"2"}, "prefix": {prefix}, "max-keys": {"1"}}
	resp, err := s.request(ctx, http.MethodGet, "", q, nil, nil, 0, "")
	if err != nil {
		return false, err
	}
	if resp.StatusCode != http.StatusOK {
		return false, s3ResponseError(resp)
	}
	var result s3ListResult
	err = xml.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result)
	resp.Body.Close()
	if err != nil {
		return false, err
	}
	return len(result.Contents) > 0 || len(result.Prefixes) > 0, nil
}

func (s *RemoteS3) Open(ctx context.Context, p string) (io.ReadCloser, error) {
	key, err := s.key(p)
	if err != nil {
		return nil, err
	}
	if key == s.prefix {
		return nil, errors.New("cannot open S3 root")
	}
	resp, err := s.request(ctx, http.MethodGet, key, nil, nil, nil, 0, "")
	if err != nil {
		return nil, err
	}
	if err = s3CheckResponse(resp); err != nil {
		return nil, err
	}
	return resp.Body, nil
}
func (s *RemoteS3) Write(ctx context.Context, p string, r io.Reader, size int64, overwrite bool) error {
	key, err := s.key(p)
	if err != nil {
		return err
	}
	if key == s.prefix || size < 0 {
		return errors.New("invalid S3 upload")
	}
	// The canonical Nelvi transfer handler already supplies a seekable staging
	// file. Hash it in place rather than storing a second 512 MiB upload copy.
	var upload io.Reader
	var digest string
	if seeker, ok := r.(io.ReadSeeker); ok {
		hasher := sha256.New()
		if _, err := io.CopyN(hasher, seeker, size); err != nil {
			return err
		}
		if _, err := seeker.Seek(0, io.SeekStart); err != nil {
			return err
		}
		digest = hex.EncodeToString(hasher.Sum(nil))
		upload = seeker
	} else {
		f, err := os.CreateTemp("", "nelvi-s3-upload-*")
		if err != nil {
			return err
		}
		defer func() { f.Close(); os.Remove(f.Name()) }()
		hasher := sha256.New()
		if _, err = io.CopyN(io.MultiWriter(f, hasher), r, size); err != nil {
			return err
		}
		if _, err = f.Seek(0, io.SeekStart); err != nil {
			return err
		}
		digest = hex.EncodeToString(hasher.Sum(nil))
		upload = f
	}
	headers := map[string]string{"Content-Type": "application/octet-stream"}
	if !overwrite {
		headers["If-None-Match"] = "*"
	}
	resp, err := s.request(ctx, http.MethodPut, key, nil, headers, upload, size, digest)
	if err != nil {
		return err
	}
	if err = s3CheckResponse(resp); err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}
func (s *RemoteS3) Mkdir(ctx context.Context, p string) error {
	key, err := s.key(p)
	if err != nil {
		return err
	}
	if key == s.prefix {
		return errors.New("cannot create S3 root")
	}
	if !strings.HasSuffix(key, "/") {
		key += "/"
	}
	resp, err := s.request(ctx, http.MethodPut, key, nil, map[string]string{"If-None-Match": "*"}, nil, 0, "")
	if err != nil {
		return err
	}
	if err = s3CheckResponse(resp); err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}
func (s *RemoteS3) Remove(ctx context.Context, p string) error {
	clean, err := CleanRemotePath(p)
	if err != nil {
		return err
	}
	if clean == "/" {
		return errors.New("cannot remove S3 root")
	}
	item, err := s.Stat(ctx, clean)
	if err != nil {
		return err
	}
	key, _ := s.key(clean)
	if item.Kind == "folder" {
		rows, err := s.listRaw(ctx, key+"/", "", 2)
		if err != nil {
			return err
		}
		if len(rows) > 0 {
			return ErrRemoteConflict
		}
		key += "/"
	}
	resp, err := s.request(ctx, http.MethodDelete, key, nil, nil, nil, 0, "")
	if err != nil {
		return err
	}
	if err = s3CheckResponse(resp); err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}
func (s *RemoteS3) Move(ctx context.Context, from, to string) error {
	src, err := s.key(from)
	if err != nil {
		return err
	}
	dst, err := s.key(to)
	if err != nil {
		return err
	}
	if src == s.prefix || dst == s.prefix || src == dst {
		return errors.New("invalid S3 move")
	}
	item, err := s.Stat(ctx, from)
	if err != nil {
		return err
	}
	if item.Kind == "folder" {
		return errors.New("S3 folders with contents cannot be moved directly")
	}
	if _, err = s.Stat(ctx, to); err == nil {
		return ErrRemoteConflict
	} else if !errors.Is(err, ErrRemoteNotFound) {
		return err
	}
	// Copying does not change the source until the destination has been committed.
	resp, err := s.request(ctx, http.MethodPut, dst, nil, map[string]string{"x-amz-copy-source": "/" + s.bucket + "/" + s3EscapePath(src), "If-None-Match": "*"}, nil, 0, "")
	if err != nil {
		return err
	}
	if err = s3CheckResponse(resp); err != nil {
		return err
	}
	resp.Body.Close()
	resp, err = s.request(ctx, http.MethodDelete, src, nil, nil, nil, 0, "")
	if err != nil {
		return err
	}
	if err = s3CheckResponse(resp); err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}
func (s *RemoteS3) Probe(ctx context.Context) error {
	q := url.Values{"list-type": {"2"}, "max-keys": {"1"}, "prefix": {s.prefix}}
	resp, err := s.request(ctx, http.MethodGet, "", q, nil, nil, 0, "")
	if err != nil {
		return err
	}
	if err = s3CheckResponse(resp); err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

var _ RemoteFilesystem = (*RemoteS3)(nil)
