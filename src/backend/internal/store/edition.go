package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	EditionBasic      = "basic"
	EditionEnterprise = "enterprise"
)

var ErrBasicOrganizationLimit = errors.New("BASIC_ORGANIZATION_LIMIT: Basic permits exactly one organization")

// InstallationOptions are supplied only by the Core startup configuration.
// Other readers and writers use the edition persisted in the existing state.
type InstallationOptions struct {
	Edition                string
	PrimaryOrganization    string
	DomainIndependentAdmin bool
	DeploymentArtifact     string // Compiled artifact identity; never a client setting.
}

func effectiveEdition(value string) string {
	if value == "" {
		return EditionEnterprise
	}
	return value
}

func validateEditionState(value state) error {
	switch effectiveEdition(value.Edition) {
	case EditionEnterprise:
		return nil
	case EditionBasic:
		if len(value.Organizations) != 1 || value.Organizations[0].ID != DefaultOrganizationID {
			return fmt.Errorf("%w (found %d)", ErrBasicOrganizationLimit, len(value.Organizations))
		}
		return nil
	default:
		return errors.New("INVALID_NELVI_EDITION")
	}
}

// Startup holds the same coordinated state guard as all other writes. Once
// recorded, an edition cannot be changed by simply restarting a process with
// different environment variables. Edition transitions belong to host apply.
func (s *Store) initializeEditionLocked(options []InstallationOptions) (bool, error) {
	if len(options) == 0 {
		return false, nil
	}
	if len(options) != 1 {
		return false, errors.New("INVALID_INSTALLATION_OPTIONS")
	}
	requested := strings.ToLower(strings.TrimSpace(options[0].Edition))
	if options[0].DomainIndependentAdmin && requested != EditionEnterprise {
		return false, errors.New("ADMIN_WORKSPACE_REQUIRES_ENTERPRISE")
	}
	s.domainIndependentAdmin = options[0].DomainIndependentAdmin
	if requested == "" {
		return false, nil
	}
	if requested != EditionBasic && requested != EditionEnterprise {
		return false, errors.New("INVALID_NELVI_EDITION")
	}
	if s.data.Edition != "" {
		if s.data.Edition != requested {
			plan := s.data.EditionDeployment
			if !s.editionDeploymentUpdatingLocked() || plan.Source != s.data.Edition || plan.Target != requested || plan.Artifact != options[0].DeploymentArtifact || options[0].DomainIndependentAdmin != (requested == EditionEnterprise) {
				return false, errors.New("EDITION_CHANGE_REQUIRES_HOST_APPLY")
			}
			// Startup owns the coordinated write guard; repeat the invariant
			// immediately before changing the persisted edition. No data is
			// deleted or recreated, and finishOpen persists the same state.
			candidate := s.data
			candidate.Edition = requested
			if err := validateEditionState(candidate); err != nil {
				return false, err
			}
			s.data.Edition = requested
			return true, nil
		}
		if p := s.data.EditionDeployment; p != nil {
			if err := validateEditionDeployment(s.data); err != nil {
				return false, err
			}
			if requested == p.Target && (p.Artifact != options[0].DeploymentArtifact || options[0].DomainIndependentAdmin != (requested == EditionEnterprise)) {
				return false, errors.New("EDITION_DEPLOYMENT_TARGET_IDENTITY_CHANGED")
			}
		}
		return false, validateEditionState(s.data)
	}
	// An unclassified existing installation has the historical Enterprise
	// organization model. Never silently reinterpret existing users as Basic.
	if requested == EditionBasic && len(s.data.Users) != 0 {
		return false, errors.New("EDITION_CHANGE_REQUIRES_HOST_APPLY")
	}
	s.data.Edition = requested
	if err := validateEditionState(s.data); err != nil {
		return false, err
	}
	if requested == EditionBasic || s.domainIndependentAdmin {
		name := strings.TrimSpace(options[0].PrimaryOrganization)
		if name != "" {
			if utf8.RuneCountInString(name) > 120 || strings.ContainsAny(name, "\x00\r\n") {
				return false, errors.New("INVALID_PRIMARY_ORGANIZATION_NAME")
			}
			if requested == EditionBasic {
				s.data.Organizations[0].Name = name
				s.data.Organizations[0].UpdatedAt = now()
			} else if len(s.data.Users) == 0 && len(s.data.Organizations) == 1 {
				t := now()
				s.data.Organizations = append(s.data.Organizations, Organization{ID: "org-" + randomID(), ParentOrganizationID: DefaultOrganizationID, Slug: "initial-" + randomID(), Name: name, Enabled: true, CreatedAt: t, UpdatedAt: t})
			}
		}
	}
	return true, nil
}

func (s *Store) Edition(ctx context.Context) (string, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return "", err
	}
	defer s.mu.RUnlock()
	return effectiveEdition(s.data.Edition), nil
}

// EditionState is a read-only observation of the current authoritative state.
// BasicAllowed is an eligibility check, not authorization to change edition.
// The eventual transition must repeat validation under the coordinated write guard.
type EditionState struct {
	Edition           string             `json:"edition"`
	OrganizationCount int                `json:"organizationCount"`
	BasicAllowed      bool               `json:"basicAllowed"`
	Deployment        *EditionDeployment `json:"deployment,omitempty"`
}

func (s *Store) EditionState(ctx context.Context) (EditionState, error) {
	if err := s.mu.AcquireRead(ctx); err != nil {
		return EditionState{}, err
	}
	defer s.mu.RUnlock()
	if err := validateEditionState(s.data); err != nil {
		return EditionState{}, err
	}
	candidate := s.data
	candidate.Edition = EditionBasic
	result := EditionState{Edition: effectiveEdition(s.data.Edition), OrganizationCount: len(s.data.Organizations), BasicAllowed: validateEditionState(candidate) == nil}
	if s.editionDeploymentActiveLocked() {
		result.Deployment = cloneEditionDeployment(s.data.EditionDeployment)
	}
	return result, nil
}

// PrepareInstallationRestore checks the restored snapshot against the actual
// target edition. A data backup is not an edition-change authorization. Keep
// other fields verbatim (including legacy fields) for the existing decoder.
// The offline restore caller holds the coordinated write guard or has stopped
// Core; the normal Store restore holds its write guard.
func PrepareInstallationRestore(raw, current []byte, configured string) ([]byte, error) {
	if err := ValidateSnapshot(raw); err != nil {
		return nil, err
	}
	var candidate state
	if err := json.Unmarshal(raw, &candidate); err != nil {
		return nil, err
	}
	configured = strings.ToLower(strings.TrimSpace(configured))
	if configured != "" && configured != EditionBasic && configured != EditionEnterprise {
		return nil, errors.New("INVALID_NELVI_EDITION")
	}
	if len(current) > 0 {
		if err := ValidateSnapshot(current); err != nil {
			return nil, err
		}
		var existing state
		if err := json.Unmarshal(current, &existing); err != nil {
			return nil, err
		}
		if configured != "" && effectiveEdition(existing.Edition) != configured {
			return nil, errors.New("EDITION_CHANGE_REQUIRES_HOST_APPLY")
		}
		if existing.EditionDeployment != nil {
			return nil, errors.New("EDITION_DEPLOYMENT_RECOVERY_REQUIRED")
		}
		candidate.Edition = existing.Edition
	} else if configured != "" {
		candidate.Edition = configured
	}
	if err := validateEditionState(candidate); err != nil {
		return nil, err
	}
	var document map[string]json.RawMessage
	if err := json.Unmarshal(raw, &document); err != nil {
		return nil, err
	}
	delete(document, "editionDeployment") // Restore never imports deployment authority.
	if candidate.Edition == "" {
		delete(document, "edition")
	} else {
		value, err := json.Marshal(candidate.Edition)
		if err != nil {
			return nil, err
		}
		document["edition"] = value
	}
	return json.MarshalIndent(document, "", "  ")
}
