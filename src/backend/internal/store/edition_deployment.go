package store

import (
	"context"
	"errors"
	"regexp"
)

// EditionDeployment is part of the existing coordinated state and is bound
// to a host update operation. It is not a public setting or API grant.
type EditionDeployment struct {
	OperationID string `json:"operationId"`
	Source      string `json:"source"`
	Target      string `json:"target"`
	Artifact    string `json:"artifact"`
}

var editionArtifactPattern = regexp.MustCompile(`^[0-9]{2}\.(0[1-9]|1[0-2])\.(0|[1-9][0-9]{0,2})\.[0-9]{6}[1-9][0-9]*(-dev)?$`)
var editionOperationPattern = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)

func cloneEditionDeployment(plan *EditionDeployment) *EditionDeployment {
	if plan == nil {
		return nil
	}
	copy := *plan
	return &copy
}

func (p EditionDeployment) valid() bool {
	return editionOperationPattern.MatchString(p.OperationID) && editionArtifactPattern.MatchString(p.Artifact) &&
		((p.Source == EditionBasic && p.Target == EditionEnterprise) || (p.Source == EditionEnterprise && p.Target == EditionBasic))
}

// A prepared edition change is private host authorization. It is not a user-facing mode.
func (s *Store) editionDeploymentActiveLocked() bool { return s.data.EditionDeployment != nil }
func (s *Store) editionDeploymentUpdatingLocked() bool {
	return s.data.EditionDeployment != nil && s.data.EditionDeployment.valid()
}
func validateEditionDeployment(data state) error {
	p := data.EditionDeployment
	if p == nil {
		return nil
	}
	if !p.valid() || (data.Edition != p.Source && data.Edition != p.Target) {
		return errors.New("INVALID_EDITION_DEPLOYMENT")
	}
	if p.Target == EditionBasic {
		data.Edition = EditionBasic
		return validateEditionState(data)
	}
	return nil
}
func (s *Store) BeginEditionDeployment(ctx context.Context, plan EditionDeployment) error {
	if !plan.valid() {
		return errors.New("INVALID_EDITION_DEPLOYMENT")
	}
	if err := s.mu.AcquireWrite(ctx); err != nil {
		return err
	}
	defer s.mu.Unlock()
	if p := s.data.EditionDeployment; p != nil {
		if *p == plan {
			return nil
		}
		return errors.New("EDITION_DEPLOYMENT_IDENTITY_CHANGED")
	}
	if s.data.Edition != plan.Source {
		return errors.New("EDITION_DEPLOYMENT_IDENTITY_CHANGED")
	}
	candidate := s.data
	candidate.Edition = plan.Target
	if err := validateEditionState(candidate); err != nil {
		return err
	}
	before := cloneState(s.data)
	s.data.EditionDeployment = cloneEditionDeployment(&plan)
	return s.persistMutationLocked(before)
}
func (s *Store) CompleteEditionDeployment(ctx context.Context, operationID, artifact string, adminWorkspace bool) error {
	if err := s.mu.AcquireWrite(ctx); err != nil {
		return err
	}
	defer s.mu.Unlock()
	p := s.data.EditionDeployment
	if p == nil {
		return nil
	}
	if !p.valid() || p.OperationID != operationID || p.Artifact != artifact || s.data.Edition != p.Target || adminWorkspace != (p.Target == EditionEnterprise) {
		return errors.New("EDITION_DEPLOYMENT_TARGET_NOT_APPLIED")
	}
	if err := validateEditionState(s.data); err != nil {
		return err
	}
	before := cloneState(s.data)
	s.data.EditionDeployment = nil
	return s.persistMutationLocked(before)
}
