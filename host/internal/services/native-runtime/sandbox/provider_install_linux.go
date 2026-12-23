package sandbox

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"time"
)

// Private controller transport only. These are resolved, independently
// authorized inputs, never a request from an app or a replacement for Core.
const providerInstallPath = "/_nelvi/runtime/v1/installations"
const providerResolvePath = providerInstallPath + "/resolve"
const providerRevisionPath = providerInstallPath + "/revision-id"

var installJobID = regexp.MustCompile(`^job-[a-f0-9]{32}$`)

type providerInstallRequest struct {
	Job                                             string
	Plan                                            APKRevisionPlan
	Revision                                        string
	Artifact, Base, App, Architecture, Distribution string
	ApprovedKeys                                    map[string][]APKKey
	Limits                                          Limits
	MaxInput, MaxDB                                 int64
	Budget                                          apkWorkspaceBudget
}

func (p providerInstallRequest) validate() (Request, apkTrust, []string, error) {
	return p.validatePlan(true)
}

func (p providerInstallRequest) validatePlan(resolved bool) (Request, apkTrust, []string, error) {
	bad := errors.New("P4_INVALID_CONTROLLER_INSTALL")
	trust := apkTrust{artifact: p.Artifact, base: p.Base, app: p.App, arch: p.Architecture, distribution: p.Distribution, keys: p.ApprovedKeys}
	plan, err := p.Plan.canonicalInput(resolved)
	if err != nil {
		return Request{}, trust, nil, bad
	}
	var revision string
	if resolved {
		revision, err = plan.RevisionID()
	} else {
		revision, err = plan.snapshotID()
	}
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
	if err != nil || (resolved && revision != p.Revision) || (!resolved && p.Revision != "") || !installJobID.MatchString(p.Job) || arch == "" || plan.Architecture != arch || trust.check(plan) != nil || len(trust.keys) != len(plan.Repositories) || !p.Limits.workerValid() || p.MaxInput <= 0 || p.MaxInput > 1<<30 || p.MaxDB <= 0 || p.MaxDB > 1<<30 || p.Budget.Bytes == 0 || p.Budget.Bytes > 1<<63-1 || p.Budget.Inodes == 0 || p.Budget.Inodes > 1<<63-1 {
		return Request{}, trust, nil, bad
	}
	ids := map[string]bool{}
	for _, repo := range plan.Repositories {
		ids[repo.IndexDigest] = true
		for _, key := range repo.Keys {
			ids[key.Digest] = true
		}
	}
	for _, pkg := range plan.Packages {
		ids[pkg.Digest] = true
	}
	order := make([]string, 0, len(ids))
	for id := range ids {
		order = append(order, id)
	}
	sort.Strings(order)
	if len(order) > 4096 {
		return Request{}, trust, nil, bad
	}
	domain := "nelvi.native-runtime/v2:install-job\x00"
	if !resolved {
		domain = "nelvi.native-runtime/v2:resolve-job\x00"
	}
	id := fmt.Sprintf("%x", sha256.Sum256([]byte(domain+p.Job)))
	return Request{Session: "session-" + id[:24], App: p.App, Revision: revision, Limits: p.Limits}, trust, order, nil
}

// Consume exactly one sorted part per unique pinned blob. A cache hit must
// still consume and validate its incoming bytes; unknown/missing parts never
// reach the installer. Only digest-verified bytes can enter the existing cache.
func receiveProviderAPK(ctx context.Context, root string, parts *multipart.Reader, ids []string, budget int64) error {
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return err
		}
		part, err := parts.NextRawPart()
		if err != nil {
			return errors.New("P4_INSTALL_INPUT_MISSING")
		}
		if part.FormName() != id || part.FileName() != "" || part.Header.Get("Content-Transfer-Encoding") != "" || budget <= 0 {
			return errors.New("P4_INSTALL_INPUT_UNEXPECTED")
		}
		lim := &io.LimitedReader{R: apkContextReader{ctx, part}, N: budget + 1}
		h := sha256.New()
		tee := io.TeeReader(lim, h)
		if err = cacheAPKBlob(ctx, root, id, tee, budget); err != nil {
			return err
		}
		if _, err = io.Copy(io.Discard, tee); err != nil {
			return err
		}
		n := budget + 1 - lim.N
		if n <= 0 || n > budget || fmt.Sprintf("%x", h.Sum(nil)) != id {
			return errors.New("P4_INSTALL_INPUT_DIGEST")
		}
		budget -= n
		if err = part.Close(); err != nil {
			return err
		}
	}
	if _, err := parts.NextRawPart(); err != io.EOF {
		return errors.New("P4_INSTALL_INPUT_EXTRA")
	}
	return ctx.Err()
}

func readProviderInstall(parts *multipart.Reader) (providerInstallRequest, error) {
	var p providerInstallRequest
	first, err := parts.NextRawPart()
	if err != nil {
		return p, err
	}
	if first.FormName() != "request" || first.FileName() != "" || first.Header.Get("Content-Transfer-Encoding") != "" {
		return p, errors.New("P4_INSTALL_REQUEST_INVALID")
	}
	raw, err := io.ReadAll(io.LimitReader(first, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 {
		return p, errors.New("P4_INSTALL_REQUEST_BOUND")
	}
	// Reuse the same strict JSON rules as the private session control transport.
	if err = decodeProviderInstall(raw, &p); err != nil {
		return p, err
	}
	return p, first.Close()
}

func (m *Manager) providerInstall(ctx context.Context, p providerInstallRequest, parts *multipart.Reader) (pub apkPublication, result error) {
	r, trust, ids, err := p.validate()
	if err != nil {
		return apkPublication{}, err
	}
	if m == nil || m.lifecycle == nil {
		return apkPublication{}, errors.New("P4_MANAGER_UNAVAILABLE")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err = m.lifecycle.pruneRawDiagnostics(time.Now()); err != nil {
		return apkPublication{}, errors.New("P4_WORKER_DIAGNOSTIC_UNAVAILABLE")
	}
	reserved, err := m.sessionReservations(r.Session, nil)
	if err != nil {
		return apkPublication{}, err
	}
	// Use the canonical session mapping allocator; no caller-selected UID/GID.
	r.Mapping, err = allocateProviderMapping(reserved)
	if err != nil {
		return apkPublication{}, err
	}
	if _, err = p.Budget.options(r.Mapping); err != nil {
		return apkPublication{}, err
	}
	if err = workerResourcesAbsent(r); err != nil {
		return apkPublication{}, err
	}
	if err = receiveProviderAPK(ctx, managedRoot, parts, ids, p.MaxInput); err != nil {
		return apkPublication{}, err
	}
	defer func() {
		stage := filepath.Join(managedRoot, "cache", "apk-staging", r.Session)
		if workerResourcesAbsent(r) != nil || noAPKRevisionMounts(managedRoot, stage) != nil {
			m.installBlocked = true
			pub = apkPublication{}
			result = errors.Join(result, errors.New("P4_INSTALL_RECOVERY_REQUIRED"))
		}
	}()
	// All input has been consumed and checked before any APK process is started.
	return m.runAPKInstallLocked(ctx, r, nil, p.Plan, trust, p.MaxInput, p.MaxDB, p.Budget, nil)
}

func (h providerControlHandler) install(w http.ResponseWriter, r *http.Request) {
	h.installOperation(w, r, true)
}

func (h providerControlHandler) installOperation(w http.ResponseWriter, r *http.Request, resolved bool) {
	// Keep this on the existing root-peer private listener; no public route.
	// Set a bounded install-specific deadline rather than the session timeout.
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Minute)
	defer cancel()
	ctl := http.NewResponseController(w)
	deadline, _ := ctx.Deadline()
	if ctl.SetReadDeadline(deadline) != nil {
		writeAPKDiagnostic(w, errors.New("P4_INSTALL_DEADLINE_REQUIRED"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, (1<<30)+(16<<20))
	parts, err := r.MultipartReader()
	if err != nil {
		writeAPKDiagnostic(w, errors.New("P4_INSTALL_REQUEST_INVALID"))
		return
	}
	p, err := readProviderInstall(parts)
	if err != nil {
		writeAPKDiagnostic(w, err)
		return
	}
	var pub any
	if resolved {
		pub, err = h.manager.providerInstall(ctx, p, parts)
	} else {
		pub, err = h.manager.providerResolve(ctx, p, parts)
	}
	if err != nil {
		writeAPKDiagnostic(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(pub)
}

func decodeProviderInstall(raw []byte, p *providerInstallRequest) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(p) != nil || d.Decode(new(any)) != io.EOF {
		return errors.New("P4_INSTALL_REQUEST_INVALID")
	}
	return nil
}

// Resolve the exact signed snapshot using the same private blob stream,
// allocation lock, trust and worker boundaries as installation. No revision
// is published by this operation; the subsequent installation verifies all
// downloaded APK archives against these independently approved indexes again.
func (m *Manager) providerResolve(ctx context.Context, p providerInstallRequest, parts *multipart.Reader) (apkSelection, error) {
	r, trust, ids, err := p.validatePlan(false)
	if err != nil {
		return apkSelection{}, err
	}
	if m == nil || m.lifecycle == nil {
		return apkSelection{}, errors.New("P4_MANAGER_UNAVAILABLE")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err = m.lifecycle.pruneRawDiagnostics(time.Now()); err != nil {
		return apkSelection{}, errors.New("P4_WORKER_DIAGNOSTIC_UNAVAILABLE")
	}
	reserved, err := m.sessionReservations(r.Session, nil)
	if err != nil {
		return apkSelection{}, err
	}
	r.Mapping, err = allocateProviderMapping(reserved)
	if err != nil {
		return apkSelection{}, err
	}
	if _, err = p.Budget.options(r.Mapping); err != nil {
		return apkSelection{}, err
	}
	if err = workerResourcesAbsent(r); err != nil {
		return apkSelection{}, err
	}
	if err = receiveProviderAPK(ctx, managedRoot, parts, ids, p.MaxInput); err != nil {
		return apkSelection{}, err
	}
	return m.runAPKResolutionLocked(ctx, r, p.Plan, trust, p.MaxInput, p.Budget)
}

// Derive the canonical revision ID for the resolver's finalized, digest-pinned
// plan. This does not authorize or certify publication. Installation still
// verifies the complete signed snapshot and actual package closure.
func (p providerInstallRequest) resolvedRevisionID() (string, error) {
	if p.Revision != "" {
		return "", errors.New("P4_RESOLUTION_REVISION_ALREADY_SET")
	}
	id, err := p.Plan.RevisionID()
	if err != nil {
		return "", err
	}
	p.Revision = id
	if _, _, _, err = p.validate(); err != nil {
		return "", err
	}
	return id, nil
}
