package server

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"nelvi/internal/protocol"
	"nelvi/internal/store"
	"nelvi/internal/workspace"
)

// This is a fixed set of functional integration checks against disposable
// local stores. The live identity store, domain registry, files and workspace
// store are never passed to the runner. No arbitrary executable test input.
var functionalTests = []testCenterCase{
	{"domain.access", "Domainfreigabe und DNS", "Domains", "Temporäre Domain anlegen, TXT-Verifikation simulieren und Organisationszugriff prüfen."},
	{"domain.delegation", "Hierarchische Delegation", "Domains", "Rechtevererbung und Widerruf in einer temporären Organisationshierarchie prüfen."},
	{"session.takeover", "Sitzungsübernahme", "Sessions", "Echte Lease-Übernahme mit Fencing und fremden Organisationszugriffen prüfen."},
	{"session.close", "Sitzung schließen", "Sessions", "Alte Sitzung schließen, neue erstellen und fremde Sitzung erhalten."},
	{"storage.hierarchy", "Hierarchische Speicherquoten", "Speicher", "Dateimetadaten schreiben, Verbrauch und Organisationsgrenzen prüfen."},
	{"storage.reservations", "Uploadreservierungen", "Speicher", "Konkurrierende Reservierungen, Commit und Wiederverwendung prüfen."},
}

// A single functional suite may run at once, protecting the host from many
// concurrent admin requests. The acquisition fails immediately when occupied.
var functionalTestGate = make(chan struct{}, 1)

type functionalSandbox struct {
	repo      *store.Store
	workspace *workspace.LocalStore
}

func executeFunctionalTest(ctx context.Context, id string) (status, detail string) {
	if ctx.Err() != nil {
		return "warning", "Testlauf abgebrochen"
	}
	dir, err := os.MkdirTemp("", "nelvi-testcenter-")
	if err != nil {
		return "failed", "Isolierten Testbereich nicht verfügbar"
	}
	// Explicitly report failure to remove a sandbox, rather than claiming a
	// successful cleanup when the filesystem operation actually failed.
	defer func() {
		if err := os.RemoveAll(dir); err != nil {
			status, detail = "failed", "Temporäre Testdaten konnten nicht vollständig entfernt werden"
		}
	}()
	repo, _, err := store.Open(filepath.Join(dir, "identity"), "test-center-root", "TemporaryTestsOnlyPassword#123")
	if err != nil {
		return "failed", "Isolierter Identity-Store konnte nicht geöffnet werden"
	}
	sandbox := &functionalSandbox{repo: repo}
	if id == "session.takeover" || id == "session.close" {
		sandbox.workspace, err = workspace.OpenLocal(filepath.Join(dir, "sessions"))
		if err != nil {
			return "failed", "Isolierter Workspace-Store konnte nicht geöffnet werden"
		}
	}
	switch id {
	case "domain.access":
		return functionalDomainAccess(ctx, sandbox)
	case "domain.delegation":
		return functionalDomainDelegation(ctx, sandbox)
	case "session.takeover":
		return functionalSessionTakeover(ctx, sandbox)
	case "session.close":
		return functionalSessionClose(ctx, sandbox)
	case "storage.hierarchy":
		return functionalStorageHierarchy(ctx, sandbox)
	case "storage.reservations":
		return functionalStorageReservations(ctx, sandbox)
	default:
		return "failed", "Unbekannte isolierte Prüfung"
	}
}

func functionalDomainAccess(ctx context.Context, t *functionalSandbox) (string, string) {
	a, err := t.repo.CreateOrganization(ctx, "Test A", "tc-domain-a")
	if err != nil {
		return "failed", "Organisation A konnte nicht erstellt werden"
	}
	b, err := t.repo.CreateOrganization(ctx, "Test B", "tc-domain-b")
	if err != nil {
		return "failed", "Organisation B konnte nicht erstellt werden"
	}
	child, err := t.repo.CreateOrganizationUnder(ctx, "Test A Kind", "tc-domain-child", a.ID)
	if err != nil {
		return "failed", "Unterorganisation konnte nicht erstellt werden"
	}
	d, err := t.repo.SaveWorkspaceDomain(ctx, store.WorkspaceDomain{Hostname: "tc-sandbox.example.org", OwnerOrganizationID: a.ID, AccessMode: "selected", AllowedOrganizationIDs: []string{a.ID}, IncludeDescendants: true, BrandingOrganizationID: a.ID})
	if err != nil || d.Status != "pending" {
		return "failed", "Anlegen der nicht verifizierten Testdomain fehlgeschlagen"
	}
	if _, ok, err := t.repo.WorkspaceDomainByHost(ctx, d.Hostname); err != nil || ok {
		return "failed", "Nicht verifizierte Domain wurde aktiviert"
	}
	if _, err := t.repo.VerifyWorkspaceDomain(ctx, d.ID, func(context.Context, string) ([]string, error) { return []string{"invalid"}, nil }); err == nil {
		return "failed", "Falsche DNS-Verifikation akzeptiert"
	}
	d, err = t.repo.VerifyWorkspaceDomain(ctx, d.ID, func(_ context.Context, host string) ([]string, error) {
		if host != "_nelvi-workspace.tc-sandbox.example.org" {
			return nil, errors.New("wrong DNS target")
		}
		return []string{d.VerificationToken}, nil
	})
	if err != nil || d.Status != "verified" {
		return "failed", "Gültige DNS-Verifikation fehlgeschlagen"
	}
	aAllowed, aErr := t.repo.WorkspaceDomainAllowsOrganization(ctx, d, a.ID)
	childAllowed, childErr := t.repo.WorkspaceDomainAllowsOrganization(ctx, d, child.ID)
	bAllowed, bErr := t.repo.WorkspaceDomainAllowsOrganization(ctx, d, b.ID)
	if aErr != nil || childErr != nil || bErr != nil || !aAllowed || !childAllowed || bAllowed {
		return "failed", "Domainzugriff oder Unterorganisationsregel fehlerhaft"
	}
	return "passed", "Domain angelegt, simuliert verifiziert; Zugriff und Ablehnung bestätigt"
}

func functionalDomainDelegation(ctx context.Context, t *functionalSandbox) (string, string) {
	parent, err := t.repo.CreateOrganization(ctx, "Parent", "tc-delegation-parent")
	if err != nil {
		return "failed", "Testorganisation konnte nicht erstellt werden"
	}
	child, err := t.repo.CreateOrganizationUnder(ctx, "Child", "tc-delegation-child", parent.ID)
	if err != nil {
		return "failed", "Testunterorganisation konnte nicht erstellt werden"
	}
	if _, err = t.repo.SetWorkspaceDomainDelegation(ctx, store.WorkspaceDomainDelegation{OrganizationID: child.ID, Manage: true, AllowExternalOrganizations: true}); err != nil {
		return "failed", "Delegation konnte nicht gespeichert werden"
	}
	initial, readErr := t.repo.DomainDelegationEffective(ctx, child.ID)
	if readErr != nil || initial.Manage {
		return "failed", "Unterorganisation umging die fehlende Elternberechtigung"
	}
	if _, err = t.repo.SetWorkspaceDomainDelegation(ctx, store.WorkspaceDomainDelegation{OrganizationID: parent.ID, Manage: true}); err != nil {
		return "failed", "Elterndelegation konnte nicht gesetzt werden"
	}
	inherited, readErr := t.repo.DomainDelegationEffective(ctx, child.ID)
	if readErr != nil || !inherited.Manage || inherited.AllowExternalOrganizations {
		return "failed", "Rechtevererbung oder externe Freigabe fehlerhaft"
	}
	if _, err = t.repo.SetWorkspaceDomainDelegation(ctx, store.WorkspaceDomainDelegation{OrganizationID: parent.ID, Manage: false}); err != nil {
		return "failed", "Widerruf konnte nicht gespeichert werden"
	}
	revoked, readErr := t.repo.DomainDelegationEffective(ctx, child.ID)
	if readErr != nil || revoked.Manage {
		return "failed", "Widerruf der Elterndelegation nicht durchgesetzt"
	}
	return "passed", "Delegation, eingeschränkte Vererbung und Widerruf bestätigt"
}

func functionalSessionServer(t *functionalSandbox) (*Server, error) {
	m, err := workspace.NewLeaseManager(t.workspace, workspace.LeasePolicy{TTL: time.Minute, RenewBefore: time.Second, RecoveryRetention: time.Hour})
	if err != nil {
		return nil, err
	}
	return &Server{workspace: t.workspace, workspaceLeases: m}, nil
}

func functionalSessionTakeover(ctx context.Context, t *functionalSandbox) (string, string) {
	s, err := functionalSessionServer(t)
	if err != nil {
		return "failed", "Lease-Manager konnte nicht erstellt werden"
	}
	user := store.PublicUser{ID: "tc-owner", OrganizationID: "tc-org"}
	oldClient := &client{connectionID: "tc-connection-a", clientInfo: protocol.ClientInfo{ClientInstanceID: "tc-device-a"}}
	initial, err := s.createClientWorkspace(ctx, oldClient, user)
	if err != nil {
		return "failed", "Workspace konnte nicht erstellt werden"
	}
	newClient := &client{connectionID: "tc-connection-b", clientInfo: protocol.ClientInfo{ClientInstanceID: "tc-device-b"}}
	if _, err = s.takeoverClientWorkspace(ctx, newClient, store.PublicUser{ID: "tc-foreign", OrganizationID: "tc-org"}, initial.Session.ID); !errors.Is(err, workspace.ErrNotFound) {
		return "failed", "Fremde Benutzer konnten Session übernehmen"
	}
	if _, err = s.takeoverClientWorkspace(ctx, newClient, store.PublicUser{ID: user.ID, OrganizationID: "tc-other-org"}, initial.Session.ID); !errors.Is(err, workspace.ErrNotFound) {
		return "failed", "Fremde Organisation konnte Session übernehmen"
	}
	taken, err := s.takeoverClientWorkspace(ctx, newClient, user, initial.Session.ID)
	if err != nil || taken.Lease.Generation <= initial.Lease.Generation {
		return "failed", "Handover ohne neue Lease-Generation"
	}
	if _, err = s.applyClientWorkspaceRecovery(ctx, oldClient, user, 0, "tc-stale-write", []workspace.ProviderMutation{{ProviderID: "tc-provider", ProviderKind: "app", SchemaVersion: 1, Payload: []byte(`{"x":1}`)}}); !errors.Is(err, workspace.ErrLeaseLost) {
		return "failed", "Alte Verbindung kann nach Übernahme schreiben"
	}
	if _, err = s.applyClientWorkspaceRecovery(ctx, newClient, user, 0, "tc-valid-write", []workspace.ProviderMutation{{ProviderID: "tc-provider", ProviderKind: "app", SchemaVersion: 1, Payload: []byte(`{"x":2}`)}}); err != nil {
		return "failed", "Neue Verbindung kann nicht schreiben"
	}
	return "passed", "Fremde Zugriffe abgelehnt, Lease gewechselt, alte Verbindung gesperrt"
}

func functionalSessionClose(ctx context.Context, t *functionalSandbox) (string, string) {
	s, err := functionalSessionServer(t)
	if err != nil {
		return "failed", "Lease-Manager konnte nicht erstellt werden"
	}
	owner := store.PublicUser{ID: "tc-owner", OrganizationID: "tc-org"}
	a := &client{connectionID: "tc-close-a", clientInfo: protocol.ClientInfo{ClientInstanceID: "tc-close-device"}}
	first, err := s.createClientWorkspace(ctx, a, owner)
	if err != nil {
		return "failed", "Workspace konnte nicht erstellt werden"
	}
	other := store.PublicUser{ID: "tc-owner", OrganizationID: "tc-foreign-org"}
	b := &client{connectionID: "tc-other-b", clientInfo: protocol.ClientInfo{ClientInstanceID: "tc-other-device"}}
	foreign, err := s.createClientWorkspace(ctx, b, other)
	if err != nil {
		return "failed", "Fremder Testworkspace konnte nicht erstellt werden"
	}
	ended, err := t.workspace.EndOwnedSessions(ctx, workspace.EndOwnedInput{UserID: owner.ID, OrganizationID: owner.OrganizationID, Now: time.Now().UTC()})
	if err != nil || ended != 1 {
		return "failed", "Organisationsgebundenes Schließen fehlgeschlagen"
	}
	old, err := t.workspace.GetSession(ctx, first.Session.ID)
	if err != nil || old.Status != workspace.StatusEnded {
		return "failed", "Alte Session blieb geöffnet"
	}
	preserved, err := t.workspace.GetSession(ctx, foreign.Session.ID)
	if err != nil || preserved.Status == workspace.StatusEnded {
		return "failed", "Fremde Session wurde geschlossen"
	}
	c := &client{connectionID: "tc-close-c", clientInfo: protocol.ClientInfo{ClientInstanceID: "tc-new-device"}}
	fresh, err := s.createClientWorkspace(ctx, c, owner)
	if err != nil || fresh.Session.ID == first.Session.ID {
		return "failed", "Neuer Workspace konnte nicht erstellt werden"
	}
	return "passed", "Eigene Session geschlossen, andere Organisation erhalten, neu erstellt"
}

func functionalUpload(org, owner, name string, size int64) store.FileCreateInput {
	return store.FileCreateInput{OrganizationID: org, OwnerID: owner, Scope: store.FileScopeUser, Path: "/" + name, ParentPath: "/", Name: name, Size: size, SHA256: "tc-digest", BlobKey: "tc-blob-" + name}
}

func functionalStorageHierarchy(ctx context.Context, t *functionalSandbox) (string, string) {
	users, readErr := t.repo.ListUsers(ctx)
	if readErr != nil || len(users) == 0 {
		return "failed", "Benutzer nicht verfügbar"
	}
	owner := users[0].ID
	parent, err := t.repo.CreateOrganization(ctx, "Quota Parent", "tc-quota-parent")
	if err != nil {
		return "failed", "Organisation konnte nicht erstellt werden"
	}
	child, err := t.repo.CreateOrganizationUnder(ctx, "Quota Child", "tc-quota-child", parent.ID)
	if err != nil {
		return "failed", "Unterorganisation konnte nicht erstellt werden"
	}
	if err = t.repo.SetStorageQuota(ctx, "organization", parent.ID, 10); err != nil {
		return "failed", "Elternlimit wurde nicht gespeichert"
	}
	if !errors.Is(t.repo.SetStorageQuota(ctx, "organization", child.ID, 11), store.ErrStorageQuota) {
		return "failed", "Unterlimit über Elternlimit akzeptiert"
	}
	if err = t.repo.SetStorageQuota(ctx, "organization", child.ID, 9); err != nil {
		return "failed", "Unterlimit wurde nicht gespeichert"
	}
	input := functionalUpload(child.ID, owner, "tc-file", 8)
	token, err := t.repo.ReserveFileUpload(ctx, input, false, "", 5, time.Now().Add(time.Minute), 100, 100)
	if err != nil {
		return "failed", "Dateikontingentreservierung fehlgeschlagen"
	}
	if _, _, err = t.repo.CommitReservedFile(ctx, token, input, 5, 100, 100); err != nil {
		return "failed", "Dateimetadaten konnten nicht gespeichert werden"
	}
	storageRead1, storageReadErr1 := t.repo.StorageUsage(ctx, "organization", parent.ID)
	if storageReadErr1 != nil {
		return "failed", "Speicherzustand nicht verfügbar"
	}
	storageRead2, storageReadErr2 := t.repo.StorageUsage(ctx, "organization", child.ID)
	if storageReadErr2 != nil {
		return "failed", "Speicherzustand nicht verfügbar"
	}
	if storageRead1 != 8 || storageRead2 != 8 {
		return "failed", "Speicherverbrauch der Hierarchie fehlerhaft"
	}
	if _, err = t.repo.ReserveFileUpload(ctx, functionalUpload(child.ID, owner, "too-much", 3), false, "", 5, time.Now().Add(time.Minute), 100, 100); !errors.Is(err, store.ErrStorageQuota) {
		return "failed", "Hierarchisches Speicherkontingent überschritten"
	}
	return "passed", "Dateimetadaten verbucht; Eltern-/Kindkontingent begrenzt"
}

func functionalStorageReservations(ctx context.Context, t *functionalSandbox) (string, string) {
	users, readErr := t.repo.ListUsers(ctx)
	if readErr != nil || len(users) == 0 {
		return "failed", "Benutzer nicht verfügbar"
	}
	owner := users[0].ID
	if err := t.repo.SetStorageQuota(ctx, "user", owner, 10); err != nil {
		return "failed", "Benutzerlimit wurde nicht gespeichert"
	}
	first := functionalUpload(store.DefaultOrganizationID, owner, "tc-first", 7)
	id, err := t.repo.ReserveFileUpload(ctx, first, false, "", 5, time.Now().Add(time.Minute), 100, 100)
	if err != nil {
		return "failed", "Erste Reservierung fehlgeschlagen"
	}
	if _, err = t.repo.ReserveFileUpload(ctx, functionalUpload(store.DefaultOrganizationID, owner, "tc-second", 7), false, "", 5, time.Now().Add(time.Minute), 100, 100); !errors.Is(err, store.ErrStorageQuota) {
		return "failed", "Gleichzeitige Reservierung umgeht das Limit"
	}
	modified := first
	modified.Size = 8
	if _, _, err = t.repo.CommitReservedFile(ctx, id, modified, 5, 100, 100); !errors.Is(err, store.ErrFileReservation) {
		return "failed", "Geänderte Reservierung akzeptiert"
	}
	if _, _, err = t.repo.CommitReservedFile(ctx, id, first, 5, 100, 100); err != nil {
		return "failed", "Reservierter Commit fehlgeschlagen"
	}
	if _, _, err = t.repo.CommitReservedFile(ctx, id, first, 5, 100, 100); !errors.Is(err, store.ErrFileReservation) {
		return "failed", "Verbrauchte Reservierung erneut akzeptiert"
	}
	storageRead1, storageReadErr1 := t.repo.StorageUsage(ctx, "user", owner)
	if storageReadErr1 != nil {
		return "failed", "Speicherzustand nicht verfügbar"
	}
	if storageRead1 != 7 {
		return "failed", "Benutzerspeicherverbrauch fehlerhaft"
	}
	return "passed", "Zweite Reservierung blockiert, Größe geprüft, Commit nur einmal möglich"
}
