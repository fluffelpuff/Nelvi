//go:build nelvi_native_lab

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"nelvi/internal/buildinfo"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Only fixed generated modules and vectors are served, from a private temporary
// directory. No source tree access, production session or runtime authority.
var graphicsAssets = map[string]bool{
	"build/frontend/src/app/nelvi-version.js":                          true,
	"build/tools/native-graphics/ngw-lab-test.js":                      true,
	"build/tools/native-graphics/ngw-protocol-test.js":                 true,
	"build/frontend/src/app/apps/runtime/ngw/graphics.js":              true,
	"build/frontend/src/app/apps/runtime/ngw/compression.js":           true,
	"build/frontend/src/vendor/novnc/vendor/pako/lib/zlib/inflate.js":  true,
	"build/frontend/src/vendor/novnc/vendor/pako/lib/zlib/zstream.js":  true,
	"build/frontend/src/vendor/novnc/vendor/pako/lib/zlib/adler32.js":  true,
	"build/frontend/src/vendor/novnc/vendor/pako/lib/zlib/crc32.js":    true,
	"build/frontend/src/vendor/novnc/vendor/pako/lib/zlib/inffast.js":  true,
	"build/frontend/src/vendor/novnc/vendor/pako/lib/zlib/inftrees.js": true,
	"build/frontend/src/vendor/novnc/vendor/pako/lib/utils/common.js":  true,
	"build/frontend/src/app/apps/runtime/ngw/live.js":                  true,
	"build/frontend/src/app/apps/runtime/ngw/view.js":                  true,
	"build/frontend/src/app/apps/runtime/ngw/renderers.js":             true,
	"build/frontend/src/app/apps/runtime/ngw/wire.js":                  true,
	"build/frontend/src/app/apps/runtime/ngw/rtc.js":                   true,
	"build/frontend/src/app/apps/runtime/ngw/media.js":                 true,
	"build/frontend/src/app/apps/runtime/ngw/playback.worklet.js":      true,
	"vectors/welcome.bin": true, "vectors/snapshot.bin": true, "vectors/full.bin": true, "vectors/ready.bin": true, "vectors/damage.bin": true, "vectors/expected.bin": true, "vectors/initial.bin": true,
	"vectors/media-welcome.bin": true, "vectors/media-format.bin": true, "vectors/media-pcm.bin": true,
	"vectors/compressed-welcome.bin": true, "vectors/compressed-snapshot.bin": true, "vectors/compressed-full.bin": true, "vectors/compressed-ready.bin": true, "vectors/compressed-damage.bin": true, "vectors/compressed-expected.bin": true,
}

func verifyLabSourceVersion(root string) error {
	data, err := os.ReadFile(filepath.Join(root, "VERSION"))
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(data)) != buildinfo.Version {
		return fmt.Errorf("Native Lab version mismatch: UI %s, source %s; start Lab from the matching extracted release", buildinfo.Version, strings.TrimSpace(string(data)))
	}
	return nil
}

func (u *labUI) closeGraphicsTest() {
	u.graphicsMu.Lock()
	defer u.graphicsMu.Unlock()
	if u.graphicsRoot != "" {
		_ = os.RemoveAll(u.graphicsRoot)
		u.graphicsRoot = ""
	}
}
func (u *labUI) graphicsTest(w http.ResponseWriter, r *http.Request, p, origin string) {
	if p == "prepare" {
		if r.Method != "POST" || r.Header.Get("Origin") != origin {
			http.Error(w, "local origin and POST required", 403)
			return
		}
		if !u.graphicsMu.TryLock() {
			http.Error(w, "graphics test already preparing", 409)
			return
		}
		defer u.graphicsMu.Unlock()
		// Reuse a successful immutable build for this local UI lifetime. Restart the
		// UI to pick up source changes. The original VNC path never needs this build.
		w.Header().Set("Content-Type", "application/json")
		result := struct {
			OK      bool   `json:"ok"`
			Output  string `json:"output"`
			Version string `json:"version"`
		}{false, "", buildinfo.Version}
		defer func() {
			if !result.OK {
				w.WriteHeader(503)
			}
			_ = json.NewEncoder(w).Encode(result)
		}()
		if e := verifyLabSourceVersion(u.root); e != nil {
			result.Output = e.Error()
			return
		}
		if u.graphicsRoot != "" {
			result.OK = true
			result.Output = u.graphicsOutput + "\nVorbereitete Go-/NGW-Testdaten dieser Lab-Sitzung"
			return
		}
		dir, e := os.MkdirTemp("", "nelvi-lab-ngw-")
		if e != nil {
			result.Output = e.Error()
			return
		}
		defer func() {
			if !result.OK {
				_ = os.RemoveAll(dir)
			}
		}()
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, "bash", filepath.Join(u.root, "src/tools/test-native-graphics-ngw.sh"), "--prepare-lab", dir)
		cmd.Dir = u.root
		out := &tailBuffer{}
		cmd.Stdout, cmd.Stderr = out, out
		e = cmd.Run()
		result.Output = "Native Lab " + buildinfo.Version + "\n" + string(out.data)
		if e != nil {
			result.Output += "\n" + e.Error()
			return
		}
		for name := range graphicsAssets {
			f := filepath.Join(dir, name)
			st, err := os.Lstat(f)
			if err != nil || !st.Mode().IsRegular() || st.Size() > 2<<20 {
				result.Output += "\nMissing or invalid graphics test asset: " + name
				return
			}
		}
		canonical, err := filepath.EvalSymlinks(dir)
		if err != nil {
			result.Output += err.Error()
			return
		}
		u.graphicsRoot = canonical
		u.graphicsOutput = result.Output
		result.OK = true
		return
	}
	if r.Method != "GET" || !graphicsAssets[p] {
		http.NotFound(w, r)
		return
	}
	u.graphicsMu.Lock()
	defer u.graphicsMu.Unlock()
	if u.graphicsRoot == "" {
		http.NotFound(w, r)
		return
	}
	name := filepath.Join(u.graphicsRoot, p)
	resolved, e := filepath.EvalSymlinks(name)
	st, se := os.Lstat(name)
	if e != nil || se != nil || resolved != name || !st.Mode().IsRegular() || st.Size() > 2<<20 {
		http.NotFound(w, r)
		return
	}
	if filepath.Ext(name) == ".js" {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	http.ServeFile(w, r, name)
}
