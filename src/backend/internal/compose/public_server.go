package compose

import (
	"encoding/json"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// The pages are Nexa programs: 'wasm-unsafe-eval' lets the browser compile the
// Nexa VM, and the VM runs in a worker that is created from a blob address.
const composeDocumentCSP = "default-src 'none'; script-src 'self' 'wasm-unsafe-eval'; style-src 'self' 'unsafe-inline'; img-src 'self' data: https:; font-src 'self'; connect-src 'self'; worker-src 'self' blob:; object-src 'none'; base-uri 'self'; form-action 'none'; frame-ancestors 'none'; frame-src 'none'; child-src 'none'"

// PublicHandler only serves the independently built Compose public frontend.
// It does not expose Workspace admin routes or internal Core APIs.
func PublicHandler(root, version string, isReady func() bool) http.Handler {
	root, _ = filepath.Abs(root)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		w.Header().Set("Content-Security-Policy", composeDocumentCSP)
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		switch r.URL.Path {
		case "/_nelvi/compose/healthz":
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			_ = json.NewEncoder(w).Encode(map[string]string{"service": "nelvi-compose", "status": "alive", "version": version})
			return
		case "/_nelvi/compose/readyz":
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			if isReady == nil || !isReady() {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"status":"unavailable"}`))
				return
			}
			_, _ = w.Write([]byte(`{"status":"ready"}`))
			return
		}
		// Never SPA-fallback on private, API or dot-file URLs.
		if strings.HasPrefix(r.URL.Path, "/_nelvi/") || strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/ws") {
			http.NotFound(w, r)
			return
		}
		clean := path.Clean("/" + r.URL.Path)
		for _, part := range strings.Split(clean, "/") {
			if strings.HasPrefix(part, ".") && part != "." {
				http.NotFound(w, r)
				return
			}
		}
		if clean == "/" {
			clean = "/index.html"
		}
		if clean != "/index.html" && strings.HasSuffix(clean, "/") {
			http.NotFound(w, r)
			return
		}
		rel := strings.TrimPrefix(clean, "/")
		target := filepath.Join(root, filepath.FromSlash(rel))
		info, err := os.Stat(target)
		if err != nil || !info.Mode().IsRegular() {
			http.NotFound(w, r)
			return
		}
		if rel == "index.html" {
			w.Header().Set("Cache-Control", "no-store")
		} else {
			w.Header().Set("Cache-Control", "public, max-age=3600")
		}
		// The image build stores compressed copies; the Nexa VM alone is several MB.
		if packed, statErr := os.Stat(target + ".gz"); statErr == nil && packed.Mode().IsRegular() {
			w.Header().Set("Vary", "Accept-Encoding")
			if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
				w.Header().Set("Content-Type", mime.TypeByExtension(filepath.Ext(target)))
				w.Header().Set("Content-Encoding", "gzip")
				target, info = target+".gz", packed
			}
		}
		file, err := os.Open(target)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer file.Close()
		http.ServeContent(w, r, filepath.Base(target), info.ModTime(), file)
	})
}
