package filestore

// WebDAV is a direct HTTPS client. It does not mount a host filesystem or
// reinterpret the existing content-addressed Nelvi BlobStore.
import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
)

type RemoteEntry struct {
	Path      string `json:"path"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Size      int64  `json:"size"`
	UpdatedAt string `json:"updatedAt,omitempty"`
}

type RemoteFilesystem interface {
	List(context.Context, string) ([]RemoteEntry, error)
	Stat(context.Context, string) (RemoteEntry, error)
	Open(context.Context, string) (io.ReadCloser, error)
	Write(context.Context, string, io.Reader, int64, bool) error
	Mkdir(context.Context, string) error
	Remove(context.Context, string) error
	Move(context.Context, string, string) error
	Probe(context.Context) error
}

var ErrRemoteNotFound = errors.New("remote item not found")
var ErrRemoteConflict = errors.New("remote item already exists")

// CleanRemotePath rejects traversal rather than silently rewriting it. Paths
// are always relative to the configured storage-source root.
func CleanRemotePath(raw string) (string, error) {
	if raw == "" {
		return "/", nil
	}
	if len(raw) > 2048 || strings.ContainsAny(raw, "\\\x00\r\n") {
		return "", errors.New("invalid remote path")
	}
	for _, part := range strings.Split(raw, "/") {
		if part == ".." || part == "." {
			return "", errors.New("remote path traversal")
		}
	}
	if !strings.HasPrefix(raw, "/") {
		return "", errors.New("remote path must be absolute")
	}
	return path.Clean(raw), nil
}

type WebDAV struct {
	base     *url.URL
	root     string
	username string
	password string
	token    string
	client   *http.Client
}

// NewWebDAV never accepts insecure transport, URL-embedded credentials or
// redirects. All connection attempts also reject loopback, link-local and
// unspecified addresses to keep tenant storage configuration away from host
// metadata services and local daemon APIs.
func NewWebDAV(endpoint, root, username, password, token string) (*WebDAV, error) {
	u, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return nil, errors.New("WebDAV requires an HTTPS endpoint without credentials, query or fragment")
	}
	if err := checkStorageHostname(u.Hostname()); err != nil {
		return nil, err
	}
	root, err = CleanRemotePath(root)
	if err != nil {
		return nil, err
	}
	// Storage transports share the same DNS-rebinding and redirect protection.
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return &WebDAV{base: u, root: root, username: username, password: password, token: token,
		client: newRemoteStorageHTTPClient()}, nil
}

func checkStorageHostname(h string) error {
	h = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(h), "."))
	if h == "" || h == "localhost" || strings.HasSuffix(h, ".localhost") || h == "metadata.google.internal" {
		return errors.New("storage endpoint is a prohibited host")
	}
	if ip := net.ParseIP(h); ip != nil {
		return checkStorageIP(ip)
	}
	return nil
}
func checkStorageIP(ip net.IP) error {
	if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() || ip.Equal(net.ParseIP("169.254.169.254")) {
		return errors.New("storage endpoint address is prohibited")
	}
	return nil
}
func (c *WebDAV) location(relative string) (string, error) {
	p, err := CleanRemotePath(relative)
	if err != nil {
		return "", err
	}
	root := strings.Trim(c.root, "/")
	segments := []string{}
	for _, s := range strings.Split(strings.Trim(root+"/"+strings.TrimPrefix(p, "/"), "/"), "/") {
		if s != "" {
			segments = append(segments, url.PathEscape(s))
		}
	}
	base := strings.TrimSuffix(c.base.String(), "/")
	if len(segments) == 0 {
		return base + "/", nil
	}
	return base + "/" + strings.Join(segments, "/"), nil
}
func (c *WebDAV) request(ctx context.Context, method, relative string, body io.Reader, extra map[string]string) (*http.Response, error) {
	target, err := c.location(relative)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	} else if c.username != "" {
		req.SetBasicAuth(c.username, c.password)
	}
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	return c.client.Do(req)
}
func remoteStatus(resp *http.Response) error {
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNotFound:
		return ErrRemoteNotFound
	case http.StatusConflict, http.StatusPreconditionFailed:
		return ErrRemoteConflict
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("remote storage request failed (HTTP %d)", resp.StatusCode)
	}
	return nil
}

type davMultiStatus struct {
	Responses []davResponse `xml:"response"`
}
type davResponse struct {
	Href     string `xml:"href"`
	Propstat []struct {
		Prop struct {
			Type struct {
				Collection *struct{} `xml:"collection"`
			} `xml:"resourcetype"`
			Size     string `xml:"getcontentlength"`
			Modified string `xml:"getlastmodified"`
		} `xml:"prop"`
	} `xml:"propstat"`
}

func (c *WebDAV) entries(ctx context.Context, relative string, depth int) ([]RemoteEntry, error) {
	p, err := CleanRemotePath(relative)
	if err != nil {
		return nil, err
	}
	resp, err := c.request(ctx, "PROPFIND", p, strings.NewReader(`<?xml version="1.0"?><d:propfind xmlns:d="DAV:"><d:allprop/></d:propfind>`), map[string]string{"Depth": strconv.Itoa(depth), "Content-Type": "application/xml"})
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 207 {
		return nil, remoteStatus(resp)
	}
	defer resp.Body.Close()
	var decoded davMultiStatus
	if err = xml.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&decoded); err != nil {
		return nil, err
	}
	target, _ := c.location(p)
	targetURL, _ := url.Parse(target)
	rootPrefix := strings.TrimSuffix(targetURL.EscapedPath(), "/")
	out := []RemoteEntry{}
	for _, e := range decoded.Responses {
		href, err := url.Parse(e.Href)
		if err != nil {
			continue
		}
		if href.IsAbs() && (href.Scheme != targetURL.Scheme || !strings.EqualFold(href.Host, targetURL.Host)) {
			continue
		}
		if strings.Contains(strings.ToLower(href.EscapedPath()), "%2f") {
			continue
		}
		// Compare URL-decoded paths, never use the remote server's href as an
		// arbitrary URL, and ignore collection entries outside the requested dir.
		requestPath := strings.TrimSuffix(targetURL.Path, "/")
		entryPath := strings.TrimSuffix(href.Path, "/")
		if entryPath != requestPath && !(depth == 1 && strings.HasPrefix(entryPath, requestPath+"/") && !strings.Contains(strings.TrimPrefix(entryPath, requestPath+"/"), "/")) {
			continue
		}
		if entryPath == requestPath && depth == 1 {
			continue
		}
		if !strings.HasPrefix(href.EscapedPath(), strings.TrimSuffix(rootPrefix, "/")) && entryPath != requestPath {
			continue
		}
		name := path.Base(entryPath)
		if entryPath == requestPath {
			name = path.Base(p)
		}
		if name == "." || name == "/" {
			name = ""
		}
		entry := RemoteEntry{Path: path.Join(p, name), Name: name, Kind: "file"}
		if entry.Path == "." {
			entry.Path = "/"
		}
		if entryPath == requestPath {
			entry.Path = p
		}
		if len(e.Propstat) > 0 {
			props := e.Propstat[0].Prop
			if props.Type.Collection != nil {
				entry.Kind = "folder"
			}
			entry.Size, _ = strconv.ParseInt(props.Size, 10, 64)
			if t, err := http.ParseTime(props.Modified); err == nil {
				entry.UpdatedAt = t.UTC().Format(time.RFC3339)
			}
		}
		out = append(out, entry)
	}
	if depth == 0 && len(out) == 0 {
		return nil, ErrRemoteNotFound
	}
	return out, nil
}
func (c *WebDAV) List(ctx context.Context, p string) ([]RemoteEntry, error) {
	return c.entries(ctx, p, 1)
}
func (c *WebDAV) Stat(ctx context.Context, p string) (RemoteEntry, error) {
	rows, err := c.entries(ctx, p, 0)
	if err != nil {
		return RemoteEntry{}, err
	}
	return rows[0], nil
}
func (c *WebDAV) Open(ctx context.Context, p string) (io.ReadCloser, error) {
	resp, err := c.request(ctx, http.MethodGet, p, nil, nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, remoteStatus(resp)
	}
	return resp.Body, nil
}
func (c *WebDAV) Write(ctx context.Context, p string, r io.Reader, size int64, overwrite bool) error {
	if p == "/" || size < 0 {
		return errors.New("invalid storage upload")
	}
	target, err := c.location(p)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, target, r)
	if err != nil {
		return err
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", "application/octet-stream")
	if !overwrite {
		req.Header.Set("If-None-Match", "*")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	} else if c.username != "" {
		req.SetBasicAuth(c.username, c.password)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	return remoteStatus(resp)
}
func (c *WebDAV) Mkdir(ctx context.Context, p string) error {
	if p == "/" {
		return errors.New("cannot create storage root")
	}
	resp, err := c.request(ctx, "MKCOL", p, nil, nil)
	if err != nil {
		return err
	}
	return remoteStatus(resp)
}
func (c *WebDAV) Remove(ctx context.Context, p string) error {
	if p == "/" {
		return errors.New("cannot delete storage root")
	}
	resp, err := c.request(ctx, http.MethodDelete, p, nil, nil)
	if err != nil {
		return err
	}
	return remoteStatus(resp)
}
func (c *WebDAV) Move(ctx context.Context, from, to string) error {
	if from == "/" || to == "/" {
		return errors.New("cannot move storage root")
	}
	destination, err := c.location(to)
	if err != nil {
		return err
	}
	resp, err := c.request(ctx, "MOVE", from, nil, map[string]string{"Destination": destination, "Overwrite": "F"})
	if err != nil {
		return err
	}
	return remoteStatus(resp)
}
func (c *WebDAV) Probe(ctx context.Context) error { _, err := c.Stat(ctx, "/"); return err }
