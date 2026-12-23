//go:build linux

package servicecontroller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"time"

	"nelvi/internal/nar"
	"nelvi/internal/networkgateway"
)

const nativeV2InstallPath = "/_nelvi/runtime/v1/installations"

var nativeV2JobID = regexp.MustCompile(`^job-[a-f0-9]{32}$`)

// The manager owns the canonical APK plan schema. Keep it opaque here except
// for the digest inventory needed by the streaming transport. Independent
// trust, resource limits and the job identity come from the trusted resolver.
type nativeV2InstallRequest struct {
	Job                                             string
	Plan                                            json.RawMessage
	Revision                                        string
	Artifact, Base, App, Architecture, Distribution string
	ApprovedKeys                                    json.RawMessage
	Limits                                          nativeV2Limits
	MaxInput, MaxDB                                 int64
	Budget                                          struct{ Bytes, Inodes uint64 }
}
type nativeV2Publication struct {
	Version              int
	Revision, RootDigest string
	Budget               struct{ Bytes, Inodes uint64 }
}

func (p nativeV2InstallRequest) digests() ([]string, error) {
	return p.inputDigests(true)
}

func (p nativeV2InstallRequest) inputDigests(resolved bool) ([]string, error) {
	bad := errors.New("P4_INVALID_RESOLVED_INSTALL")
	if !nativeV2JobID.MatchString(p.Job) || (resolved && !containerIDPattern.MatchString(p.Revision)) || (!resolved && p.Revision != "") || !containerIDPattern.MatchString(p.Artifact) || !containerIDPattern.MatchString(p.Base) || !json.Valid(p.ApprovedKeys) || p.MaxInput <= 0 || p.MaxInput > 1<<30 || p.MaxDB <= 0 || p.MaxDB > 1<<30 || p.Budget.Bytes == 0 || p.Budget.Inodes == 0 {
		return nil, bad
	}
	var plan struct {
		App, ArtifactDigest, Architecture, Distribution, RuntimeBaseDigest string
		Repositories                                                       []struct {
			IndexDigest string
			Keys        []struct{ Digest string }
		}
		Packages          []struct{ Name, Digest string }
		RequestedPackages []string
		Launcher          []string
	}
	if json.Unmarshal(p.Plan, &plan) != nil || plan.App != p.App || plan.ArtifactDigest != p.Artifact || plan.RuntimeBaseDigest != p.Base || plan.Architecture != p.Architecture || plan.Distribution != p.Distribution || len(plan.Repositories) == 0 || (resolved && len(plan.Packages) == 0) || (!resolved && len(plan.Packages) != 0) || len(plan.RequestedPackages) == 0 || len(plan.RequestedPackages) > 64 || len(plan.Launcher) == 0 || len(plan.Launcher) > 32 {
		return nil, bad
	}
	ids := map[string]bool{}
	for _, r := range plan.Repositories {
		ids[r.IndexDigest] = true
		for _, k := range r.Keys {
			ids[k.Digest] = true
		}
	}
	packages := map[string]bool{}
	for _, v := range plan.Packages {
		if v.Name == "" || packages[v.Name] {
			return nil, bad
		}
		packages[v.Name] = true
		ids[v.Digest] = true
	}
	roots := map[string]bool{}
	for _, name := range plan.RequestedPackages {
		if roots[name] || name == "" || (resolved && !packages[name]) {
			return nil, bad
		}
		roots[name] = true
		delete(packages, name)
	}
	if len(ids) > 4096 {
		return nil, bad
	}
	order := make([]string, 0, len(ids))
	for id := range ids {
		if !containerIDPattern.MatchString(id) {
			return nil, bad
		}
		order = append(order, id)
	}
	sort.Strings(order)
	return order, nil
}

func (u unixNativeV2Runtime) transferAPK(ctx context.Context, p nativeV2InstallRequest, source func(context.Context, string) (io.ReadCloser, error), resolved bool, out any) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ids, err := p.inputDigests(resolved)
	if err != nil || source == nil {
		return errors.New("P4_INSTALL_INPUT_INVALID")
	}
	metadata, err := json.Marshal(p)
	if err != nil || len(metadata) > nativeV2MaxBody {
		return errors.New("P4_INSTALL_REQUEST_BOUND")
	}
	if _, ok := ctx.Deadline(); !ok {
		return errors.New("P4_INSTALL_DEADLINE_REQUIRED")
	}
	reader, writer := io.Pipe()
	defer reader.Close()
	parts := multipart.NewWriter(writer)
	done := make(chan error, 1)
	go func() {
		e := func() error {
			part, e := parts.CreateFormField("request")
			if e != nil {
				return e
			}
			if _, e = part.Write(metadata); e != nil {
				return e
			}
			remaining := p.MaxInput
			for _, id := range ids {
				if e = ctx.Err(); e != nil {
					return e
				}
				if remaining <= 0 {
					return errors.New("P4_INSTALL_INPUT_BOUND")
				}
				stream, e := source(ctx, id)
				if e != nil {
					return e
				}
				if stream == nil {
					return errors.New("P4_INSTALL_INPUT_MISSING")
				}
				part, e = parts.CreateFormField(id)
				if e != nil {
					stream.Close()
					return e
				}
				n, e := io.Copy(part, io.LimitReader(stream, remaining+1))
				ce := stream.Close()
				if e != nil {
					return e
				}
				if ce != nil {
					return ce
				}
				if n <= 0 || n > remaining {
					return errors.New("P4_INSTALL_INPUT_BOUND")
				}
				remaining -= n
			}
			return parts.Close()
		}()
		_ = writer.CloseWithError(e)
		done <- e
	}()
	// Cancel the upload on every early return; an incomplete transfer is never
	// acknowledged as publication. The source must honor the supplied context.
	path := nativeV2InstallPath
	if !resolved {
		path += "/resolve"
	}
	req, e := http.NewRequestWithContext(ctx, "POST", "http://nelvi-native-local"+path, reader)
	if e != nil {
		return e
	}
	req.Header.Set("Content-Type", parts.FormDataContentType())
	tr := &http.Transport{DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 8192, DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		if network != "tcp" || addr != "nelvi-native-local:80" {
			return nil, errors.New("P8_CONTROL_TARGET_DENIED")
		}
		return u.dial(ctx)
	}}
	defer tr.CloseIdleConnections()
	client := http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, e := client.Do(req)
	if e != nil {
		select {
		case sourceErr := <-done:
			if sourceErr != nil {
				return errors.Join(errors.New("P4_INSTALL_TRANSPORT_FAILED"), sourceErr)
			}
		default:
		}
		if ctx.Err() != nil {
			return errors.Join(errors.New("P4_INSTALL_TRANSPORT_FAILED"), ctx.Err())
		}
		return errors.New("P4_INSTALL_TRANSPORT_FAILED")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "application/json" {
		return readNativeAPKRuntimeFailure(resp)
	}
	select {
	case e = <-done:
		if e != nil {
			return e
		}
	case <-ctx.Done():
		return ctx.Err()
	}
	raw, e := io.ReadAll(io.LimitReader(resp.Body, nativeV2MaxBody+1))
	if e != nil || len(raw) > nativeV2MaxBody {
		return errors.New("P4_INSTALL_RESPONSE_BOUND")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(out) != nil || d.Decode(new(any)) != io.EOF {
		return errors.New("P4_INSTALL_RESPONSE_INVALID")
	}
	return ctx.Err()
}

// Local controller bridge for a future canonical Core install job. No HTTP
// endpoint or default resolver exposes it. It consumes only a verified
// scoped gateway source, never arbitrary direct downloads or guest URLs.
func (c *DockerController) installNativeV2Resolved(ctx context.Context, p nativeV2InstallRequest, manifest nar.NativeInstallSpec, scope networkgateway.NativeGatewayScope, pinned map[string]string, authorize func(context.Context) error) (out nativeV2Publication, result error) {
	if e := p.matchesManifest(manifest); e != nil {
		return out, e
	}
	ids, e := p.digests()
	if e != nil {
		return out, e
	}
	if len(ids) != len(pinned) {
		return out, errors.New("P4_INSTALL_SOURCE_MISMATCH")
	}
	for _, id := range ids {
		if pinned[id] == "" {
			return out, errors.New("P4_INSTALL_SOURCE_MISMATCH")
		}
	}
	result = c.withNativeV2InstallScope(ctx, p.Job, scope, authorize, func(run context.Context, u unixNativeV2Runtime, lease *networkgateway.NativeGatewayLease) error {
		source, e := lease.NativeAPKBlobSource(pinned)
		if e != nil {
			return e
		}
		out, e = u.install(run, p, source)
		return e
	})
	if result != nil {
		return nativeV2Publication{}, result
	}
	return out, nil
}

// Match the exact requested repositories and ensure every requested package
// appears in the trusted resolution. Dependencies may add packages, but only
// from requested repositories. This is not signature or dependency resolution:
// the canonical Core caller must verify the signed manifest and exact closure.
func (p nativeV2InstallRequest) matchesManifest(s nar.NativeInstallSpec) error {
	return p.matchesManifestPlan(s, true)
}

func (p nativeV2InstallRequest) matchesManifestPlan(s nar.NativeInstallSpec, resolved bool) error {
	bad := errors.New("P4_INSTALL_MANIFEST_RESOLUTION_MISMATCH")
	if s.Validate() != nil || s.Distribution != p.Distribution {
		return bad
	}
	var plan struct {
		Repositories      []struct{ ID string }
		Packages          []struct{ Name, Repository string }
		RequestedPackages []string
		Launcher          []string
	}
	if json.Unmarshal(p.Plan, &plan) != nil || (!resolved && len(plan.Packages) != 0) || !slices.Equal(plan.Launcher, s.Launcher) {
		return bad
	}
	repos := map[string]bool{}
	for _, r := range s.Repositories {
		repos[r] = true
	}
	if len(repos) != len(plan.Repositories) {
		return bad
	}
	seen := map[string]bool{}
	for _, r := range plan.Repositories {
		if !repos[r.ID] || seen[r.ID] {
			return bad
		}
		seen[r.ID] = true
	}
	packages := map[string]bool{}
	for _, v := range plan.Packages {
		if !repos[v.Repository] || v.Name == "" || packages[v.Name] {
			return bad
		}
		packages[v.Name] = true
	}
	// The resolver must retain the exact signed root set separately from
	// the dependency closure. Never let the closure become apk's world.
	if len(plan.RequestedPackages) != len(s.Packages) {
		return bad
	}
	requested := map[string]bool{}
	for _, name := range plan.RequestedPackages {
		if (resolved && !packages[name]) || requested[name] {
			return bad
		}
		requested[name] = true
	}
	for _, name := range s.Packages {
		if !requested[name] {
			return bad
		}
	}
	return nil
}

func (u unixNativeV2Runtime) install(ctx context.Context, p nativeV2InstallRequest, source func(context.Context, string) (io.ReadCloser, error)) (out nativeV2Publication, err error) {
	if err = u.transferAPK(ctx, p, source, true, &out); err != nil {
		return nativeV2Publication{}, err
	}
	if out.Version != 1 || out.Revision != p.Revision || !containerIDPattern.MatchString(out.RootDigest) || out.Budget != p.Budget {
		return nativeV2Publication{}, errors.New("P4_INSTALL_PUBLICATION_UNVERIFIED")
	}
	return out, nil
}

// One verified lease spans the operation. Loss of the canonical authority or
// gateway cancels all network and manager requests. No alternate transport.
func (c *DockerController) withNativeV2InstallScope(ctx context.Context, job string, scope networkgateway.NativeGatewayScope, authorize func(context.Context) error, operation func(context.Context, unixNativeV2Runtime, *networkgateway.NativeGatewayLease) error) (result error) {
	if authorize == nil || operation == nil || scope.Kind != "install" || scope.ID != job || c.cfg.NativeEgressParent == nil || !c.cfg.ManagedNativeEgress {
		return errors.New("P4_INSTALL_AUTHORITY_REQUIRED")
	}
	verify := func(ctx context.Context) error {
		if e := authorize(ctx); e != nil {
			return e
		}
		if e := c.nativeV2Ready(ctx); e != nil {
			return fmt.Errorf("P6_GATEWAY_GUARD_OR_SOCKET_LOST: %w", e)
		}
		return nil
	}
	if e := verify(ctx); e != nil {
		return e
	}
	u, ok := c.cfg.NativeV2.runtime.(unixNativeV2Runtime)
	if !ok {
		return errors.New("P4_INSTALL_TRANSPORT_UNAVAILABLE")
	}
	lease, e := networkgateway.OpenNativeGatewayLease(c.cfg.NativeEgressParent, scope, verify)
	if e != nil {
		return e
	}
	defer func() {
		clean, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer stop()
		if e := lease.Revoke(clean); e != nil {
			result = errors.Join(result, e)
		}
	}()
	run, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	go func() {
		select {
		case <-lease.Done():
			cancel()
		case <-run.Done():
		}
	}()
	if e = operation(run, u, lease); e != nil {
		if loss := lease.Check(); loss != nil {
			return errors.Join(e, loss)
		}
		return e
	}
	if e = lease.Check(); e != nil {
		return e
	}
	return verify(run)
}
