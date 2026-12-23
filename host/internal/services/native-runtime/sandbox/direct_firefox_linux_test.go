package sandbox

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestFirefoxWindowPolicy(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "etc/firefox/policies/policies.json")
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	original := `{"policies":{"DisableAppUpdate":true,"Preferences":{"other.preference":{"Value":false,"Status":"default"},"browser.tabs.inTitlebar":{"Value":1,"Status":"default"}}}}`
	if err := os.WriteFile(path, []byte(original), 0444); err != nil {
		t.Fatal(err)
	}
	// Keep an independently held link to the original to detect in-place edits.
	lower := filepath.Join(root, "lower-original")
	if err := os.Link(path, lower); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := prepareFirefoxWindow(root, false); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct{ Policies map[string]json.RawMessage }
	if json.Unmarshal(raw, &doc) != nil || string(doc.Policies["DisableAppUpdate"]) != "true" {
		t.Fatalf("lost policy: %s", raw)
	}
	var prefs map[string]json.RawMessage
	if json.Unmarshal(doc.Policies["Preferences"], &prefs) != nil || string(prefs["browser.tabs.inTitlebar"]) != `{"Value":0,"Status":"locked"}` || string(prefs["other.preference"]) != `{"Value":false,"Status":"default"}` {
		t.Fatalf("incorrect prefs: %s", raw)
	}
	if st, e := os.Stat(path); e != nil || st.Mode().Perm() != 0444 {
		t.Fatalf("policy mode: %v %v", st, e)
	}
	if old, e := os.ReadFile(lower); e != nil || string(old) != original {
		t.Fatal("published file modified", e)
	}
}
func TestFirefoxWindowPolicyNewAndUnsafe(t *testing.T) {
	root := t.TempDir()
	if e := prepareFirefoxWindow(root, false); e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(root, "etc/firefox/policies/policies.json")
	if e := os.Remove(path); e != nil {
		t.Fatal(e)
	}
	outside := filepath.Join(t.TempDir(), "policy.json")
	if e := os.WriteFile(outside, []byte("untouched"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(outside, path); e != nil {
		t.Fatal(e)
	}
	if e := prepareFirefoxWindow(root, false); e == nil {
		t.Fatal("unsafe policy symlink accepted")
	}
	if raw, e := os.ReadFile(outside); e != nil || string(raw) != "untouched" {
		t.Fatal("external file modified", e)
	}
}

func TestNGSFirefoxOverlayPolicy(t *testing.T) {
	root := t.TempDir()
	gtk := filepath.Join(root, "etc/gtk-3.0/settings.ini")
	if err := os.MkdirAll(filepath.Dir(gtk), 0755); err != nil {
		t.Fatal(err)
	}
	original := "[Settings]\ngtk-theme-name=Adwaita\ngtk-decoration-layout=menu:minimize,maximize,close\n[Other]\nkey=value\n"
	if err := os.WriteFile(gtk, []byte(original), 0444); err != nil {
		t.Fatal(err)
	}
	lower := filepath.Join(root, "lower-gtk")
	if err := os.Link(gtk, lower); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := prepareFirefoxWindow(root, true); err != nil {
			t.Fatal(err)
		}
	}
	policy, err := os.ReadFile(filepath.Join(root, "etc/firefox/policies/policies.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Policies struct{ Preferences map[string]json.RawMessage }
	}
	if json.Unmarshal(policy, &doc) != nil || string(doc.Policies.Preferences["browser.tabs.inTitlebar"]) != `{"Value":1,"Status":"locked"}` || string(doc.Policies.Preferences["widget.gtk.non-native-titlebar-buttons.enabled"]) != `{"Value":false,"Status":"locked"}` {
		t.Fatalf("NGS policy %s", policy)
	}
	got, err := os.ReadFile(gtk)
	if err != nil || string(got) != "[Settings]\ngtk-decoration-layout=:\ngtk-theme-name=Adwaita\n[Other]\nkey=value\n" {
		t.Fatalf("GTK settings %q %v", got, err)
	}
	if got, err = os.ReadFile(lower); err != nil || string(got) != original {
		t.Fatal("published GTK settings changed")
	}
	if _, err = os.Stat(filepath.Join(root, "usr/share/themes/NelviNative/gtk-3.0/gtk.css")); err != nil {
		t.Fatal(err)
	}
}
