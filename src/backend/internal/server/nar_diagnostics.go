package server

import (
	"context"
	"errors"
	"nelvi/internal/authz"
	"strings"
	"time"

	"nelvi/internal/nar"
	"nelvi/internal/statebackend"
	"nelvi/internal/store"
)

// NARDiagnosticCheck is a non-destructive observation, never an instruction to
// execute third-party app code.
type NARDiagnosticCheck struct {
	ID        string `json:"id"`
	Component string `json:"component,omitempty"`
	Status    string `json:"status"` // pass, fail, warning
	Title     string `json:"title"`
	Detail    string `json:"detail"`
	Action    string `json:"action,omitempty"`
}

type NARDiagnosticReport struct {
	InstallationID string               `json:"installationId"`
	Version        string               `json:"version"`
	CheckedAt      time.Time            `json:"checkedAt"`
	Scope          string               `json:"scope"`
	Status         string               `json:"status"` // ready, blocked, attention
	Passed         int                  `json:"passed"`
	Failed         int                  `json:"failed"`
	Warnings       int                  `json:"warnings"`
	Checks         []NARDiagnosticCheck `json:"checks"`
	LaunchTested   bool                 `json:"launchTested"`
}

func (report *NARDiagnosticReport) add(id, component, status, title, detail, action string) {
	report.Checks = append(report.Checks, NARDiagnosticCheck{ID: id, Component: component, Status: status, Title: title, Detail: detail, Action: action})
	switch status {
	case "pass":
		report.Passed++
	case "fail":
		report.Failed++
	default:
		report.Warnings++
	}
}

// diagnoseNARInstallation inspects the current user's effective context and
// re-reads stored artifact hashes using narStore.Get. It cannot prove that a
// Nexa program will execute without runtime errors.
func (s *Server) diagnoseNARInstallation(ctx context.Context, user store.PublicUser, installationID string) (NARDiagnosticReport, bool, error) {
	inst, exists, err := s.narStore.Get(strings.TrimSpace(installationID))
	if err != nil || !exists {
		return NARDiagnosticReport{}, exists, err
	}
	report := NARDiagnosticReport{
		InstallationID: inst.ID, Version: inst.Version, CheckedAt: time.Now().UTC(),
		Scope: user.OrganizationID, Status: "ready", Checks: make([]NARDiagnosticCheck, 0),
	}
	if inst.Status == "broken" {
		report.add("artifact.integrity", "", "fail", "Paketintegrität", inst.Error, "Paket erneut aus einer vertrauenswürdigen Quelle installieren oder auf eine intakte Version zurücksetzen.")
	} else {
		report.add("artifact.integrity", "", "pass", "Paketintegrität", "Paket und Komponenten erneut per Hash und NAR-Dekodierung geprüft.", "")
	}
	if inst.Enabled {
		report.add("installation.enabled", "", "pass", "Aktivierung", "Die Installation ist aktiviert.", "")
	} else {
		report.add("installation.enabled", "", "fail", "Aktivierung", "Die Installation ist deaktiviert.", "Installation aktivieren, sofern die Richtlinie dies zulässt.")
	}
	authority, authorityErr := s.store.AuthorizationSnapshot(ctx, user.ID, user.OrganizationID, "")
	if authorityErr != nil {
		return NARDiagnosticReport{}, false, authorityErr
	}
	allowed := inst.Managed
	if !allowed {
		allowed, err = s.organizationAppVisible(ctx, user, inst.BundleID)
		if err != nil {
			return NARDiagnosticReport{}, false, err
		}
	}
	if allowed {
		report.add("organization.access", "", "pass", "Organisationszugriff", "Die Installation ist für den aktuellen Organisations- und Benutzerkontext freigegeben.", "")
	} else {
		report.add("organization.access", "", "fail", "Organisationszugriff", "Keine wirksame App-Freigabe für den aktuellen Organisations- und Benutzerkontext.", "App in der Organisationsverwaltung freigeben und die Zielgruppe prüfen.")
	}
	if inst.Status == "broken" {
		report.add("runtime.index", "", "fail", "App-Laufzeit", "Beschädigte Artefakte können nicht in den Laufzeitindex aufgenommen werden.", "Paketintegrität zuerst wiederherstellen.")
	} else {
		for _, component := range inst.Components {
			if component.Kind != "app" {
				continue
			}
			id := component.ID
			resolved, resolveErr := s.narStore.ResolvedComponent(id, false)
			if resolveErr != nil || resolved.Document == nil || resolved.Document.App == nil || resolved.BundleID != inst.BundleID {
				detail := "Die App kann nicht aus dem NAR-Laufzeitindex aufgelöst werden."
				if resolveErr != nil {
					detail += " " + resolveErr.Error()
				}
				report.add("runtime.index."+id, id, "fail", "Laufzeitindex", detail, "Komponenten-ID auf Konflikte prüfen; Paket neu installieren.")
				continue
			}
			report.add("runtime.index."+id, id, "pass", "Laufzeitindex", "App ist unter ihrer Komponenten-ID auflösbar.", "")
			doc := resolved.Document
			if launch := strings.TrimSpace(doc.App.LaunchPermission); launch == "" || authz.DecideSnapshot(authority, launch).Allowed {
				report.add("app.launch-permission."+id, id, "pass", "Startberechtigung", "Die erforderliche Startberechtigung ist im aktuellen Benutzerkontext vorhanden.", "")
			} else {
				report.add("app.launch-permission."+id, id, "fail", "Startberechtigung", "Berechtigung "+launch+" fehlt.", "Rolle oder Berechtigungsgruppe des Benutzers prüfen.")
			}
			if doc.App.Type == nar.AppTypeNativeLinux {
				report.add("native.launch."+id, id, "fail", "Native application runtime", "Installed native application launch is not enabled in this development build.", "Complete native runtime integration before launching.")
				continue
			}
			for _, window := range doc.App.Windows {
				// Validation at decode time guarantees a compiled Nexa program.
				report.add("window."+id+"."+window.ID+".ui", id, "pass", "Fenster "+window.ID+": Nexa", "Kompiliertes Nexa-Programm (NXBF) vorhanden; Ausführung und Host-Funktionen werden erst im Browser geprüft.", "")
			}
		}
	}
	// Check the actual catalog seen by this identity, not only individual
	// grants. This also catches filters outside the package's own metadata.
	if inst.AppCount > 0 && inst.Status != "broken" {
		catalog, catalogErr := s.appCatalog(ctx, user)
		if errors.Is(catalogErr, statebackend.ErrUnavailable) {
			return NARDiagnosticReport{}, false, catalogErr
		}
		if catalogErr != nil {
			report.add("catalog.available", "", "fail", "Desktop-Katalog", "Der App-Katalog kann nicht geladen werden: "+catalogErr.Error(), "NAR-Katalog und weitere beschädigte Installationen prüfen.")
		} else {
			visible := make(map[string]bool)
			if entries, ok := catalog["apps"].([]map[string]any); ok {
				for _, entry := range entries {
					app, ok := entry["app"].(map[string]any)
					if !ok {
						continue
					}
					definition, _ := app["definition"].(map[string]any)
					source, _ := app["source"].(map[string]any)
					if source["kind"] == "nar" && source["id"] == inst.BundleID {
						if id, ok := definition["id"].(string); ok {
							visible[id] = true
						}
					}
				}
			}
			for _, component := range inst.Components {
				if component.Kind != "app" {
					continue
				}
				if component.Runtime == nar.AppTypeNativeLinux {
					continue
				}
				if visible[component.ID] {
					report.add("catalog.visible."+component.ID, component.ID, "pass", "App-Menü", "App ist im Desktop-Katalog des aktuellen Benutzerkontexts enthalten.", "")
				} else {
					report.add("catalog.visible."+component.ID, component.ID, "fail", "App-Menü", "App ist im Desktop-Katalog des aktuellen Benutzerkontexts nicht sichtbar.", "Aktivierung, Organisationsfreigabe, Startberechtigungen und ID-Kollisionen überprüfen.")
				}
			}
		}
	}
	if inst.AppCount == 0 {
		report.add("app.none", "", "warning", "Keine Desktop-App", "Das NAR-Paket enthält keine Desktop-App. Services und Add-ons erscheinen nicht als startbare Apps.", "")
	} else {
		report.add("runtime.browser", "", "warning", "Echter Fensterstart", "Das Nexa-Programm wurde nicht ausgeführt.", "App im Desktop öffnen und auftretende Laufzeitfehler prüfen.")
	}
	if report.Failed > 0 {
		report.Status = "blocked"
	} else if report.Warnings > 0 {
		report.Status = "attention"
	}
	return report, true, nil
}
