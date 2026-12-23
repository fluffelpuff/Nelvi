package server

import (
	"nelvi/internal/authz"

	"context"
	"strings"
	"time"

	"nelvi/internal/protocol"
	"nelvi/internal/store"
)

// The Admin Center diagnostic suite is deliberately closed. Never accept shell,
// SQL, endpoint names, arbitrary method names or executable test definitions.
// Functional checks use disposable local stores. Browser-based and external
// infrastructure tests remain outside the in-process diagnostic API.
const testCenterAppID = "nelvi.admin-center"

type testCenterCase struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Area        string `json:"area"`
	Description string `json:"description"`
}

type testCenterResult struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Area       string `json:"area"`
	Status     string `json:"status"`
	Detail     string `json:"detail"`
	DurationMS int64  `json:"durationMs"`
}

var quickTests = []testCenterCase{
	{"core.registry", "Core-Methoden", "Core", "Erforderliche Core-Methoden sind registriert."},
	{"core.readiness", "Core-Bereitschaft", "Core", "Read-only-Snapshot des Core-Health-Status."},
	{"identity.read", "Identitätsdaten", "Identität", "Core kann Principal-Daten lesen (keine Kontodaten in der Ausgabe)."},
	{"apps.catalog", "System-App-Katalog", "Apps", "Installierte NAR-Komponenten lassen sich lesen."},
}

func testCenterAccess(user store.PublicUser) bool { return user.Enabled && platformRootAdmin(user) }

func (s *Server) dispatchTestCenter(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	request := rc.request
	if request.Method != "system.tests.catalog" && request.Method != "system.tests.run" {
		return dispatchResult{}, false
	}
	permissionAuthority1, permissionAuthorityErr1 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
	if permissionAuthorityErr1 != nil {
		return immediate(stateFailure(rc.request.ID, permissionAuthorityErr1)), true
	}
	if !permissionAuthority1.Found {
		return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
	}
	user = permissionAuthority1.User
	if !testCenterAccess(user) || !authz.DecideSnapshot(permissionAuthority1, "nelvi.system.read").Allowed {
		return immediate(permissionDenied(request.ID, "nelvi.system.read")), true
	}
	if request.Context != nil && request.Context.AppID != "" && request.Context.AppID != testCenterAppID {
		return immediate(permissionDenied(request.ID, "nelvi.system.read")), true
	}
	if request.Method == "system.tests.catalog" {
		return immediate(protocol.OK(request.ID, TestCatalogView{
			Profiles: []TestProfileView{{ID: "quick", Label: "Schnelltest", Enabled: true, ReadOnly: true}, {ID: "functional", Label: "Isolierter Funktionstest", Enabled: true, Isolated: true}, {ID: "deep", Label: "Tiefentest (nicht verfügbar)"}},
			Tests:    append(append([]testCenterCase{}, quickTests...), functionalTests...),
		})), true
	}
	var input struct {
		Profile string `json:"profile"`
	}
	if len(request.Params) > 0 && string(request.Params) != "null" {
		if err := decodeStrict(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
	}
	if input.Profile != "quick" && input.Profile != "functional" {
		return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "TEST_PROFILE_NOT_AVAILABLE", Message: "Dieses Testprofil ist nicht verfügbar.", Category: "validation", Retryable: false})), true
	}
	if input.Profile == "functional" {
		select {
		case functionalTestGate <- struct{}{}:
			defer func() { <-functionalTestGate }()
		default:
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "TEST_RUN_BUSY", Message: "Ein isolierter Funktionstest läuft bereits.", Category: "conflict", Retryable: true})), true
		}
	}

	started := time.Now()
	tests := quickTests
	if input.Profile == "functional" {
		tests = functionalTests
	}
	results := make([]testCenterResult, 0, len(tests))
	counts := map[string]int{"passed": 0, "failed": 0, "warning": 0}
	for _, test := range tests {
		t0 := time.Now()
		var status, detail string
		if input.Profile == "functional" {
			status, detail = executeFunctionalTest(rc.Context, test.ID)
		} else {
			status, detail = s.executeQuickTest(rc.Context, test.ID)
		}
		results = append(results, testCenterResult{ID: test.ID, Name: test.Name, Area: test.Area, Status: status, Detail: detail, DurationMS: time.Since(t0).Milliseconds()})
		switch status {
		case "passed":
			counts["passed"]++
		case "failed":
			counts["failed"]++
		default:
			counts["warning"]++
		}
	}
	return immediate(protocol.OK(request.ID, map[string]any{
		"profile": input.Profile, "readOnly": input.Profile == "quick", "isolated": input.Profile == "functional", "startedAt": started.UTC(), "completedAt": time.Now().UTC(),
		"durationMs": time.Since(started).Milliseconds(), "results": results, "counts": counts,
		"temporaryDataCreated": input.Profile == "functional", "cleanupVerified": input.Profile == "functional" && counts["failed"] == 0,
	})), true
}

func (s *Server) executeQuickTest(ctx context.Context, id string) (string, string) {
	switch id {
	case "core.registry":
		for _, method := range []string{"system.info", "system.tests.catalog", "system.tests.run", "compose.pages.list", "compose.publications.publish"} {
			if _, ok := coreMethod(method); !ok {
				return "failed", "Core-Methode fehlt: " + method
			}
		}
		return "passed", "Erforderliche Core-Methoden verfügbar"
	case "core.readiness":
		if s.shuttingDown.Load() {
			return "failed", "Core wird heruntergefahren"
		}
		snap, ready := s.serviceHealthSnapshot(ctx)
		if !ready {
			return "warning", "Readiness: " + snap.Status + " (Details in der System-App)"
		}
		return "passed", "Readiness: " + snap.Status
	case "identity.read":
		if s.store == nil {
			return "failed", "Identity-Store fehlt"
		}
		principals, err := s.store.ListPrincipals(ctx)
		if err != nil {
			return "failed", "Identitätsdaten nicht verfügbar"
		}
		if len(principals) == 0 {
			return "warning", "Keine Principals gefunden"
		}
		return "passed", "Identitätsdaten erfolgreich gelesen"
	case "apps.catalog":
		if s.narStore == nil {
			return "warning", "App-Store nicht verfügbar"
		}
		apps, err := s.narStore.AppComponents(true)
		if err != nil {
			return "failed", "App-Katalog nicht lesbar"
		}
		if len(apps) == 0 {
			return "warning", "Noch keine Apps im Katalog"
		}
		for _, app := range apps {
			if app.Document != nil && app.Document.ID == testCenterAppID {
				return "passed", "Test Center ist im NAR-Katalog verfügbar"
			}
		}
		return "warning", "NAR-Katalog lesbar; Test Center noch nicht installiert"
	default:
		return "failed", "Unbekannter Test: " + strings.TrimSpace(id)
	}
}
