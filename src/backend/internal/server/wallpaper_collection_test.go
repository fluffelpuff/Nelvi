package server

import "testing"

// Collection IDs must pass the same API validation as built-in procedural IDs.
func TestWallpaperCollectionAcceptedBySettingsAPI(t *testing.T) {
	ids := []string{
		"collection-aurora-glas", "collection-blaue-seide", "collection-lichtbrise", "collection-violette-facetten",
		"collection-fliessende-wellen", "collection-sommerwiese", "collection-sanfte-huegel", "collection-morgenlicht",
		"collection-herbstgold", "collection-fruehlingsblumen", "collection-kuestenblick", "collection-fjordmorgen",
		"collection-bergsee", "collection-mondwiese", "collection-violette-daemmerung", "collection-sternennacht",
	}
	for _, id := range ids {
		if !validWallpaperID(id) {
			t.Errorf("Settings API rejected bundled wallpaper %q", id)
		}
	}
	for _, id := range []string{"", "collection-unknown", "../../foo.svg", "https://example.org/test.svg"} {
		if validWallpaperID(id) {
			t.Errorf("Settings API accepted invalid wallpaper %q", id)
		}
	}
}
