package sandbox

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Read and replace only fixed manager-owned paths in the not-yet-started
// session overlay. Never change the published lower or persistent profile.
func readFirefoxOverlay(root, dest string) ([]byte, error) {
	if err := directEnsureTarget(root, dest, false); err != nil {
		return nil, err
	}
	f, err := os.Open(filepath.Join(root, dest))
	if err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if closeErr := f.Close(); err != nil || closeErr != nil || len(raw) > 1<<20 {
		return nil, errors.New("Firefox overlay configuration unreadable")
	}
	return raw, nil
}
func writeFirefoxOverlay(root, dest string, raw []byte) error {
	if err := directEnsureTarget(root, dest, false); err != nil {
		return err
	}
	path := filepath.Join(root, dest)
	f, err := os.CreateTemp(filepath.Dir(path), ".nelvi-firefox-")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err = f.Write(raw); err == nil {
		err = f.Chmod(0444)
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if err = os.Rename(name, path); err != nil {
		return err
	}
	_, err = guestAccessPath(root, dest, 0004)
	return err
}

// Firefox's GTK system mode can produce a fallback headerbar on Wayland.
// Client mode with tabs in the titlebar replaces that header by Firefox's
// own tab strip. GTK's native button layout and the private GTK theme below
// request no client window controls, shadow or outside border. This is a
// compatibility policy for the verified Firefox launcher, not a claim that
// the client negotiated XDG SSD. The ordinary VNC path stays unchanged.
func prepareFirefoxWindow(root string, ngs bool) error {
	const dest = "/etc/firefox/policies/policies.json"
	raw, err := readFirefoxOverlay(root, dest)
	if err != nil {
		return err
	}
	doc := map[string]json.RawMessage{}
	if len(raw) > 0 && (json.Unmarshal(raw, &doc) != nil || doc == nil) {
		return errors.New("Firefox policy invalid")
	}
	policies := map[string]json.RawMessage{}
	if v, ok := doc["policies"]; ok && (json.Unmarshal(v, &policies) != nil || policies == nil) {
		return errors.New("Firefox policies invalid")
	}
	prefs := map[string]json.RawMessage{}
	if v, ok := policies["Preferences"]; ok && (json.Unmarshal(v, &prefs) != nil || prefs == nil) {
		return errors.New("Firefox preferences invalid")
	}
	prefs["browser.tabs.inTitlebar"] = json.RawMessage(`{"Value":0,"Status":"locked"}`)
	if ngs {
		prefs["browser.tabs.inTitlebar"] = json.RawMessage(`{"Value":1,"Status":"locked"}`)
		prefs["widget.gtk.non-native-titlebar-buttons.enabled"] = json.RawMessage(`{"Value":false,"Status":"locked"}`)
	}
	policies["Preferences"], err = json.Marshal(prefs)
	if err != nil {
		return err
	}
	doc["policies"], err = json.Marshal(policies)
	if err != nil {
		return err
	}
	raw, err = json.Marshal(doc)
	if err != nil {
		return err
	}
	if err = writeFirefoxOverlay(root, dest, raw); err != nil {
		return err
	}
	if !ngs {
		return nil
	}
	const settings = "/etc/gtk-3.0/settings.ini"
	raw, err = readFirefoxOverlay(root, settings)
	if err != nil {
		return err
	}
	if err = writeFirefoxOverlay(root, settings, firefoxGTKSettings(raw)); err != nil {
		return err
	}
	// GTK_THEME is scoped to the verified NGS Firefox invocation; use GTK's
	// bundled Adwaita base, not an injected library or modification of app pixels.
	const theme = "/usr/share/themes/NelviNative/gtk-3.0/gtk.css"
	return writeFirefoxOverlay(root, theme, []byte(`@import url("resource:///org/gtk/libgtk/theme/Adwaita/gtk-contained.css");
window.csd, window.csd decoration, window.solid-csd decoration {
  border-radius: 0; box-shadow: none; border-width: 0; margin: 0;
}
`))
}

// Modify only the gtk-decoration-layout entry in [Settings]. Retain other
// system settings and sections; a session-private policy does not edit HOME.
func firefoxGTKSettings(raw []byte) []byte {
	var out []string
	section := ""
	found := false
	for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			section = strings.TrimSpace(trimmed[1 : len(trimmed)-1])
			out = append(out, line)
			if section == "Settings" && !found {
				out = append(out, "gtk-decoration-layout=:")
				found = true
			}
			continue
		}
		if section == "Settings" {
			if key, _, ok := strings.Cut(trimmed, "="); ok && strings.TrimSpace(key) == "gtk-decoration-layout" {
				continue
			}
		}
		out = append(out, line)
	}
	if !found {
		out = append(out, "[Settings]", "gtk-decoration-layout=:")
	}
	return []byte(strings.TrimRight(strings.Join(out, "\n"), "\n") + "\n")
}
