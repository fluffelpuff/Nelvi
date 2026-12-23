// Package preview provides an offline, loopback-only developer preview.
// It embeds the Angular project nelvi-ndk-preview, which runs the compiled program
// with the window component and the tags of the Workspace.
package preview

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"nelvi/internal/narsource"
)

//go:embed web
var content embed.FS

type Snapshot struct {
	Revision     uint64            `json:"revision"`
	OK           bool              `json:"ok"`
	Error        string            `json:"error,omitempty"`
	AppID        string            `json:"appId,omitempty"`
	AppName      string            `json:"appName,omitempty"`
	Program      []byte            `json:"program,omitempty"`
	Translations map[string]string `json:"translations,omitempty"`
	Windows      []Window          `json:"windows,omitempty"`
}
type Window struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Initial bool   `json:"initial"`
	Width   int    `json:"width,omitempty"`
	Height  int    `json:"height,omitempty"`
}

type Server struct {
	mu          sync.RWMutex
	latest      Snapshot
	subscribers map[chan uint64]struct{}
}

func New() *Server { return &Server{subscribers: make(map[chan uint64]struct{})} }

func (s *Server) Snapshot() Snapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := s.latest
	result.Windows = append([]Window(nil), result.Windows...)
	return result
}
func (s *Server) Publish(snapshot Snapshot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot.Revision = s.latest.Revision + 1
	s.latest = snapshot
	for ch := range s.subscribers {
		select {
		case ch <- snapshot.Revision:
		default:
		}
	}
}
func BuildSnapshot(source, output string, build func(string, string, io.Writer) error, out io.Writer) Snapshot {
	if err := build(source, output, out); err != nil {
		return Snapshot{Error: err.Error()}
	}
	doc, err := narsource.BuildApp(source)
	if err != nil {
		return Snapshot{Error: err.Error()}
	}
	result := Snapshot{OK: true, AppID: doc.ID, AppName: doc.Metadata.Name}
	for _, w := range doc.App.Windows {
		result.Windows = append(result.Windows, Window{ID: w.ID, Title: w.Title, Initial: w.Initial, Width: int(w.Width), Height: int(w.Height)})
		// All windows of a source project run the same program.
		if program, ok := doc.Resource(w.UI); ok {
			result.Program = program.Content
		}
	}
	if result.Program == nil {
		return Snapshot{Error: "This app has no Nexa program to preview"}
	}
	var locale struct{ DefaultLocale string }
	if meta, ok := doc.Resource("locale.meta"); ok {
		if err := json.Unmarshal(meta.Content, &locale); err != nil {
			return Snapshot{Error: err.Error()}
		}
	}
	if texts, ok := doc.Resource("locale." + strings.ToLower(locale.DefaultLocale)); ok {
		if err := json.Unmarshal(texts.Content, &result.Translations); err != nil {
			return Snapshot{Error: err.Error()}
		}
	}
	return result
}
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/preview", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(s.Snapshot())
	})
	mux.HandleFunc("GET /events", func(w http.ResponseWriter, r *http.Request) {
		f, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "Streaming unavailable", 500)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Accel-Buffering", "no")
		ch := make(chan uint64, 1)
		s.mu.Lock()
		s.subscribers[ch] = struct{}{}
		initial := s.latest.Revision
		s.mu.Unlock()
		defer func() { s.mu.Lock(); delete(s.subscribers, ch); s.mu.Unlock() }()
		fmt.Fprintf(w, "event: reload\ndata: %d\n\n", initial)
		f.Flush()
		heartbeat := time.NewTicker(15 * time.Second)
		defer heartbeat.Stop()
		for {
			select {
			case rev := <-ch:
				fmt.Fprintf(w, "event: reload\ndata: %d\n\n", rev)
				f.Flush()
			case <-heartbeat.C:
				fmt.Fprint(w, ": alive\n\n")
				f.Flush()
			case <-r.Context().Done():
				return
			}
		}
	})
	assets, _ := fs.Sub(content, "web")
	fileServer := http.FileServer(http.FS(assets))
	mux.Handle("GET /", fileServer)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The local preview is intentionally not accessible from arbitrary origins.
		if r.Host == "" || !localHost(r.Host) {
			http.Error(w, "Invalid preview host", http.StatusForbidden)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+r.Host {
			http.Error(w, "Cross-origin request rejected", http.StatusForbidden)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self' 'wasm-unsafe-eval'; worker-src 'self' blob:; style-src 'self' 'unsafe-inline'; connect-src 'self'; img-src 'self' data: blob:; font-src 'self' data:; object-src 'none'; base-uri 'self'; form-action 'none'; frame-ancestors 'none'")
		mux.ServeHTTP(w, r)
	})
}
func localHost(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	return host == "localhost" || host == "127.0.0.1" || host == "[::1]" || host == "::1"
}
func digest(dir string) ([32]byte, error) {
	h := sha256.New()
	err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == "dist" || entry.Name() == "node_modules" || entry.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		if _, err := io.WriteString(h, path+"\x00"); err != nil {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		_, cpErr := io.Copy(h, f)
		closeErr := f.Close()
		if cpErr != nil {
			return cpErr
		}
		return closeErr
	})
	var sum [32]byte
	if err == nil {
		copy(sum[:], h.Sum(nil))
	}
	return sum, err
}

// Run publishes changes (including failed builds) and cleans up the server at shutdown.
func Run(ctx context.Context, source, output string, port int, out io.Writer, build func(string, string, io.Writer) error) error {
	if port < 0 || port > 65535 {
		return errors.New("preview port must be between 0 and 65535")
	}
	if _, err := content.Open("web/index.html"); err != nil {
		return errors.New("this ndk was built without the preview; build it with python3 ndk/tools/release.py")
	}
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return err
	}
	defer listener.Close()
	srv := New()
	srv.Publish(BuildSnapshot(source, output, build, out))
	server := &http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 5 * time.Second}
	serving := make(chan error, 1)
	go func() {
		err := server.Serve(listener)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		serving <- err
	}()
	_, _ = fmt.Fprintf(out, "NDK Developer Preview: http://%s/\nOffline, loopback only; Ctrl+C stops. Core permissions and backend APIs are NOT emulated.\n", listener.Addr())
	last, err := digest(source)
	if err != nil {
		_ = server.Shutdown(context.Background())
		return err
	}
	tick := time.NewTicker(550 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			return server.Shutdown(stopCtx)
		case err := <-serving:
			return err
		case <-tick.C:
			next, err := digest(source)
			if err != nil {
				_, _ = fmt.Fprintf(out, "Source scan: %v\n", err)
				continue
			}
			if next != last {
				last = next
				srv.Publish(BuildSnapshot(source, output, build, out))
			}
		}
	}
}
