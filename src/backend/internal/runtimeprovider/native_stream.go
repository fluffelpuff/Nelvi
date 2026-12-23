package runtimeprovider

import (
	"errors"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strings"
)

var nativeStreamID = regexp.MustCompile(`^session-[a-f0-9]{24}$`)

func ValidNativeStreamID(id string) bool { return nativeStreamID.MatchString(id) }

// NativeStreamProxy forwards only a WebSocket upgrade to a private configured endpoint.
func NativeStreamProxy(endpoint, path, authorization string, transport http.RoundTripper) (*httputil.ReverseProxy, error) {
	target, err := url.Parse(endpoint)
	if err != nil || target == nil || (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" || target.User != nil || target.RawQuery != "" || target.Fragment != "" {
		return nil, errors.New("invalid native stream endpoint")
	}
	if !strings.HasPrefix(path, "/") || strings.ContainsAny(path, "?#") {
		return nil, errors.New("invalid native stream path")
	}
	return &httputil.ReverseProxy{Transport: transport, Rewrite: func(p *httputil.ProxyRequest) {
		p.SetURL(target)
		p.Out.URL.Path = strings.TrimRight(target.Path, "/") + path
		p.Out.URL.RawPath = ""
		p.Out.URL.RawQuery = ""
		p.Out.Host = target.Host
		p.Out.Header = make(http.Header)
		for _, h := range []string{"Sec-WebSocket-Key", "Sec-WebSocket-Version"} {
			p.Out.Header[h] = append([]string(nil), p.In.Header.Values(h)...)
		}
		for _, v := range p.In.Header.Values("Sec-WebSocket-Protocol") {
			for _, name := range strings.Split(v, ",") {
				if strings.TrimSpace(name) == "binary" {
					p.Out.Header.Set("Sec-WebSocket-Protocol", "binary")
				}
			}
		}
		p.Out.Header.Set("Connection", "Upgrade")
		p.Out.Header.Set("Upgrade", "websocket")
		p.Out.Header.Set("Authorization", authorization)
	}, ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
		http.Error(w, "native stream unavailable", http.StatusBadGateway)
	}}, nil
}
func NativeStreamUpgrade(r *http.Request) bool {
	return r.Method == http.MethodGet && strings.EqualFold(r.Header.Get("Upgrade"), "websocket") && r.URL.RawQuery == "" && r.URL.RawPath == "" && r.Header.Get("Sec-WebSocket-Version") == "13"
}
