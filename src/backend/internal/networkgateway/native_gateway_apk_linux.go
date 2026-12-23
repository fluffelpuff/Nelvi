//go:build linux

package networkgateway

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"time"
)

var apkSourceDigest = regexp.MustCompile(`^[a-f0-9]{64}$`)

// NativeAPKBlobSource connects the P4 pinned-digest source contract to the
// dedicated P6 install-job transport. The trusted resolver supplies the exact
// URLs for authorized digests, not the app or package script. P4 still owns
// cumulative bytes, digest/signature/dependency verification and publication.
// This root-only source is never mounted into a worker or guest.
func (l *NativeGatewayLease) NativeAPKBlobSource(pinned map[string]string) (func(context.Context, string) (io.ReadCloser, error), error) {
	for id := range pinned {
		if !apkSourceDigest.MatchString(id) {
			return nil, errors.New("P6_APK_SOURCE_DIGEST_DENIED")
		}
	}
	return l.nativeAPKSource(pinned)
}

// NativeAPKRepositorySource is only for the trusted resolver acquiring an
// approved index or archive whose digest is not known yet. The caller must
// verify the signature/membership before accepting the bytes into a plan.
// It reuses the same exact URL allowlist, root-peer and lease checks.
func (l *NativeGatewayLease) NativeAPKRepositorySource(approved map[string]string) (func(context.Context, string) (io.ReadCloser, error), error) {
	return l.nativeAPKSource(approved)
}

func (l *NativeGatewayLease) nativeAPKSource(pinned map[string]string) (func(context.Context, string) (io.ReadCloser, error), error) {
	if l == nil || l.scope.Kind != "install" || len(pinned) == 0 || len(pinned) > 4096 {
		return nil, errors.New("P6_APK_SOURCE_NOT_AUTHORIZED")
	}
	if err := l.Check(); err != nil {
		return nil, err
	}
	approved := make(map[string]string, len(pinned))
	for id, raw := range pinned {
		u, e := url.Parse(raw)
		if id == "" || len(id) > 512 || e != nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" || u.Fragment != "" || u.Host == "" || u.RawQuery != "" || u.ForceQuery || u.Path == "" || (u.Port() != "" && u.Port() != "443") || !l.scope.allows(net.JoinHostPort(u.Hostname(), "443")) {
			return nil, errors.New("P6_APK_SOURCE_TARGET_DENIED")
		}
		approved[id] = u.String()
	}
	// The stdlib performs SOCKS5h and verified HTTPS. Its only dial path is
	// the pinned private Unix socket; no direct TCP, proxy env or DNS fallback.
	const proxy = "nelvi-gateway.invalid:1080"
	tr := &http.Transport{
		Proxy: http.ProxyURL(&url.URL{Scheme: "socks5h", Host: proxy}),
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if network != "tcp" || addr != proxy || l.Check() != nil {
				return nil, errors.New("P6_APK_SOURCE_TRANSPORT_DENIED")
			}
			d := net.Dialer{Timeout: 2 * time.Second}
			c, e := d.DialContext(ctx, "unix", l.path)
			if e != nil {
				return nil, e
			}
			if verifyNativeHostPeer(c, 0, 0) != nil || l.Check() != nil {
				c.Close()
				return nil, errors.New("P6_APK_SOURCE_PEER_DENIED")
			}
			return c, nil
		},
		DisableKeepAlives: true, DisableCompression: true, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 10 * time.Second, MaxResponseHeaderBytes: 64 << 10,
	}
	client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return func(ctx context.Context, id string) (io.ReadCloser, error) {
		raw, ok := approved[id]
		if !ok || ctx == nil {
			return nil, errors.New("P6_APK_SOURCE_DIGEST_DENIED")
		}
		if err := l.Check(); err != nil {
			return nil, err
		}
		if _, ok = ctx.Deadline(); !ok {
			return nil, errors.New("P6_APK_SOURCE_DEADLINE_REQUIRED")
		}
		req, e := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
		if e != nil {
			return nil, errors.New("P6_APK_SOURCE_REQUEST_FAILED")
		}
		resp, e := client.Do(req)
		if e != nil {
			if lost := l.Check(); lost != nil {
				return nil, lost
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, errors.New("P6_APK_SOURCE_FETCH_FAILED")
		}
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Encoding") != "" || l.Check() != nil {
			resp.Body.Close()
			return nil, errors.New("P6_APK_SOURCE_RESPONSE_DENIED")
		}
		return resp.Body, nil
	}, nil
}
