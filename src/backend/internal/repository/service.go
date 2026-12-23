package repository

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const stateVersion = 1
const maxIndexBytes = 2 << 20

type Source struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Provider    string         `json:"provider"`
	URL         string         `json:"url,omitempty"`
	Enabled     bool           `json:"enabled"`
	Builtin     bool           `json:"builtin"`
	TrustMode   string         `json:"trustMode,omitempty"`
	TrustedKeys []PublisherKey `json:"trustedKeys,omitempty"`
	LastRefresh string         `json:"lastRefresh,omitempty"`
	LastAttempt string         `json:"lastAttempt,omitempty"`
	Error       string         `json:"error,omitempty"`
}
type Entry struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Description  string   `json:"description,omitempty"`
	Version      string   `json:"version"`
	Kind         string   `json:"kind"`
	ArtifactURL  string   `json:"artifactUrl,omitempty"`
	RepositoryID string   `json:"repositoryId,omitempty"`
	Publisher    string   `json:"publisher,omitempty"`
	SHA256       string   `json:"sha256,omitempty"`
	IconURL      string   `json:"iconUrl,omitempty"`
	Screenshots  []string `json:"screenshots,omitempty"`
	Categories   []string `json:"categories,omitempty"`
	ReleaseNotes string   `json:"releaseNotes,omitempty"`
}
type Index struct {
	Schema  string  `json:"schema"`
	Name    string  `json:"name,omitempty"`
	Entries []Entry `json:"entries"`
}
type state struct {
	Version                   int                `json:"version"`
	Sources                   []Source           `json:"sources"`
	Cached                    map[string][]Entry `json:"cached"`
	LocalPublisherKeys        []PublisherKey     `json:"localPublisherKeys,omitempty"`
	RevokedLocalPublisherKeys []PublisherKey     `json:"revokedLocalPublisherKeys,omitempty"`
}
type Service struct {
	mu     sync.Mutex
	path   string
	client *http.Client
	st     state
}

func New(root string) (*Service, error) {
	if strings.TrimSpace(root) == "" {
		return nil, errors.New("repository root required")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	s := &Service{path: filepath.Join(root, "repositories.json"), client: &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many repository HTTPS redirects")
			}
			return validRemote(req.URL.String())
		},
	}, st: state{Version: stateVersion, Cached: map[string][]Entry{}}}
	if err := s.load(); err != nil {
		return nil, err
	}
	s.ensureDefault()
	return s, nil
}
func (s *Service) ensureDefault() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, x := range s.st.Sources {
		if x.ID == "nelvi-default" {
			return
		}
	}
	s.st.Sources = append(s.st.Sources, Source{ID: "nelvi-default", Name: "Nelvi Default", Provider: "builtin", Enabled: true, Builtin: true})
	s.st.Cached["nelvi-default"] = []Entry{}
	_ = s.saveLocked()
}
func (s *Service) load() error {
	raw, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err = json.Unmarshal(raw, &s.st); err != nil {
		return err
	}
	if s.st.Cached == nil {
		s.st.Cached = map[string][]Entry{}
	}
	// Sources created before RC10.41 had no trust policy. Retain their
	// legacy behavior visibly; newly added sources are strict by default.
	for i := range s.st.Sources {
		if !s.st.Sources[i].Builtin && s.st.Sources[i].TrustMode == "" {
			s.st.Sources[i].TrustMode = TrustLegacy
		}
	}
	return nil
}
func (s *Service) saveLocked() error {
	raw, err := json.MarshalIndent(s.st, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err = os.WriteFile(tmp, raw, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}
func (s *Service) Sources() []Source {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := append([]Source(nil), s.st.Sources...)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
func (s *Service) Catalog() []Entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Keep all published releases in the cache, but expose only the latest
	// SemVer for each stable package ID. Old versions are not offered as updates.
	var out []Entry
	for _, src := range s.st.Sources {
		if !src.Enabled {
			continue
		}
		latest := map[string]Entry{}
		for _, e := range s.st.Cached[src.ID] {
			key := e.ID + "|" + e.Kind
			old, found := latest[key]
			if !found {
				latest[key] = e
				continue
			}
			if cmp, err := CompareVersions(e.Version, old.Version); err == nil && cmp > 0 {
				latest[key] = e
			}
		}
		for _, e := range latest {
			e.RepositoryID = src.ID
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
func validRemote(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
		return errors.New("repository URL must be an absolute HTTPS URL")
	}
	return nil
}
func (s *Service) Add(name, rawURL string) (Source, error) {
	if err := validRemote(rawURL); err != nil {
		return Source{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	id := fmt.Sprintf("repo-%d", time.Now().UnixNano())
	src := Source{ID: id, Name: strings.TrimSpace(name), Provider: "http-index", URL: strings.TrimSpace(rawURL), Enabled: true, TrustMode: TrustRequired}
	if src.Name == "" {
		src.Name = id
	}
	s.st.Sources = append(s.st.Sources, src)
	s.st.Cached[id] = []Entry{}
	return src, s.saveLocked()
}
func (s *Service) Remove(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, x := range s.st.Sources {
		if x.ID == id {
			if x.Builtin {
				return errors.New("builtin repository cannot be removed")
			}
			s.st.Sources = append(s.st.Sources[:i], s.st.Sources[i+1:]...)
			delete(s.st.Cached, id)
			return s.saveLocked()
		}
	}
	return errors.New("repository not found")
}
func (s *Service) Refresh(id string) (Source, error) {
	return s.RefreshContext(context.Background(), id)
}

// RefreshContext allows automatic sync to cancel its HTTP request on shutdown.
func (s *Service) RefreshContext(ctx context.Context, id string) (Source, error) {
	s.mu.Lock()
	var src Source
	found := false
	for _, x := range s.st.Sources {
		if x.ID == id {
			src = x
			found = true
			break
		}
	}
	s.mu.Unlock()
	if !found {
		return Source{}, errors.New("repository not found")
	}
	if src.Builtin {
		return src, nil
	}
	if !src.Enabled {
		return src, errors.New("repository is disabled")
	}
	if err := validRemote(src.URL); err != nil {
		return src, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src.URL, nil)
	if err != nil {
		return s.markError(id, err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return src, ctx.Err()
		}
		return s.markError(id, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return s.markError(id, fmt.Errorf("repository returned HTTP %d", resp.StatusCode))
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxIndexBytes+1))
	if err != nil {
		return s.markError(id, err)
	}
	if len(raw) > maxIndexBytes {
		return s.markError(id, errors.New("repository index too large"))
	}
	var index Index
	if err = json.Unmarshal(raw, &index); err != nil {
		return s.markError(id, err)
	}
	if index.Schema != "nelvi.repository/v1" {
		return s.markError(id, errors.New("unsupported repository schema"))
	}
	seen := map[string]bool{}
	kinds := map[string]string{}
	for i := range index.Entries {
		e := &index.Entries[i]
		if e.ID == "" || e.Name == "" || e.Version == "" || e.Kind == "" {
			return s.markError(id, errors.New("repository entry is incomplete"))
		}
		if e.Kind != "app" && e.Kind != "service" && e.Kind != "addon" && e.Kind != "bundle" {
			return s.markError(id, fmt.Errorf("unsupported repository entry kind %q", e.Kind))
		}
		if _, err := parseVersion(e.Version); err != nil {
			return s.markError(id, err)
		}
		if oldKind, found := kinds[e.ID]; found && oldKind != e.Kind {
			return s.markError(id, fmt.Errorf("package %s declares multiple kinds", e.ID))
		}
		kinds[e.ID] = e.Kind
		key := e.ID + "|" + e.Version
		if seen[key] {
			return s.markError(id, fmt.Errorf("duplicate release %s at %s", e.ID, e.Version))
		}
		seen[key] = true
		if err := validRemote(e.ArtifactURL); err != nil {
			return s.markError(id, err)
		}
		if e.SHA256 != "" {
			if len(e.SHA256) != 64 {
				return s.markError(id, errors.New("invalid SHA-256 digest in repository entry"))
			}
			if _, err := hex.DecodeString(e.SHA256); err != nil {
				return s.markError(id, errors.New("invalid SHA-256 digest in repository entry"))
			}
		}
		if err := validateStoreMetadata(*e); err != nil {
			return s.markError(id, fmt.Errorf("package %s: %w", e.ID, err))
		}
		e.RepositoryID = id
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// A refresh may finish after an administrator removed the source. Never
	// reinsert its cache or write to a stale slice position.
	for i := range s.st.Sources {
		if s.st.Sources[i].ID == id && s.st.Sources[i].URL == src.URL {
			s.st.Cached[id] = index.Entries
			s.st.Sources[i].LastRefresh = time.Now().UTC().Format(time.RFC3339)
			s.st.Sources[i].LastAttempt = s.st.Sources[i].LastRefresh
			s.st.Sources[i].Error = ""
			src = s.st.Sources[i]
			return src, s.saveLocked()
		}
	}
	return Source{}, errors.New("repository removed or changed during refresh")
}
func (s *Service) markError(id string, cause error) (Source, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.st.Sources {
		if s.st.Sources[i].ID == id {
			s.st.Sources[i].Error = cause.Error()
			s.st.Sources[i].LastAttempt = time.Now().UTC().Format(time.RFC3339)
			_ = s.saveLocked()
			return s.st.Sources[i], cause
		}
	}
	return Source{}, cause
}
func (s *Service) Entry(repoID, entryID string) (Entry, bool) {
	for _, e := range s.Catalog() {
		if e.RepositoryID == repoID && e.ID == entryID {
			return e, true
		}
	}
	return Entry{}, false
}

func (s *Service) Download(entry Entry) (string, []byte, error) {
	if entry.ArtifactURL == "" {
		return "", nil, errors.New("catalog entry has no artifact URL")
	}
	if err := validRemote(entry.ArtifactURL); err != nil {
		return "", nil, err
	}
	resp, err := s.client.Get(entry.ArtifactURL)
	if err != nil {
		return "", nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", nil, fmt.Errorf("artifact returned HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (64<<20)+1))
	if err != nil {
		return "", nil, err
	}
	if len(raw) > 64<<20 {
		return "", nil, errors.New("repository artifact too large")
	}
	if entry.SHA256 != "" {
		h := sha256.Sum256(raw)
		if !strings.EqualFold(hex.EncodeToString(h[:]), entry.SHA256) {
			return "", nil, errors.New("repository artifact SHA-256 mismatch")
		}
	}
	u, _ := url.Parse(entry.ArtifactURL)
	name := filepath.Base(u.Path)
	if name == "" || name == "." || name == "/" {
		name = entry.ID
	}
	return name, raw, nil
}
