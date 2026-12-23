package serviceruntime

import (
	"context"
	"errors"
)

// WorkspaceDelegation carries only Core-derived authority. The opaque token is
// bound to the target runtime generation and to the synchronous invocation.
// Independent service lifecycle callbacks retain their existing instance token.
type WorkspaceDelegation struct {
	UserID, OrganizationID, AppID, SessionID, Host, Kind, AccessScope string
	Permissions                                                       []string
}

type delegationContextKey struct{}
type serviceDelegation struct {
	instanceID, generation string
	authority              WorkspaceDelegation
	ctx                    context.Context
}

func DelegationFromContext(ctx context.Context) (WorkspaceDelegation, bool) {
	a, ok := ctx.Value(delegationContextKey{}).(WorkspaceDelegation)
	return a, ok
}

// BindInvocation uses the existing runtime manager's credential authority. A
// token cannot outlive this call or be reused after a container restart.
func (m *Manager) BindInvocation(ctx context.Context, instance Instance, authority WorkspaceDelegation) (string, func(), error) {
	if ctx.Err() != nil {
		return "", nil, ctx.Err()
	}
	token, err := newServiceToken()
	if err != nil {
		return "", nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	item := m.instances[instance.ID]
	if item == nil || item.public.State != StateRunning || item.hostToken == "" || item.public.ContainerID != instance.ContainerID || item.public.ServiceVersion != instance.ServiceVersion || item.public.OrganizationID != authority.OrganizationID {
		return "", nil, ErrInvalidServiceToken
	}
	if len(m.delegations) >= 4096 {
		return "", nil, errors.New("too many active service invocations")
	}
	authority.Permissions = append([]string(nil), authority.Permissions...)
	if m.delegations == nil {
		m.delegations = map[string]serviceDelegation{}
	}
	m.delegations[token] = serviceDelegation{instanceID: instance.ID, generation: item.hostToken, authority: authority, ctx: ctx}
	return token, func() { m.mu.Lock(); delete(m.delegations, token); m.mu.Unlock() }, nil
}
