//go:build nelvi_native_lab

package update

// The test adapter supplies a synthetic, isolated Firefox fixture. The real
// Runtime remains the sole authority for index signatures, dependency choice,
// archive verification, installation, root publication and session lifecycle.
// Host-side HTTPS fixture acquisition is intentionally NOT Gateway acceptance.
import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/services/native-runtime/sandbox"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

const labAlpine = "https://dl-cdn.alpinelinux.org/alpine/v3.22/"
const labApp = "org.example.native-firefox"
const labMaxInput int64 = 1 << 30

var errLabRuntimeDependencies = errors.New("Firefox revision lacks current graphical runtime dependencies")
var labPkg = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9+_.-]{0,127}$`)
var labVersion = regexp.MustCompile(`^[0-9][A-Za-z0-9+_.-]{0,127}$`)
var labKeyName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9@_.-]{0,127}\.rsa\.pub$`)

type labBudget struct{ Bytes, Inodes uint64 }

// Wire adapter to the existing private manager contract (same shape as the
// Controller's nativeV2InstallRequest). No new installer or request endpoint.
type labInstallRequest struct {
	Job                                             string
	Plan                                            sandbox.APKRevisionPlan
	Revision                                        string
	Artifact, Base, App, Architecture, Distribution string
	ApprovedKeys                                    map[string][]sandbox.APKKey
	Limits                                          sandbox.Limits
	MaxInput, MaxDB                                 int64
	Budget                                          labBudget
}
type labSelected struct {
	Repository, Name, Version, Architecture, Checksum string
	Size                                              int64
}
type labSelection struct {
	Snapshot string
	Packages []labSelected
}
type labPublication struct {
	Version              int
	Revision, RootDigest string
	Budget               labBudget
}
type labInstallReceipt struct {
	Image, Fixture string
	Request        labInstallRequest
	Publication    labPublication
}
type labSnapshot struct {
	Artifact, Architecture string
	Repositories           []sandbox.APKRepository
}
type labResolveReceipt struct {
	PlanDigest string
	Selection  labSelection
}
type labDownloadReceipt struct {
	SnapshotDigest string
	Packages       []sandbox.APKPackage
}
type labExecution struct {
	GraphicsProtocol  string                   `json:"graphicsProtocol,omitempty"`
	Identity          sandbox.ProviderIdentity `json:"identity"`
	Revision          string                   `json:"revision"`
	Plan              sandbox.APKRevisionPlan  `json:"plan"`
	Args              []string                 `json:"args"`
	Limits            sandbox.Limits           `json:"limits"`
	PersistentProfile bool                     `json:"persistentProfile"`
	PublicInternet    bool                     `json:"publicInternet"`
}
type labObservation struct {
	GatewayAttached bool                                                                                    `json:"gatewayAttached"`
	GatewaySocket   *struct{ Device, Inode uint64 }                                                         `json:"gatewaySocket"`
	Found           bool                                                                                    `json:"found"`
	Identity        sandbox.ProviderIdentity                                                                `json:"identity"`
	Display         *sandbox.DisplaySize                                                                    `json:"display,omitempty"`
	Sample          *struct{ MemoryBytes, MemoryLimitBytes, Tasks, IntervalUsec, CPUUsageDeltaUsec uint64 } `json:"sample"`
	Status          struct {
		Binding                                        struct{ Session, App, Revision string }
		Phase, Reason                                  string
		GraphicsProtocol                               string
		ProcessStarted, GraphicsReady, CleanupComplete bool
		Diagnostic                                     json.RawMessage
		Resources                                      map[string]string
		Exit                                           *struct{ Code, Signal int }
	} `json:"status"`
}

func labRandom(n int) (string, error) {
	b := make([]byte, n)
	_, e := rand.Read(b)
	return fmt.Sprintf("%x", b), e
}
func labInstallLimits() sandbox.Limits {
	return sandbox.Limits{Memory: 1 << 30, CPUQuota: 50000, CPUPeriod: 100000, Tasks: 64, ReadBPS: 32 << 20, WriteBPS: 32 << 20}
}

// Native Lab uses manager-selected CPU and RAM allocation, without independent quotas.
func labAppLimits() sandbox.Limits { return sandbox.Limits{} }
func (l *nativeLab) writeJSON(name string, v any) error {
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(l.dir, ".receipt-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(b); e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	return os.Rename(f.Name(), filepath.Join(l.dir, name))
}
func (l *nativeLab) readJSON(name string, v any) error {
	p := filepath.Join(l.dir, name)
	st, e := os.Lstat(p)
	if e != nil {
		return e
	}
	if !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || st.Size() > 2<<20 {
		return errors.New("unsafe lab receipt")
	}
	b, e := hostpath.SafeFile(p)
	if e != nil {
		return e
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if e = d.Decode(v); e != nil {
		return e
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("extra lab receipt data")
	}
	return nil
}
func (l *nativeLab) blobDir() (string, error) {
	dir := filepath.Join(l.dir, "blobs")
	if e := os.MkdirAll(dir, 0700); e != nil {
		return "", e
	}
	if e := hostpath.NoSymlinkPath(dir); e != nil {
		return "", e
	}
	st, e := os.Stat(dir)
	if e != nil || !st.IsDir() || st.Mode().Perm() != 0700 {
		return "", errors.New("lab blob store not private")
	}
	return dir, nil
}
func (l *nativeLab) blob(id string) (*os.File, int64, error) {
	if !labHash.MatchString(id) {
		return nil, 0, errors.New("invalid blob digest")
	}
	dir, e := l.blobDir()
	if e != nil {
		return nil, 0, e
	}
	p := filepath.Join(dir, id)
	st, e := os.Lstat(p)
	if e != nil {
		return nil, 0, e
	}
	if !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || st.Size() <= 0 || st.Size() > labMaxInput {
		return nil, 0, errors.New("unsafe cached blob")
	}
	f, e := os.Open(p)
	if e != nil {
		return nil, 0, e
	}
	cur, e := f.Stat()
	if e != nil || !os.SameFile(st, cur) {
		f.Close()
		return nil, 0, errors.New("cached blob changed")
	}
	h := sha256.New()
	n, e := io.Copy(h, io.LimitReader(f, st.Size()+1))
	if e != nil || n != st.Size() || fmt.Sprintf("%x", h.Sum(nil)) != id {
		f.Close()
		return nil, 0, errors.New("cached blob digest mismatch")
	}
	if _, e = f.Seek(0, 0); e != nil {
		f.Close()
		return nil, 0, e
	}
	return f, n, nil
}
func (l *nativeLab) cacheBlob(r io.Reader, limit, exact int64) (string, int64, error) {
	if limit <= 0 || limit > labMaxInput || exact > limit {
		return "", 0, errors.New("lab input budget exceeded")
	}
	dir, e := l.blobDir()
	if e != nil {
		return "", 0, e
	}
	f, e := os.CreateTemp(dir, ".download-")
	if e != nil {
		return "", 0, e
	}
	defer os.Remove(f.Name())
	h := sha256.New()
	n, e := io.Copy(io.MultiWriter(f, h), io.LimitReader(r, limit+1))
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil || ce != nil || n <= 0 || n > limit {
		return "", 0, errors.New("lab input size or read mismatch")
	}
	if exact > 0 && n != exact {
		return "", 0, sandbox.ErrAPKIndexSize
	}
	id := fmt.Sprintf("%x", h.Sum(nil))
	p := filepath.Join(dir, id)
	if old, _, e := l.blob(id); e == nil {
		old.Close()
		return id, n, nil
	} else if !os.IsNotExist(e) {
		return "", 0, e
	}
	// Retain verified inputs across iterations, but bound the persistent cache.
	entries, e := os.ReadDir(dir)
	if e != nil {
		return "", 0, e
	}
	remaining := int64(4<<30) - n
	for _, entry := range entries {
		if !labHash.MatchString(entry.Name()) {
			continue
		}
		st, e := entry.Info()
		if e != nil || !st.Mode().IsRegular() || st.Size() > remaining {
			return "", 0, errors.New("lab cache budget exhausted or unsafe cache entry")
		}
		remaining -= st.Size()
	}
	if e = os.Rename(f.Name(), p); e != nil {
		return "", 0, e
	}
	return id, n, nil
}
func (l *nativeLab) download(ctx context.Context, repo, arch, name string, limit, exact int64) (string, int64, error) {
	// No caller-supplied URLs, redirects, proxy configuration or TLS downgrade.
	if (repo != "main" && repo != "community") || (arch != "x86_64" && arch != "aarch64") || !labPkg.MatchString(name) {
		return "", 0, errors.New("invalid fixture repository request")
	}
	base, _ := url.Parse(labAlpine)
	u := base.JoinPath(repo, arch, name)
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	req, e := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if e != nil {
		return "", 0, e
	}
	tr := &http.Transport{DisableCompression: true, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 20 * time.Second}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, e := client.Do(req)
	if e != nil {
		return "", 0, e
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Encoding") != "" {
		return "", 0, fmt.Errorf("fixture download %s/%s: HTTP %d", repo, name, resp.StatusCode)
	}
	return l.cacheBlob(resp.Body, limit, exact)
}
func (l *nativeLab) fixture(c labContainer, im labImage, refresh bool) (labInstallRequest, error) {
	var p labInstallRequest
	raw, e := hostpath.SafeFile(filepath.Join(l.root, "ndk/internal/llmkit/content/examples/native-firefox-v2/app.json"))
	if e != nil {
		return p, e
	}
	// This is the explicitly selected example fixture, not a signed NAPP or a
	// Core grant. Never ingest arbitrary manifest-controlled repositories.
	var mf struct {
		ID            string
		NativeInstall struct {
			Distribution                     string
			Repositories, Packages, Launcher []string
		}
	}
	if e = json.Unmarshal(raw, &mf); e != nil || mf.ID != labApp || mf.NativeInstall.Distribution != "alpine:3.22" || !slices.Equal(mf.NativeInstall.Repositories, []string{"main", "community"}) || !slices.Equal(mf.NativeInstall.Packages, []string{"firefox"}) || !slices.Equal(mf.NativeInstall.Launcher, []string{"/usr/bin/firefox"}) {
		return p, errors.New("Firefox lab fixture contract changed")
	}
	artifact := labDigest(raw)
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[l.arch]
	base := strings.TrimPrefix(im.ID, "sha256:")
	if !labHash.MatchString(base) {
		return p, errors.New("invalid lab image ID")
	}
	keyRaw, e := l.peer(c, nil, "keys")
	if e != nil {
		return p, e
	}
	var keys map[string][]byte
	if e = json.Unmarshal(keyRaw, &keys); e != nil || len(keys) == 0 || len(keys) > 64 {
		return p, errors.New("invalid lab trust bundle")
	}
	approved := []sandbox.APKKey{}
	for name, raw := range keys {
		if !labKeyName.MatchString(name) || len(raw) == 0 || len(raw) > 8192 {
			return p, errors.New("invalid lab trust key")
		}
		id, _, e := l.cacheBlob(bytes.NewReader(raw), 8192, int64(len(raw)))
		if e != nil {
			return p, e
		}
		approved = append(approved, sandbox.APKKey{Name: name, Digest: id})
	}
	sort.Slice(approved, func(i, j int) bool { return approved[i].Name < approved[j].Name })
	plan := sandbox.APKRevisionPlan{App: labApp, ArtifactDigest: artifact, Architecture: arch, Distribution: "alpine:3.22", RuntimeBaseDigest: base, RequestedPackages: mf.NativeInstall.Packages, Launcher: mf.NativeInstall.Launcher}
	var snap labSnapshot
	reuse := false
	if !refresh {
		e = l.readJSON("firefox-snapshot.json", &snap)
		if e == nil && snap.Artifact == artifact && snap.Architecture == arch && len(snap.Repositories) == 2 {
			reuse = true
			for i, r := range snap.Repositories {
				if r.ID != mf.NativeInstall.Repositories[i] || !slices.Equal(r.Keys, approved) {
					reuse = false
					break
				}
				f, _, err := l.blob(r.IndexDigest)
				if err != nil {
					reuse = false
					break
				}
				f.Close()
			}
		} else if e != nil && !os.IsNotExist(e) {
			return p, e
		}
	}
	if reuse {
		plan.Repositories = snap.Repositories
		fmt.Fprintln(os.Stderr, "Reusing digest-pinned Alpine index snapshot")
	} else {
		for _, id := range mf.NativeInstall.Repositories {
			hash, _, e := l.download(l.ctx, id, arch, "APKINDEX.tar.gz", 64<<20, 0)
			if e != nil {
				return p, e
			}
			plan.Repositories = append(plan.Repositories, sandbox.APKRepository{ID: id, IndexDigest: hash, Keys: slices.Clone(approved)})
		}
		snap = labSnapshot{Artifact: artifact, Architecture: arch, Repositories: plan.Repositories}
		if e = l.writeJSON("firefox-snapshot.json", snap); e != nil {
			return p, e
		}
	}
	job, e := labRandom(16)
	if e != nil {
		return p, e
	}
	p = labInstallRequest{Job: "job-" + job, Plan: plan, Artifact: artifact, Base: base, App: labApp, Architecture: arch, Distribution: plan.Distribution, ApprovedKeys: map[string][]sandbox.APKKey{"main": approved, "community": approved}, Limits: labInstallLimits(), MaxInput: labMaxInput, MaxDB: 64 << 20, Budget: labBudget{4 << 30, 200000}}
	return p, nil
}
func (l *nativeLab) multipart(c labContainer, p labInstallRequest, resolve bool, out any) error {
	ids := map[string]bool{}
	for _, r := range p.Plan.Repositories {
		ids[r.IndexDigest] = true
		for _, k := range r.Keys {
			ids[k.Digest] = true
		}
	}
	if !resolve {
		for _, pkg := range p.Plan.Packages {
			ids[pkg.Digest] = true
		}
	}
	order := []string{}
	for id := range ids {
		order = append(order, id)
	}
	sort.Strings(order)
	if len(order) > 4096 {
		return errors.New("too many fixture blobs")
	}
	// Use a private, bounded stream staging file so a cancelled Docker exec
	// cannot leave a producer goroutine or an unverified partial request.
	f, e := os.CreateTemp(l.dir, ".multipart-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	defer f.Close()
	w := multipart.NewWriter(f)
	part, e := w.CreateFormField("request")
	if e != nil {
		return e
	}
	b, e := json.Marshal(p)
	if e != nil {
		return e
	}
	if _, e = part.Write(b); e != nil {
		return e
	}
	remaining := p.MaxInput
	for _, id := range order {
		src, n, e := l.blob(id)
		if e != nil {
			return e
		}
		if n > remaining {
			src.Close()
			return errors.New("cumulative fixture budget exceeded")
		}
		remaining -= n
		part, e = w.CreateFormField(id)
		if e == nil {
			_, e = io.Copy(part, src)
		}
		src.Close()
		if e != nil {
			return e
		}
	}
	if e = w.Close(); e != nil {
		return e
	}
	if _, e = f.Seek(0, 0); e != nil {
		return e
	}
	path := labInstalls
	if resolve {
		path += "/resolve"
	}
	raw, e := l.peer(c, f, "post", path, w.FormDataContentType())
	if e != nil {
		return e
	}
	return json.Unmarshal(raw, out)
}
func validateLabSelection(p labInstallRequest, s labSelection) error {
	if !labHash.MatchString(s.Snapshot) || len(s.Packages) == 0 || len(s.Packages) > 4096 {
		return errors.New("invalid APK selection")
	}
	seen := map[string]bool{}
	remaining := p.MaxInput
	for _, v := range s.Packages {
		cs, e := base64.StdEncoding.DecodeString(strings.TrimPrefix(v.Checksum, "Q1"))
		if (v.Repository != "main" && v.Repository != "community") || !labPkg.MatchString(v.Name) || !labVersion.MatchString(v.Version) || (v.Architecture != p.Architecture && v.Architecture != "noarch") || !strings.HasPrefix(v.Checksum, "Q1") || e != nil || len(cs) != 20 || seen[v.Name] || v.Size <= 0 || v.Size > remaining {
			return errors.New("unverified APK selection")
		}
		seen[v.Name] = true
		remaining -= v.Size
	}
	for _, name := range p.Plan.RequestedPackages {
		if !seen[name] {
			return errors.New("APK selection omitted root")
		}
	}
	return nil
}

// Match the exact resolver-selected signed index entry before recording or
// reusing an archive. SHA-256 cache integrity alone cannot establish that
// the acquired bytes belong to the requested signed repository snapshot.
func (l *nativeLab) checkSelectedBlob(id string, v labSelected) error {
	f, n, err := l.blob(id)
	if err != nil {
		return err
	}
	defer f.Close()
	if n != v.Size {
		return sandbox.ErrAPKIndexSize
	}
	raw, err := io.ReadAll(io.LimitReader(f, n+1))
	if err != nil {
		return err
	}
	if int64(len(raw)) != n || labDigest(raw) != id {
		return errors.New("cached archive changed")
	}
	return sandbox.CheckAPKArchiveSelection(raw, sandbox.APKPackage{Name: v.Name, Version: v.Version, Repository: v.Repository, Digest: id}, v.Architecture, v.Checksum, v.Size)
}

func (l *nativeLab) installFirefox(mode string) error {
	err := l.installFirefoxAttempt(mode, false)
	// A mutable mirror can replace an archive while the lab retains an older
	// signed index. Re-resolve once against newly acquired indexes, never
	// accept an archive that fails its corresponding index membership check.
	if errors.Is(err, sandbox.ErrAPKIndexRecordMissing) || errors.Is(err, sandbox.ErrAPKIndexChecksum) || errors.Is(err, sandbox.ErrAPKIndexSize) {
		fmt.Fprintf(os.Stderr, "NATIVE_LAB_SNAPSHOT_REFRESH: %v; retrying with fresh signed indexes\n", err)
		return l.installFirefoxAttempt(mode, true)
	}
	return err
}

func (l *nativeLab) installFirefoxAttempt(mode string, refresh bool) error {
	c, im, e := l.require()
	if e != nil {
		return e
	}
	p, e := l.fixture(c, im, refresh || mode == "apk-index")
	if e != nil {
		return e
	}
	if mode == "apk-index" {
		fmt.Println("NATIVE_LAB_INDEX_FETCH_PASS (signed-index verification occurs in apk-resolve)")
		return nil
	}
	planRaw, e := json.Marshal(p.Plan)
	if e != nil {
		return e
	}
	planDigest := labDigest(planRaw)
	var checkpoint labResolveReceipt
	var selection labSelection
	if !refresh && mode != "apk-resolve" && l.readJSON("firefox-resolve.json", &checkpoint) == nil && checkpoint.PlanDigest == planDigest && validateLabSelection(p, checkpoint.Selection) == nil {
		selection = checkpoint.Selection
		fmt.Printf("NATIVE_LAB_APK_RESOLVE_REUSED snapshot=%s packages=%d\n", selection.Snapshot, len(selection.Packages))
	} else {
		fmt.Fprintln(os.Stderr, "Running production APK resolve worker against pinned signed indexes")
		if e = l.multipart(c, p, true, &selection); e != nil {
			return fmt.Errorf("apk-resolve: %w; use native-lab.sh INSTANCE logs", e)
		}
		if e = validateLabSelection(p, selection); e != nil {
			return e
		}
		if e = l.writeJSON("firefox-resolve.json", labResolveReceipt{planDigest, selection}); e != nil {
			return e
		}
		fmt.Printf("NATIVE_LAB_APK_RESOLVE_PASS snapshot=%s packages=%d\n", selection.Snapshot, len(selection.Packages))
	}
	if mode == "apk-resolve" {
		return nil
	}
	// Downloads are a fixture, not publication authority. A change to the
	// runtime invalidates resolution evidence but may reuse identical archive
	// bytes from the same signed index, even after a failed installation.
	snapshotRaw, e := json.Marshal(labSnapshot{Artifact: p.Artifact, Architecture: p.Architecture, Repositories: p.Plan.Repositories})
	if e != nil {
		return e
	}
	snapshotDigest := labDigest(snapshotRaw)
	var old labDownloadReceipt
	reuse := l.readJSON("firefox-download.json", &old) == nil && old.SnapshotDigest == snapshotDigest
	// Cache archives by digest, but use prior archive digest only for the same
	// signed index snapshot and exact selected package coordinates.
	previous := map[string]sandbox.APKPackage{}
	if reuse {
		for _, pkg := range old.Packages {
			previous[pkg.Name] = pkg
		}
	}
	remaining := p.MaxInput
	for _, r := range p.Plan.Repositories {
		f, n, e := l.blob(r.IndexDigest)
		if e != nil {
			return e
		}
		f.Close()
		remaining -= n
		for _, k := range r.Keys {
			f, n, e = l.blob(k.Digest)
			if e != nil {
				return e
			}
			f.Close()
			remaining -= n
		}
	}
	for _, v := range selection.Packages {
		var id string
		if old, ok := previous[v.Name]; ok && old.Repository == v.Repository && old.Version == v.Version {
			if err := l.checkSelectedBlob(old.Digest, v); err == nil {
				id = old.Digest
			} else {
				fmt.Fprintf(os.Stderr, "NATIVE_LAB_CACHE_REJECTED %s/%s-%s (%s): %v\n", v.Repository, v.Name, v.Version, v.Architecture, err)
				delete(previous, v.Name)
			}
		}
		if remaining < v.Size {
			return errors.New("fixture download budget exceeded")
		}
		if id == "" {
			id, _, e = l.download(l.ctx, v.Repository, p.Architecture, v.Name+"-"+v.Version+".apk", remaining, v.Size)
			if e != nil {
				return fmt.Errorf("download %s/%s-%s (%s): %w", v.Repository, v.Name, v.Version, v.Architecture, e)
			}
			if e = l.checkSelectedBlob(id, v); e != nil {
				return fmt.Errorf("archive %s/%s-%s (%s): %w", v.Repository, v.Name, v.Version, v.Architecture, e)
			}
		}
		remaining -= v.Size
		p.Plan.Packages = append(p.Plan.Packages, sandbox.APKPackage{Name: v.Name, Version: v.Version, Repository: v.Repository, Digest: id})
		// Persist each finished archive, including when a later fetch fails.
		previous[v.Name] = p.Plan.Packages[len(p.Plan.Packages)-1]
		cached := make([]sandbox.APKPackage, 0, len(previous))
		for _, pkg := range previous {
			cached = append(cached, pkg)
		}
		sort.Slice(cached, func(i, j int) bool { return cached[i].Name < cached[j].Name })
		if e = l.writeJSON("firefox-download.json", labDownloadReceipt{snapshotDigest, cached}); e != nil {
			return e
		}
	}
	var identity struct{ Revision, Snapshot string }
	if e = l.post(c, labInstalls+"/revision-id", p, &identity); e != nil {
		return e
	}
	revision, e := p.Plan.RevisionID()
	if e != nil || identity.Revision != revision || identity.Snapshot != selection.Snapshot {
		return errors.New("manager revision binding mismatch")
	}
	p.Revision = revision
	fmt.Fprintln(os.Stderr, "Running production verify, initdb, solve, install and root publication workers")
	var pub labPublication
	if e = l.multipart(c, p, false, &pub); e != nil {
		return fmt.Errorf("apk-install: %w; use native-lab.sh INSTANCE logs", e)
	}
	if pub.Version != 1 || pub.Revision != revision || !labHash.MatchString(pub.RootDigest) || pub.Budget != p.Budget {
		return errors.New("unverified publication receipt")
	}
	receipt := labInstallReceipt{Image: im.ID, Fixture: p.Artifact, Request: p, Publication: pub}
	if e = l.writeJSON("firefox-install.json", receipt); e != nil {
		return e
	}
	fmt.Printf("NATIVE_LAB_APK_INSTALL_PASS revision=%s root=%s\n", pub.Revision, pub.RootDigest)
	return nil
}
func (l *nativeLab) installed() (labInstallReceipt, error) {
	var r labInstallReceipt
	e := l.readJSON("firefox-install.json", &r)
	if e != nil {
		return r, fmt.Errorf("Firefox lab install receipt required: %w", e)
	}
	id, e := r.Request.Plan.RevisionID()
	if e != nil || !strings.HasPrefix(r.Image, "sha256:") || r.Request.Base != strings.TrimPrefix(r.Image, "sha256:") || r.Request.Plan.RuntimeBaseDigest != r.Request.Base || r.Request.App != labApp || r.Request.Plan.App != labApp || r.Fixture != r.Request.Artifact || r.Request.Plan.ArtifactDigest != r.Fixture || id != r.Publication.Revision || id != r.Request.Revision || !labHash.MatchString(r.Publication.RootDigest) {
		return r, errors.New("stale or invalid lab publication; reinstall Firefox")
	}
	manifest, e := hostpath.SafeFile(filepath.Join(l.root, "ndk/internal/llmkit/content/examples/native-firefox-v2/app.json"))
	if e != nil {
		return r, e
	}
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[l.arch]
	if r.Fixture != labDigest(manifest) || r.Request.Plan.Architecture != arch || r.Request.Plan.Distribution != "alpine:3.22" {
		return r, errors.New("Firefox fixture or architecture changed; install Firefox")
	}
	if sandbox.RequireAPKRuntimeClosure(r.Request.Plan) != nil {
		return r, errLabRuntimeDependencies
	}
	return r, nil
}
func (l *nativeLab) action(c labContainer, id sandbox.ProviderIdentity, action string, out *labObservation) error {
	if !labSession.MatchString(id.SessionID) {
		return errors.New("invalid lab session ID")
	}
	return l.post(c, labSessions+"/"+id.SessionID+"/actions", struct {
		Action   string                   `json:"action"`
		Identity sandbox.ProviderIdentity `json:"identity"`
	}{action, id}, out)
}
func (l *nativeLab) observe(c labContainer, id sandbox.ProviderIdentity) (labObservation, error) {
	var obs labObservation
	if !labSession.MatchString(id.SessionID) {
		return obs, errors.New("invalid lab session ID")
	}
	e := l.post(c, labSessions+"/"+id.SessionID+"/actions", map[string]string{"action": "native-status"}, &obs)
	if e != nil {
		return obs, e
	}
	if obs.Found && (obs.Identity != id || obs.Status.Binding.Session != id.SessionID || obs.Status.Binding.App != id.AppID || obs.Status.Binding.Revision != id.RevisionSHA256) {
		return obs, errors.New("lab observation identity mismatch")
	}
	return obs, nil
}

// A real exit is decisive even if the manager is still cleaning up its
// session. Never turn recovery-required or a clean pre-frame exit into timeout.
func labStartupFailure(obs labObservation) error {
	if obs.Status.Exit != nil || obs.Status.Reason == "process-exited" || obs.Status.Phase == "recovery-required" || obs.Status.CleanupComplete || obs.Status.Phase == "failed" || obs.Status.Phase == "exited" || obs.Status.Phase == "terminated" {
		return fmt.Errorf("Firefox session failed: %s %s exit=%+v %s", obs.Status.Phase, obs.Status.Reason, obs.Status.Exit, string(obs.Status.Diagnostic))
	}
	return nil
}
func (l *nativeLab) startFirefox() error { return l.startFirefoxProtocol("") }
func (l *nativeLab) startFirefoxProtocol(protocol string) error {
	c, _, e := l.require()
	if e != nil {
		return e
	}
	r, e := l.installed()
	if errors.Is(e, os.ErrNotExist) || errors.Is(e, errLabRuntimeDependencies) {
		if e = l.installFirefox("install"); e != nil {
			return e
		}
		r, e = l.installed()
	}
	if e != nil {
		return e
	}
	// Reconnect only the exact existing ready session for this fixture and
	// test user. Never adopt an unrelated or partially recovered session.
	var old sandbox.ProviderIdentity
	if e = l.readJSON("firefox-session.json", &old); e == nil {
		obs, e := l.observe(c, old)
		if e != nil {
			return e
		}
		if obs.Found && !obs.Status.CleanupComplete {
			if obs.Status.GraphicsProtocol == protocol && old.ProviderID == "lab-"+l.owner && old.OrganizationID == l.owner && old.UserID == "lab-user-a" && old.AppID == labApp && old.ArtifactSHA256 == r.Fixture && old.RevisionSHA256 == r.Publication.Revision && labStartupFailure(obs) == nil && obs.Status.GraphicsReady && obs.Status.ProcessStarted && obs.Status.Phase == "graphics-ready" {
				return l.firefoxReady(c, old, protocol)
			}
			return errors.New("Firefox session exists; stop it first")
		}
	} else if !os.IsNotExist(e) {
		return e
	}
	nonce, e := labRandom(12)
	if e != nil {
		return e
	}
	id := sandbox.ProviderIdentity{ProviderID: "lab-" + l.owner, SessionID: "session-" + nonce, OrganizationID: l.owner, UserID: "lab-user-a", AppID: labApp, ArtifactSHA256: r.Fixture, RevisionSHA256: r.Publication.Revision}
	var actual struct {
		Identity sandbox.ProviderIdentity
		Plan     sandbox.APKRevisionPlan
	}
	if e = l.post(c, labSessions+"/revision", id, &actual); e != nil {
		return e
	}
	rev, e := actual.Plan.RevisionID()
	if e != nil || actual.Identity != id || rev != r.Publication.Revision {
		return errors.New("lab runtime publication binding mismatch")
	}
	if r.Request.Base != "" {
		fmt.Printf("NATIVE_LAB_APK_REVISION_REUSED revision=%s\n", rev)
	}
	execution := labExecution{GraphicsProtocol: protocol, Identity: id, Revision: rev, Plan: actual.Plan, Args: actual.Plan.Launcher, Limits: labAppLimits(), PersistentProfile: true, PublicInternet: c.gatewayEnabled}
	if e = l.writeJSON("firefox-session.json", id); e != nil {
		return e
	}
	var obs labObservation
	if e = l.post(c, labSessions, execution, &obs); e != nil {
		return fmt.Errorf("native session start: %w; use logs", e)
	}
	if !obs.Found || obs.Identity != id {
		return errors.New("session start identity mismatch")
	}
	deadline := time.Now().Add(100 * time.Second)
	for time.Now().Before(deadline) {
		if e = l.action(c, id, "native-startup-status", &obs); e != nil {
			return e
		}
		obs, e = l.observe(c, id)
		if e != nil {
			return e
		}
		if !obs.Found {
			return errors.New("session disappeared")
		}
		if err := labStartupFailure(obs); err != nil {
			return err
		}
		if obs.Status.GraphicsReady && obs.Status.ProcessStarted && obs.Status.Phase == "graphics-ready" {
			return l.firefoxReady(c, id, protocol)
		}
		select {
		case <-l.ctx.Done():
			return l.ctx.Err()
		case <-time.After(time.Second):
		}
	}
	if last, err := l.observe(c, id); err != nil {
		return err
	} else if err = labStartupFailure(last); err != nil {
		return err
	} else if last.Found && last.Status.GraphicsReady && last.Status.ProcessStarted && last.Status.Phase == "graphics-ready" {
		return l.firefoxReady(c, id, protocol)
	}
	return errors.New("Firefox graphics readiness timed out; use logs")
}
func (l *nativeLab) stopFirefox() error {
	c, _, e := l.require()
	if e != nil {
		return e
	}
	var id sandbox.ProviderIdentity
	if e = l.readJSON("firefox-session.json", &id); e != nil {
		return e
	}
	obs, e := l.observe(c, id)
	if e != nil {
		return e
	}
	if !obs.Found || obs.Status.CleanupComplete {
		fmt.Println("NATIVE_LAB_FIREFOX_STOPPED")
		return nil
	}
	if e = l.action(c, id, "terminate", &obs); e != nil {
		return e
	}
	if !obs.Found || obs.Identity != id || !obs.Status.CleanupComplete {
		return errors.New("session cleanup unverified")
	}
	fmt.Println("NATIVE_LAB_FIREFOX_STOPPED")
	return nil
}

func (l *nativeLab) testFirefox(mode string) error {
	c, _, e := l.require()
	if e != nil {
		return e
	}
	var id sandbox.ProviderIdentity
	if e = l.readJSON("firefox-session.json", &id); e != nil {
		return e
	}
	obs, e := l.observe(c, id)
	if e != nil {
		return e
	}
	if !obs.Found || !obs.Status.GraphicsReady || !obs.Status.ProcessStarted || obs.Status.CleanupComplete {
		return errors.New("Firefox not graphics-ready")
	}
	if mode == "graphics" {
		fmt.Println("NATIVE_LAB_GRAPHICS_READY (manager evidence; interactive input remains separate)")
		return nil
	}
	if e = l.post(c, labSessions+"/"+id.SessionID+"/actions", map[string]string{"action": "native-metrics"}, &obs); e != nil {
		return e
	}
	if !obs.Found || obs.Identity != id || !obs.Status.GraphicsReady || obs.Sample == nil || obs.Sample.MemoryLimitBytes == 0 || obs.Sample.Tasks == 0 || obs.Sample.IntervalUsec == 0 {
		return errors.New("resource sample unverified")
	}
	fmt.Printf("NATIVE_LAB_LIMITS_SAMPLE_PASS memory=%d limit=%d tasks=%d cpu_delta_usec=%d interval_usec=%d\n", obs.Sample.MemoryBytes, obs.Sample.MemoryLimitBytes, obs.Sample.Tasks, obs.Sample.CPUUsageDeltaUsec, obs.Sample.IntervalUsec)
	for _, key := range []string{"cpu.max", "cpu.weight", "memory.max", "memory.high", "memory.peak", "memory.events"} {
		if value, ok := obs.Status.Resources[key]; ok {
			fmt.Printf("NATIVE_LAB_RESOURCE %s=%q\n", key, strings.TrimSpace(value))
		}
	}
	return nil
}

// A controlled restart exercises the persistent ledger and profile binding.
// This is not a forced-crash or browser content persistence acceptance test.
func (l *nativeLab) testRecovery() error {
	c, _, e := l.require()
	if e != nil {
		return e
	}
	var id sandbox.ProviderIdentity
	if e = l.readJSON("firefox-session.json", &id); e != nil {
		return e
	}
	obs, e := l.observe(c, id)
	if e != nil {
		return e
	}
	if !obs.Found || !obs.Status.GraphicsReady || obs.Status.CleanupComplete {
		return errors.New("start Firefox before recovery test")
	}
	if _, e = l.run("stop", "--time", "25", c.ID); e != nil {
		return e
	}
	stopped, _, e := l.container()
	if e != nil || stopped.ID != c.ID || stopped.State.Running {
		return errors.New("lab restart stop unverified")
	}
	if _, e = l.run("start", c.ID); e != nil {
		return e
	}
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		current, _, e := l.container()
		if e != nil || current.ID != c.ID {
			return errors.New("lab restart identity changed")
		}
		if current.State.Running && current.State.Health.Status == "healthy" {
			old, e := l.observe(current, id)
			if e != nil {
				return e
			}
			if !old.Found || !old.Status.CleanupComplete || old.Status.GraphicsReady {
				return errors.New("old ledger cleanup not verified")
			}
			if e = l.startFirefox(); e != nil {
				return e
			}
			fmt.Println("NATIVE_LAB_CONTROLLED_RESTART_PASS (browser content and crash recovery remain separate)")
			return nil
		}
		select {
		case <-l.ctx.Done():
			return l.ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return errors.New("lab recovery readiness timed out")
}

// Find only the active Firefox session owned by this Lab and its fixed test user.
func (l *nativeLab) currentFirefox(c labContainer) (sandbox.ProviderIdentity, bool, error) {
	var id sandbox.ProviderIdentity
	if c.ID == "" || !c.State.Running || c.State.Health.Status != "healthy" {
		return id, false, nil
	}
	var err error
	if err = l.readJSON("firefox-session.json", &id); errors.Is(err, os.ErrNotExist) {
		return id, false, nil
	}
	if err != nil {
		return id, false, err
	}
	if !labSession.MatchString(id.SessionID) || id.ProviderID != "lab-"+l.owner || id.OrganizationID != l.owner || id.UserID != "lab-user-a" || id.AppID != labApp {
		return id, false, errors.New("invalid Firefox session ownership")
	}
	obs, err := l.observe(c, id)
	if err != nil {
		return id, false, err
	}
	return id, obs.Found && obs.Status.GraphicsReady && obs.Status.ProcessStarted && obs.Status.Phase == "graphics-ready" && labStartupFailure(obs) == nil, nil
}

func (l *nativeLab) currentFirefoxStatus() error {
	c, _, err := l.container()
	if err != nil {
		return err
	}
	id, ready, err := l.currentFirefox(c)
	if err != nil {
		return err
	}
	if ready {
		obs, e := l.observe(c, id)
		if e != nil {
			return e
		}
		fmt.Printf("NATIVE_LAB_FIREFOX_READY session=%s protocol=%s\n", id.SessionID, labGraphicsProtocol(obs.Status.GraphicsProtocol))
		l.reportGateway(c, id)
	}
	return nil
}

func (l *nativeLab) resizeFirefox(arg string) error {
	// Only the canonical manager's bounded resize request, never arbitrary IPC.
	parts := strings.Split(arg, ":")
	if len(parts) != 3 || !labSession.MatchString(parts[0]) {
		return errors.New("invalid resize argument")
	}
	w, e1 := strconv.Atoi(parts[1])
	h, e2 := strconv.Atoi(parts[2])
	if e1 != nil || e2 != nil || w < 320 || w > 3840 || h < 240 || h > 2160 {
		return errors.New("invalid display size")
	}
	c, _, err := l.require()
	if err != nil {
		return err
	}
	var id sandbox.ProviderIdentity
	if err = l.readJSON("firefox-session.json", &id); err != nil {
		return err
	}
	if id.SessionID != parts[0] || id.ProviderID != "lab-"+l.owner || id.OrganizationID != l.owner || id.UserID != "lab-user-a" || id.AppID != labApp {
		return errors.New("Firefox session not ready")
	}
	size := sandbox.DisplaySize{Width: w, Height: h}
	var obs labObservation
	err = l.post(c, labSessions+"/"+id.SessionID+"/actions", struct {
		Action   string                   `json:"action"`
		Identity sandbox.ProviderIdentity `json:"identity"`
		Display  sandbox.DisplaySize      `json:"display"`
	}{"resize", id, size}, &obs)
	if err != nil {
		return err
	}
	if !obs.Found || obs.Identity != id || obs.Display == nil || *obs.Display != size || !obs.Status.GraphicsReady {
		return errors.New("resize not verified")
	}
	return nil
}
