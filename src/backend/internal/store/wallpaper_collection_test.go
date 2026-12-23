package store

import "testing"

func TestWallpaperCollectionAcceptedBySettingsStore(t *testing.T) {
	for _, id := range []string{
		"collection-aurora-glas", "collection-blaue-seide", "collection-lichtbrise", "collection-violette-facetten",
		"collection-fliessende-wellen", "collection-sommerwiese", "collection-sanfte-huegel", "collection-morgenlicht",
		"collection-herbstgold", "collection-fruehlingsblumen", "collection-kuestenblick", "collection-fjordmorgen",
		"collection-bergsee", "collection-mondwiese", "collection-violette-daemmerung", "collection-sternennacht",
	} {
		if !validWallpaperID(id) {
			t.Errorf("Settings Store rejected bundled wallpaper %q", id)
		}
	}
	if validWallpaperID("collection-missing") {
		t.Fatal("Settings Store must reject unknown collection IDs")
	}
}
