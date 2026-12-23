package server

import (
	"context"
	"testing"

	"nelvi/internal/nar"
	"nelvi/internal/store"
)

func TestNormalizeSupportedLocale(t *testing.T) {
	cases := map[string]string{
		"de": "de-DE", "de_AT": "de-DE", "DE-de": "de-DE",
		"en": "en-US", "en-GB": "en-US", "EN_us": "en-US",
		"fr-FR": "", "": "",
	}
	for input, want := range cases {
		if got := normalizeSupportedLocale(input); got != want {
			t.Fatalf("normalizeSupportedLocale(%q)=%q want %q", input, got, want)
		}
	}
}

func TestResolveLocalePrecedence(t *testing.T) {
	repository := testStore(t)
	user := store.PublicUser{ID: "locale-user", OrganizationID: "locale-org"}
	s := &Server{store: repository}

	if got := mustS1fResolveLocale(t, s, user, "de-AT"); got != "en-US" {
		t.Fatalf("product default=%q", got)
	}
	if _, err := repository.SetSetting(context.Background(), store.SettingScopeSystem, "", "ui", "locale", "en-US"); err != nil {
		t.Fatal(err)
	}
	if got := mustS1fResolveLocale(t, s, user, "de-DE"); got != "en-US" {
		t.Fatalf("system preference=%q", got)
	}
	if _, err := repository.SetSetting(context.Background(), store.SettingScopeOrganization, user.OrganizationID, "ui", "locale", "de-DE"); err != nil {
		t.Fatal(err)
	}
	if got := mustS1fResolveLocale(t, s, user, "en-US"); got != "de-DE" {
		t.Fatalf("organization preference=%q", got)
	}
	if _, err := repository.SetSetting(context.Background(), store.SettingScopeUser, user.ID, "ui", "locale", "en-US"); err != nil {
		t.Fatal(err)
	}
	if got := mustS1fResolveLocale(t, s, user, "de-DE"); got != "en-US" {
		t.Fatalf("user preference=%q", got)
	}
	if _, err := repository.SetSetting(context.Background(), store.SettingScopeUser, user.ID, "ui", "locale", "auto"); err != nil {
		t.Fatal(err)
	}
	if got := mustS1fResolveLocale(t, s, user, "en-US"); got != "de-DE" {
		t.Fatalf("auto must continue with organization preference, got=%q", got)
	}
}

func TestResolveLocaleFallsBackToEnglish(t *testing.T) {
	repository := testStore(t)
	s := &Server{store: repository}
	if got := mustS1fResolveLocale(t, s, store.PublicUser{ID: "unknown"}, "fr-FR"); got != "en-US" {
		t.Fatalf("fallback=%q", got)
	}
}

func TestResolveLocaleSource(t *testing.T) {
	repository := testStore(t)
	user := store.PublicUser{ID: "locale-source-user", OrganizationID: "locale-source-org"}
	s := &Server{store: repository}

	if got, source := mustS1fResolveLocaleWithSource(t, s, user, "de-AT"); got != "en-US" || source != "fallback" {
		t.Fatalf("product default=(%q,%q)", got, source)
	}
	if _, err := repository.SetSetting(context.Background(), store.SettingScopeSystem, "", "ui", "locale", "en-US"); err != nil {
		t.Fatal(err)
	}
	if got, source := mustS1fResolveLocaleWithSource(t, s, user, "de-DE"); got != "en-US" || source != "instance" {
		t.Fatalf("instance resolution=(%q,%q)", got, source)
	}
	if _, err := repository.SetSetting(context.Background(), store.SettingScopeOrganization, user.OrganizationID, "ui", "locale", "de-DE"); err != nil {
		t.Fatal(err)
	}
	if got, source := mustS1fResolveLocaleWithSource(t, s, user, "en-US"); got != "de-DE" || source != "organization" {
		t.Fatalf("organization resolution=(%q,%q)", got, source)
	}
	if _, err := repository.SetSetting(context.Background(), store.SettingScopeUser, user.ID, "ui", "locale", "en-US"); err != nil {
		t.Fatal(err)
	}
	if got, source := mustS1fResolveLocaleWithSource(t, s, user, "de-DE"); got != "en-US" || source != "user" {
		t.Fatalf("user resolution=(%q,%q)", got, source)
	}
	if _, err := repository.SetSetting(context.Background(), store.SettingScopeUser, user.ID, "ui", "locale", "auto"); err != nil {
		t.Fatal(err)
	}
	if got, source := mustS1fResolveLocaleWithSource(t, s, user, "en-US"); got != "de-DE" || source != "organization" {
		t.Fatalf("auto resolution=(%q,%q)", got, source)
	}
}

func TestResolveLocaleSourceFallback(t *testing.T) {
	repository := testStore(t)
	s := &Server{store: repository}
	if got, source := mustS1fResolveLocaleWithSource(t, s, store.PublicUser{ID: "locale-fallback-user"}, "fr-FR"); got != "en-US" || source != "fallback" {
		t.Fatalf("fallback resolution=(%q,%q)", got, source)
	}
}

func TestSettingsPayloadIncludesLocaleManagementMetadata(t *testing.T) {
	payload := settingsPayload(store.UserSettings{Theme: "system", BackgroundColor: "#000000", WallpaperID: "silk", Locale: "auto", ResolvedLocale: "de-DE"}, "organization")
	if payload.ResolvedLocale != "de-DE" || payload.ResolvedLocaleName != "Deutsch" {
		t.Fatalf("resolved locale payload=%#v", payload)
	}
	if payload.LocaleSource != "organization" || payload.FallbackLocale != "en-US" || payload.FallbackLocaleName != "English" {
		t.Fatalf("locale metadata payload=%#v", payload)
	}
	available := payload.AvailableLocales
	if len(available) != 2 || available[0] != "en-US" || available[1] != "de-DE" {
		t.Fatalf("available locales=%#v", payload.AvailableLocales)
	}
}

func TestSettingsPayloadIncludesAdministrativeLocaleDefaults(t *testing.T) {
	repository := testStore(t)
	user := store.PublicUser{ID: "locale-admin", OrganizationID: "org-locale", OrganizationRole: "admin"}
	s := &Server{store: repository}
	if _, err := repository.SetSetting(context.Background(), store.SettingScopeOrganization, user.OrganizationID, "ui", "locale", "de-DE"); err != nil {
		t.Fatal(err)
	}
	if _, err := repository.SetSetting(context.Background(), store.SettingScopeSystem, "", "ui", "locale", "en-US"); err != nil {
		t.Fatal(err)
	}
	payload := mustS1fSettingsPayload(t, s, user, store.UserSettings{Locale: "auto", ResolvedLocale: "de-DE"}, "organization")
	if payload["organizationLocale"] != "de-DE" || payload["instanceLocale"] != "en-US" {
		t.Fatalf("locale defaults=%#v", payload)
	}
	if payload["canManageOrganizationLocale"] != true || payload["canManageInstanceLocale"] != false {
		t.Fatalf("locale manage flags=%#v", payload)
	}
	if err := s.setLocaleDefault(context.Background(), store.SettingScopeOrganization, user.OrganizationID, "auto"); err != nil {
		t.Fatal(err)
	}
	if got := mustS1fLocaleDefault(t, s, store.SettingScopeOrganization, user.OrganizationID); got != "auto" {
		t.Fatalf("organization inherit default=%q", got)
	}
}

func TestTechnicalAdminCanManageInstanceLocaleDefault(t *testing.T) {
	repository := testStore(t)
	user := store.PublicUser{ID: "locale-platform-admin", Role: "admin", HomeOrganizationID: store.DefaultOrganizationID}
	s := &Server{store: repository}
	payload := mustS1fSettingsPayload(t, s, user, store.UserSettings{Locale: "auto", ResolvedLocale: "en-US"}, "fallback")
	if payload["canManageInstanceLocale"] != true {
		t.Fatalf("root technical admin must be able to manage instance locale: %#v", payload)
	}
	user.HomeOrganizationID = "customer-organization"
	payload = mustS1fSettingsPayload(t, s, user, store.UserSettings{Locale: "auto", ResolvedLocale: "en-US"}, "fallback")
	if payload["canManageInstanceLocale"] != false {
		t.Fatalf("customer technical admin must not manage instance locale: %#v", payload)
	}
}

func TestNarLocaleFallbackSupportsSingleUnsupportedThirdPartyLocale(t *testing.T) {
	doc := nar.NewDocument(nar.FormatApp, "thirdparty.demo", "1.0.0", "Demo")
	doc.Resources = []nar.Resource{
		nar.NewResource("locale.meta", "localemeta", "application/json", []byte(`{"defaultLocale":"fr-FR"}`)),
		nar.NewResource("locale.fr-FR", "locale", "application/json", []byte(`{"app.name":"Application démo"}`)),
	}
	resources, fallback := narLocaleInfo(doc)
	if fallback != "fr-FR" || resources["fr-FR"] == "" {
		t.Fatalf("third-party locale metadata fallback=%q resources=%#v", fallback, resources)
	}
	translations := narTranslations(doc, resources, "en-US", fallback)
	if translations["app.name"] != "Application démo" {
		t.Fatalf("third-party single-locale translations=%#v", translations)
	}
}

func TestTranslatedKeywordsNormalizesLocalizedSearchMetadata(t *testing.T) {
	values := map[string]string{"app.keywords": " Dateien | ordner | Dateien | finder ; downloads\nFreigaben "}
	got := translatedKeywords(values, "app.keywords")
	want := []string{"Dateien", "ordner", "finder", "downloads", "Freigaben"}
	if len(got) != len(want) {
		t.Fatalf("keywords=%#v want %#v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("keywords[%d]=%q want %q; all=%#v", i, got[i], want[i], got)
		}
	}
}
