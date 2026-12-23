package networkgateway

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const userAgent = "Nelvi-Network-Gateway/1"

type Error struct {
	Code      string
	Message   string
	Retryable bool
	Cause     error
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}
func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func fail(code, message string, retryable bool, cause error) error {
	return &Error{Code: code, Message: message, Retryable: retryable, Cause: cause}
}

func ErrorCode(err error) string {
	var typed *Error
	if errors.As(err, &typed) {
		return typed.Code
	}
	return "NETWORK_FAILED"
}
func Retryable(err error) bool {
	var typed *Error
	return errors.As(err, &typed) && typed.Retryable
}

type Target struct {
	Host               string   `json:"host"`
	Schemes            []string `json:"schemes"`
	Ports              []int    `json:"ports"`
	Methods            []string `json:"methods"`
	AllowPrivate       bool     `json:"allowPrivate,omitempty"`
	RateLimitPerMinute int      `json:"rateLimitPerMinute,omitempty"`
	MaxResponseBytes   int64    `json:"maxResponseBytes,omitempty"`
}

type Policy struct {
	ConsumerKind string   `json:"consumerKind"`
	ConsumerID   string   `json:"consumerId"`
	BundleID     string   `json:"bundleId,omitempty"`
	Targets      []Target `json:"targets"`
}

type SecretHeader struct {
	Name      string `json:"name"`
	Reference string `json:"secret"`
	Prefix    string `json:"prefix,omitempty"`
	Suffix    string `json:"suffix,omitempty"`
}

type Request struct {
	Method        string            `json:"method"`
	URL           string            `json:"url"`
	Headers       map[string]string `json:"headers,omitempty"`
	Body          []byte            `json:"-"`
	SecretHeaders []SecretHeader    `json:"secretHeaders,omitempty"`
}

type Response struct {
	Status        int                 `json:"status"`
	StatusText    string              `json:"statusText"`
	Headers       map[string][]string `json:"headers"`
	BodyBase64    string              `json:"bodyBase64"`
	Bytes         int                 `json:"bytes"`
	DurationMs    int64               `json:"durationMs"`
	FinalURL      string              `json:"finalUrl"`
	RedirectCount int                 `json:"redirectCount"`
}

type AuditInfo struct {
	Method      string
	Scheme      string
	Host        string
	Port        int
	Path        string
	SecretCount int
}

type SecretResolver func(context.Context, SecretHeader) ([]byte, error)

type Resolver interface {
	LookupNetIP(context.Context, string, string) ([]netip.Addr, error)
}

type Config struct {
	Timeout            time.Duration
	DialTimeout        time.Duration
	MaxRequestBytes    int64
	MaxResponseBytes   int64
	MaxRedirects       int
	RateLimitPerMinute int
	Resolver           Resolver
}

type bucket struct {
	Window time.Time
	Count  int
}

type Gateway struct {
	cfg     Config
	rateMu  sync.Mutex
	buckets map[string]bucket
}

func New(cfg Config) *Gateway {
	if cfg.Timeout <= 0 {
		cfg.Timeout = 30 * time.Second
	}
	if cfg.DialTimeout <= 0 {
		cfg.DialTimeout = 10 * time.Second
	}
	if cfg.MaxRequestBytes <= 0 {
		cfg.MaxRequestBytes = 1024 * 1024
	}
	if cfg.MaxResponseBytes <= 0 {
		cfg.MaxResponseBytes = 4 * 1024 * 1024
	}
	if cfg.MaxRedirects < 0 {
		cfg.MaxRedirects = 0
	}
	if cfg.MaxRedirects == 0 {
		cfg.MaxRedirects = 5
	}
	if cfg.RateLimitPerMinute <= 0 {
		cfg.RateLimitPerMinute = 60
	}
	if cfg.Resolver == nil {
		cfg.Resolver = net.DefaultResolver
	}
	return &Gateway{cfg: cfg, buckets: map[string]bucket{}}
}

// Status is the static capability and limit report of the gateway.
type Status struct {
	Version                   string `json:"version"`
	DefaultTimeoutMs          int64  `json:"defaultTimeoutMs"`
	DialTimeoutMs             int64  `json:"dialTimeoutMs"`
	MaxRequestBytes           int64  `json:"maxRequestBytes"`
	DefaultMaxResponseBytes   int64  `json:"defaultMaxResponseBytes"`
	MaxRedirects              int    `json:"maxRedirects"`
	DefaultRateLimitPerMinute int    `json:"defaultRateLimitPerMinute"`
	ProxyMode                 string `json:"proxyMode"`
	CookieJar                 bool   `json:"cookieJar"`
	DNSValidation             string `json:"dnsValidation"`
}

func (g *Gateway) Status() Status {
	return Status{
		Version:                   "1",
		DefaultTimeoutMs:          g.cfg.Timeout.Milliseconds(),
		DialTimeoutMs:             g.cfg.DialTimeout.Milliseconds(),
		MaxRequestBytes:           g.cfg.MaxRequestBytes,
		DefaultMaxResponseBytes:   g.cfg.MaxResponseBytes,
		MaxRedirects:              g.cfg.MaxRedirects,
		DefaultRateLimitPerMinute: g.cfg.RateLimitPerMinute,
		ProxyMode:                 "disabled",
		CookieJar:                 false,
		DNSValidation:             "per-connection",
	}
}

func (g *Gateway) Do(ctx context.Context, policy Policy, input Request, resolve SecretResolver) (Response, AuditInfo, error) {
	started := time.Now()
	audit, target, parsed, err := g.prepare(policy, input)
	if err != nil {
		return Response{}, audit, err
	}
	if int64(len(input.Body)) > g.cfg.MaxRequestBytes {
		return Response{}, audit, fail("NETWORK_REQUEST_TOO_LARGE", fmt.Sprintf("request body exceeds %d bytes", g.cfg.MaxRequestBytes), false, nil)
	}
	limit := target.RateLimitPerMinute
	if limit <= 0 {
		limit = g.cfg.RateLimitPerMinute
	}
	if !g.takeRate(policy.ConsumerKind+"\x00"+policy.ConsumerID+"\x00"+target.Host, limit) {
		return Response{}, audit, fail("NETWORK_RATE_LIMITED", "network rate limit exceeded", true, nil)
	}

	reqCtx, cancel := context.WithTimeout(ctx, g.cfg.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, strings.ToUpper(strings.TrimSpace(input.Method)), parsed.String(), bytes.NewReader(input.Body))
	if err != nil {
		return Response{}, audit, fail("NETWORK_INVALID_REQUEST", "invalid network request", false, err)
	}
	req.Header.Set("User-Agent", userAgent)
	for name, value := range input.Headers {
		if err := setRequestHeader(req.Header, name, value); err != nil {
			return Response{}, audit, err
		}
	}
	if len(input.SecretHeaders) > 16 {
		return Response{}, audit, fail("NETWORK_INVALID_SECRET_BINDING", "at most 16 secret header bindings are allowed", false, nil)
	}
	audit.SecretCount = len(input.SecretHeaders)
	redactions := make([][]byte, 0, len(input.SecretHeaders)*2)
	for _, binding := range input.SecretHeaders {
		if resolve == nil {
			return Response{}, audit, fail("NETWORK_SECRET_UNAVAILABLE", "secret resolver is not configured", false, nil)
		}
		if err := validateHeaderName(binding.Name); err != nil {
			return Response{}, audit, err
		}
		if strings.ContainsAny(binding.Prefix+binding.Suffix, "\r\n") {
			return Response{}, audit, fail("NETWORK_INVALID_SECRET_BINDING", "secret header prefix/suffix contains newline", false, nil)
		}
		value, err := resolve(reqCtx, binding)
		if err != nil {
			return Response{}, audit, err
		}
		redactions = append(redactions, append([]byte(nil), value...))
		text := binding.Prefix + string(value) + binding.Suffix
		redactions = append(redactions, []byte(text))
		clear(value)
		req.Header.Set(http.CanonicalHeaderKey(binding.Name), text)
	}

	redirects := 0
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           g.dialContext(policy),
		ForceAttemptHTTP2:     true,
		DisableKeepAlives:     true,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:   g.cfg.DialTimeout,
		ResponseHeaderTimeout: g.cfg.Timeout,
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(next *http.Request, via []*http.Request) error {
			redirects = len(via)
			if len(via) > g.cfg.MaxRedirects {
				return fail("NETWORK_TOO_MANY_REDIRECTS", "redirect limit exceeded", false, nil)
			}
			_, _, _, err := g.prepare(policy, Request{Method: next.Method, URL: next.URL.String()})
			if err != nil {
				return err
			}
			// Never forward caller-supplied credentials across an origin change.
			if len(via) > 0 && !sameOrigin(via[len(via)-1].URL, next.URL) {
				next.Header.Del("Authorization")
				next.Header.Del("Proxy-Authorization")
				next.Header.Del("Cookie")
			}
			return nil
		},
	}
	res, err := client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(reqCtx.Err(), context.DeadlineExceeded) {
			return Response{}, audit, fail("NETWORK_TIMEOUT", "network request timed out", true, err)
		}
		var typed *Error
		if errors.As(err, &typed) {
			return Response{}, audit, typed
		}
		return Response{}, audit, fail("NETWORK_UPSTREAM_ERROR", "upstream request failed", true, err)
	}
	defer res.Body.Close()
	maxBytes := target.MaxResponseBytes
	if maxBytes <= 0 || maxBytes > g.cfg.MaxResponseBytes {
		maxBytes = g.cfg.MaxResponseBytes
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxBytes+1))
	if err != nil {
		return Response{}, audit, fail("NETWORK_RESPONSE_READ_FAILED", "failed to read upstream response", true, err)
	}
	if int64(len(body)) > maxBytes {
		return Response{}, audit, fail("NETWORK_RESPONSE_TOO_LARGE", fmt.Sprintf("upstream response exceeds %d bytes", maxBytes), false, nil)
	}
	body = redactBytes(body, redactions)
	responseHeaders := map[string][]string{}
	for name, values := range res.Header {
		if responseHeaderAllowed(name) {
			responseHeaders[name] = redactHeaderValues(values, redactions)
		}
	}
	finalURL := res.Request.URL.Scheme + "://" + res.Request.URL.Host + res.Request.URL.EscapedPath()
	if res.Request.URL.RawQuery != "" {
		finalURL += "?" + res.Request.URL.RawQuery
	}
	return Response{
		Status:        res.StatusCode,
		StatusText:    http.StatusText(res.StatusCode),
		Headers:       responseHeaders,
		BodyBase64:    base64.StdEncoding.EncodeToString(body),
		Bytes:         len(body),
		DurationMs:    time.Since(started).Milliseconds(),
		FinalURL:      finalURL,
		RedirectCount: redirects,
	}, audit, nil
}

func (g *Gateway) prepare(policy Policy, input Request) (AuditInfo, Target, *url.URL, error) {
	method := strings.ToUpper(strings.TrimSpace(input.Method))
	if method == "" {
		method = http.MethodGet
	}
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
	default:
		return AuditInfo{Method: method}, Target{}, nil, fail("NETWORK_METHOD_NOT_ALLOWED", "HTTP method is not supported by the gateway", false, nil)
	}
	parsed, err := url.Parse(strings.TrimSpace(input.URL))
	if err != nil || parsed == nil || !parsed.IsAbs() || parsed.Host == "" {
		return AuditInfo{Method: method}, Target{}, nil, fail("NETWORK_INVALID_URL", "absolute http/https URL is required", false, err)
	}
	if parsed.User != nil || parsed.Fragment != "" {
		return AuditInfo{Method: method}, Target{}, nil, fail("NETWORK_INVALID_URL", "URL userinfo and fragments are not allowed", false, nil)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "https" && scheme != "http" {
		return AuditInfo{Method: method, Scheme: scheme}, Target{}, nil, fail("NETWORK_SCHEME_NOT_ALLOWED", "only http and https are supported", false, nil)
	}
	host := normalizeHost(parsed.Hostname())
	if host == "" {
		return AuditInfo{Method: method, Scheme: scheme}, Target{}, nil, fail("NETWORK_INVALID_URL", "URL host is required", false, nil)
	}
	port := defaultPort(scheme)
	if parsed.Port() != "" {
		value, err := strconv.Atoi(parsed.Port())
		if err != nil || value < 1 || value > 65535 {
			return AuditInfo{Method: method, Scheme: scheme, Host: host}, Target{}, nil, fail("NETWORK_INVALID_PORT", "URL port is invalid", false, err)
		}
		port = value
	}
	audit := AuditInfo{Method: method, Scheme: scheme, Host: host, Port: port, Path: parsed.EscapedPath()}
	if audit.Path == "" {
		audit.Path = "/"
	}
	target, ok := matchTarget(policy.Targets, host, scheme, port, method)
	if !ok {
		return audit, Target{}, nil, fail("NETWORK_TARGET_NOT_ALLOWED", "network target is not allowed by policy", false, nil)
	}
	if isLocalHostname(host) && !target.AllowPrivate {
		return audit, Target{}, nil, fail("NETWORK_PRIVATE_TARGET_BLOCKED", "local/private network target is blocked", false, nil)
	}
	if addr, err := netip.ParseAddr(host); err == nil && blockedAddr(addr) && !target.AllowPrivate {
		return audit, Target{}, nil, fail("NETWORK_PRIVATE_TARGET_BLOCKED", "local/private network target is blocked", false, nil)
	}
	return audit, target, parsed, nil
}

func (g *Gateway) dialContext(policy Policy) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, portText, err := net.SplitHostPort(address)
		if err != nil {
			return nil, fail("NETWORK_DIAL_FAILED", "invalid dial address", false, err)
		}
		host = normalizeHost(host)
		port, _ := strconv.Atoi(portText)
		target, ok := matchTargetAddress(policy.Targets, host, port)
		if !ok {
			return nil, fail("NETWORK_TARGET_NOT_ALLOWED", "dial target is not allowed by policy", false, nil)
		}
		addresses, err := g.resolve(ctx, host)
		if err != nil {
			return nil, err
		}
		for _, addr := range addresses {
			if blockedAddr(addr) && !target.AllowPrivate {
				return nil, fail("NETWORK_PRIVATE_TARGET_BLOCKED", "DNS resolved to a local/private address", false, nil)
			}
		}
		return dialResolved(ctx, network, portText, addresses, g.cfg.DialTimeout)
	}
}

func dialResolved(ctx context.Context, network, port string, addresses []netip.Addr, timeout time.Duration) (net.Conn, error) {
	dialer := net.Dialer{Timeout: timeout, KeepAlive: -1}
	var last error
	for _, addr := range addresses {
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(addr.String(), port))
		if err == nil {
			return conn, nil
		}
		last = err
	}
	return nil, fail("NETWORK_DIAL_FAILED", "could not connect to upstream host", true, last)
}

func (g *Gateway) resolve(ctx context.Context, host string) ([]netip.Addr, error) {
	if addr, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{addr.Unmap()}, nil
	}
	addresses, err := g.cfg.Resolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, fail("NETWORK_DNS_FAILED", "DNS lookup failed", true, err)
	}
	if len(addresses) == 0 {
		return nil, fail("NETWORK_DNS_FAILED", "DNS returned no addresses", true, nil)
	}
	out := make([]netip.Addr, 0, len(addresses))
	for _, addr := range addresses {
		if addr.IsValid() {
			out = append(out, addr.Unmap())
		}
	}
	if len(out) == 0 {
		return nil, fail("NETWORK_DNS_FAILED", "DNS returned no usable addresses", true, nil)
	}
	return out, nil
}

func (g *Gateway) takeRate(key string, limit int) bool {
	if limit <= 0 {
		return true
	}
	now := time.Now().UTC()
	window := now.Truncate(time.Minute)
	g.rateMu.Lock()
	defer g.rateMu.Unlock()
	b := g.buckets[key]
	if !b.Window.Equal(window) {
		b = bucket{Window: window}
	}
	if b.Count >= limit {
		g.buckets[key] = b
		return false
	}
	b.Count++
	g.buckets[key] = b
	if len(g.buckets) > 2048 {
		cutoff := window.Add(-2 * time.Minute)
		for candidate, item := range g.buckets {
			if item.Window.Before(cutoff) {
				delete(g.buckets, candidate)
			}
		}
	}
	return true
}

func matchTarget(targets []Target, host, scheme string, port int, method string) (Target, bool) {
	for _, target := range targets {
		if normalizeHost(target.Host) != host {
			continue
		}
		if !containsFold(defaultSchemes(target.Schemes), scheme) {
			continue
		}
		if !containsInt(defaultPorts(target.Ports, scheme), port) {
			continue
		}
		if !containsFold(defaultMethods(target.Methods), method) {
			continue
		}
		return normalizeTarget(target), true
	}
	return Target{}, false
}
func matchTargetAddress(targets []Target, host string, port int) (Target, bool) {
	for _, target := range targets {
		if normalizeHost(target.Host) != host {
			continue
		}
		schemes := defaultSchemes(target.Schemes)
		for _, scheme := range schemes {
			if containsInt(defaultPorts(target.Ports, scheme), port) {
				return normalizeTarget(target), true
			}
		}
	}
	return Target{}, false
}
func normalizeTarget(target Target) Target {
	target.Host = normalizeHost(target.Host)
	target.Schemes = defaultSchemes(target.Schemes)
	target.Methods = defaultMethods(target.Methods)
	return target
}
func defaultSchemes(values []string) []string {
	if len(values) == 0 {
		return []string{"https"}
	}
	return values
}
func defaultMethods(values []string) []string {
	if len(values) == 0 {
		return []string{http.MethodGet}
	}
	return values
}
func defaultPorts(values []int, scheme string) []int {
	if len(values) > 0 {
		return values
	}
	return []int{defaultPort(scheme)}
}
func defaultPort(scheme string) int {
	if strings.EqualFold(scheme, "https") {
		return 443
	}
	return 80
}
func containsFold(values []string, value string) bool {
	for _, item := range values {
		if strings.EqualFold(strings.TrimSpace(item), value) {
			return true
		}
	}
	return false
}
func containsInt(values []int, value int) bool {
	for _, item := range values {
		if item == value {
			return true
		}
	}
	return false
}
func normalizeHost(host string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
}
func isLocalHostname(host string) bool {
	host = normalizeHost(host)
	return host == "localhost" || strings.HasSuffix(host, ".localhost")
}
func blockedAddr(addr netip.Addr) bool {
	addr = addr.Unmap()
	return !addr.IsGlobalUnicast() || addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified()
}
func setRequestHeader(header http.Header, name, value string) error {
	if err := validateHeaderName(name); err != nil {
		return err
	}
	if strings.ContainsAny(value, "\r\n") {
		return fail("NETWORK_INVALID_HEADER", "header value contains newline", false, nil)
	}
	canonical := http.CanonicalHeaderKey(name)
	switch canonical {
	case "Host", "Connection", "Proxy-Connection", "Keep-Alive", "Transfer-Encoding", "Upgrade", "Trailer", "Te", "Proxy-Authorization":
		return fail("NETWORK_HEADER_NOT_ALLOWED", "hop-by-hop or transport header is not allowed", false, nil)
	case "User-Agent":
		return fail("NETWORK_HEADER_NOT_ALLOWED", "User-Agent is controlled by Nelvi", false, nil)
	}
	header.Set(canonical, value)
	return nil
}
func validateHeaderName(name string) error {
	name = strings.TrimSpace(name)
	if name == "" || strings.ContainsAny(name, "\r\n:") {
		return fail("NETWORK_INVALID_HEADER", "invalid header name", false, nil)
	}
	for _, r := range name {
		if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || strings.ContainsRune("!#$%&'*+-.^_`|~", r)) {
			return fail("NETWORK_INVALID_HEADER", "invalid header name", false, nil)
		}
	}
	return nil
}
func responseHeaderAllowed(name string) bool {
	switch http.CanonicalHeaderKey(name) {
	case "Set-Cookie", "Set-Cookie2", "Proxy-Authenticate", "Connection", "Transfer-Encoding", "Upgrade", "Trailer":
		return false
	default:
		return true
	}
}
func redactBytes(value []byte, secrets [][]byte) []byte {
	result := append([]byte(nil), value...)
	for _, secret := range secrets {
		if len(secret) == 0 {
			continue
		}
		result = bytes.ReplaceAll(result, secret, []byte("[REDACTED]"))
	}
	return result
}
func redactHeaderValues(values []string, secrets [][]byte) []string {
	result := make([]string, len(values))
	for i, value := range values {
		result[i] = string(redactBytes([]byte(value), secrets))
	}
	return result
}

func sameOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	return strings.EqualFold(a.Scheme, b.Scheme) && normalizeHost(a.Hostname()) == normalizeHost(b.Hostname()) && effectivePort(a) == effectivePort(b)
}
func effectivePort(u *url.URL) int {
	if u == nil {
		return 0
	}
	if u.Port() != "" {
		p, _ := strconv.Atoi(u.Port())
		return p
	}
	return defaultPort(u.Scheme)
}
