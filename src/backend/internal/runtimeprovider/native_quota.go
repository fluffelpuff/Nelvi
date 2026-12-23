package runtimeprovider

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
)

// NativeQuotaPolicy applies aggregate declared reservations within one
// organization, across providers and login sessions. Zero means unlimited.
// This is an instance configuration, not a second quota store.
type NativeQuotaPolicy struct {
	PerUser NativeReservation `json:"perUser"`
	PerApp  NativeReservation `json:"perApp"`
}

func (p NativeQuotaPolicy) withoutCPURAM() NativeQuotaPolicy {
	p.PerUser.CPUMilli, p.PerUser.MemoryMiB, p.PerApp.CPUMilli, p.PerApp.MemoryMiB = 0, 0, 0, 0
	return p
}

func ParseNativeQuotaPolicy(raw string) (NativeQuotaPolicy, error) {
	var p NativeQuotaPolicy
	if strings.TrimSpace(raw) == "" {
		return p.withoutCPURAM(), nil
	}
	d := json.NewDecoder(strings.NewReader(raw))
	d.DisallowUnknownFields()
	if strings.TrimSpace(raw)[0] != '{' || d.Decode(&p) != nil || d.Decode(new(any)) != io.EOF {
		return p, errors.New("invalid native quota policy")
	}
	return p.withoutCPURAM(), nil
}

func (p NativeQuotaPolicy) Enabled() bool { return p.withoutCPURAM() != (NativeQuotaPolicy{}) }
func (p NativeQuotaPolicy) admit(candidate Session, existing []Session) error {
	if candidate.Native == nil || !ReservesCapacity(candidate) || !p.Enabled() {
		return nil
	}
	users, apps := []Session{candidate}, []Session{candidate}
	for _, s := range existing {
		if s.OrganizationID != candidate.OrganizationID || s.Native == nil || !ReservesCapacity(s) {
			continue
		}
		if s.UserID == candidate.UserID {
			users = append(users, s)
		}
		if s.AppID == candidate.AppID {
			apps = append(apps, s)
		}
	}
	u, _ := NativeReservations(users)
	a, _ := NativeReservations(apps)
	exceeds := func(r, limit NativeReservation) bool {
		return limit.Sessions > 0 && r.Sessions > limit.Sessions || limit.PIDs > 0 && r.PIDs > limit.PIDs
	}
	if exceeds(u, p.PerUser) || exceeds(a, p.PerApp) {
		return ErrCapacity
	}
	return nil
}

// Scoped policies add restrictions to the instance defaults. A user-specific
// policy never relaxes the organization or instance policy.
type NativeScopedQuota struct {
	OrganizationID string            `json:"organizationId"`
	UserID         string            `json:"userId"`
	Policy         NativeQuotaPolicy `json:"policy"`
}

func (q NativeScopedQuota) validate() error {
	if strings.TrimSpace(q.OrganizationID) == "" || strings.TrimSpace(q.OrganizationID) != q.OrganizationID || strings.TrimSpace(q.UserID) != q.UserID || (q.UserID != "" && q.Policy.PerApp != (NativeReservation{})) {
		return errors.New("invalid scoped native quota")
	}
	return nil
}

func (r *Local) NativeQuota(ctx context.Context, org, user string) (NativeQuotaPolicy, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.scopedQuota[[2]string{org, user}], nil
}
func (r *Local) SetNativeQuota(ctx context.Context, q NativeScopedQuota) error {
	q.Policy = q.Policy.withoutCPURAM()
	if err := q.validate(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.scopedQuota == nil {
		r.scopedQuota = make(map[[2]string]NativeQuotaPolicy)
	}
	r.scopedQuota[[2]string{q.OrganizationID, q.UserID}] = q.Policy
	return nil
}
