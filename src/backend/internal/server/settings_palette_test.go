package server

import "testing"

func TestNelviFixedPersonalColorChoices(t *testing.T) {
	for _, value := range []string{"#645ec1", "#267bca", "#269e89", "#cd813f", "#c34f7e", "#7d8491"} {
		if !validUserAccentChoice(value, "#123456") {
			t.Fatalf("missing allowed accent %q", value)
		}
	}
	for _, value := range []string{"#344b70", "#26394f", "#566b85", "#63705e", "#84667b", "#93765e"} {
		if !validUserBackgroundChoice(value, "#ffffff") {
			t.Fatalf("missing allowed background %q", value)
		}
	}
	if validUserAccentChoice("#344b70", "#abcdef") || validUserBackgroundChoice("#645ec1", "#abcdef") {
		t.Fatal("accent and background palettes must be independent")
	}
	for _, value := range []string{"red", "#ff0000", "#12345g", "#123456;color:red"} {
		if validUserAccentChoice(value, "#abcdef") || validUserBackgroundChoice(value, "#abcdef") {
			t.Fatalf("unsupported color accepted %q", value)
		}
	}
	if !validUserAccentChoice("#abcdef", "#ABCDEF") || !validUserBackgroundChoice("#123456", "#123456") {
		t.Fatal("unchanged existing legacy colors must remain savable")
	}
}
