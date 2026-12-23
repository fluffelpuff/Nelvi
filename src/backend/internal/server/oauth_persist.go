package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"sort"
	"strings"
	"time"

	"nelvi/internal/lockservice"
	"nelvi/internal/oauthclient"
	secretservice "nelvi/internal/secrets"
	"nelvi/internal/statebackend"
	"nelvi/internal/store"
)

var errOAuthStateUnavailable = statebackend.ErrUnavailable

type oauthStateStorage interface {
	OAuthRecords(context.Context, string) ([]store.OAuthStateRecord, error)
	OAuthRecord(context.Context, string) (store.OAuthStateRecord, bool, error)
	SaveOAuthRecord(context.Context, store.OAuthStateRecord) error
	ConsumeOAuthRecord(context.Context, string) (store.OAuthStateRecord, bool, error)
	DeleteOAuthRecord(context.Context, string) error
	DeleteOAuthRecordIfMatch(context.Context, store.OAuthStateRecord) (bool, error)
}

func (m *oauthManager) bind(storage oauthStateStorage, protector secretservice.Protector) error {
	m.storage = storage
	m.protector = protector
	if storage == nil {
		return errors.New("OAuth persistent state repository is unavailable")
	}
	records, err := storage.OAuthRecords(context.Background(), "")
	if err != nil {
		return statebackend.Unavailable(err)
	}
	if protector == nil {
		if len(m.providers) > 0 || len(records) > 0 {
			return errors.New("OAuth/OIDC needs NELVI_SECRETS_MASTER_KEY_FILE for encrypted persistent state")
		}
		return nil
	}
	// A wrong or rotated key must fail startup rather than silently dropping logins.
	for _, record := range records {
		if _, err := m.decrypt(record); err != nil {
			return fmt.Errorf("OAuth state cannot be decrypted (%s): %w", record.Key, err)
		}
	}
	return nil
}
func oauthKey(kind, id string) string { return "oauth:" + kind + ":" + id }
func oauthAAD(key string, expiry int64) []byte {
	return []byte(fmt.Sprintf("nelvi/oauth/v1|%s|%d", key, expiry))
}
func (m *oauthManager) decrypt(record store.OAuthStateRecord) ([]byte, error) {
	if m.protector == nil {
		return nil, errors.New("OAuth encryption not configured")
	}
	var env secretservice.Envelope
	if err := json.Unmarshal(record.Envelope, &env); err != nil {
		return nil, err
	}
	return m.protector.Open(env, oauthAAD(record.Key, record.ExpiresAt))
}
func (m *oauthManager) save(ctx context.Context, kind, id string, value any, expiry time.Time) error {
	if m.protector == nil || m.storage == nil {
		return errors.New("encrypted OAuth storage unavailable")
	}
	key := oauthKey(kind, id)
	plain, err := json.Marshal(value)
	if err != nil {
		return err
	}
	defer clear(plain)
	expires := int64(0)
	if !expiry.IsZero() {
		expires = expiry.Unix()
	}
	env, err := m.protector.Seal(plain, oauthAAD(key, expires))
	if err != nil {
		return err
	}
	data, err := json.Marshal(env)
	if err != nil {
		return err
	}
	if err := m.storage.SaveOAuthRecord(ctx, store.OAuthStateRecord{Key: key, Envelope: data, ExpiresAt: expires}); err != nil {
		return statebackend.Unavailable(err)
	}
	return nil
}
func (m *oauthManager) read(ctx context.Context, kind, id string, dest any, consume bool) (bool, error) {
	if m.protector == nil || m.storage == nil {
		return false, nil
	}
	key := oauthKey(kind, id)
	var record store.OAuthStateRecord
	var ok bool
	var err error
	if consume {
		record, ok, err = m.storage.ConsumeOAuthRecord(ctx, key)
		if err != nil {
			err = statebackend.Unavailable(err)
		}
	} else {
		record, ok, err = m.storage.OAuthRecord(ctx, key)
		if err != nil {
			err = statebackend.Unavailable(err)
		}
	}
	if err != nil || !ok {
		return false, err
	}
	plain, err := m.decrypt(record)
	if err != nil {
		return false, err
	}
	defer clear(plain)
	if err = json.Unmarshal(plain, dest); err != nil {
		return false, err
	}
	return true, nil
}
func (m *oauthManager) drop(ctx context.Context, kind, id string) error {
	if m.protector == nil || m.storage == nil {
		return errors.New("encrypted OAuth storage unavailable")
	}
	if err := m.storage.DeleteOAuthRecord(ctx, oauthKey(kind, id)); err != nil {
		return statebackend.Unavailable(err)
	}
	return nil
}
func (m *oauthManager) provider(ctx context.Context, id string) (oauthclient.Provider, bool, error) {
	providers, err := m.allProviders(ctx)
	if err != nil {
		return oauthclient.Provider{}, false, err
	}
	p, ok := providers[id]
	return p, ok, nil
}

type managedProvider struct {
	Provider oauthclient.Provider `json:"provider"`
	Disabled bool                 `json:"disabled"`
}

func (m *oauthManager) allProviders(ctx context.Context) (map[string]oauthclient.Provider, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	items := make(map[string]oauthclient.Provider, len(m.providers))
	for id, p := range m.providers {
		p.SubjectUserIDs = maps.Clone(p.SubjectUserIDs)
		items[id] = p
	}
	if m.protector == nil || m.storage == nil {
		return items, nil
	}
	records, err := m.storage.OAuthRecords(ctx, oauthKey("provider", ""))
	if err != nil {
		return nil, statebackend.Unavailable(err)
	}
	for _, record := range records {
		plain, err := m.decrypt(record)
		if err != nil {
			return nil, err
		}
		var managed managedProvider
		err = json.Unmarshal(plain, &managed)
		clear(plain)
		if err != nil {
			return nil, err
		}
		id := strings.TrimPrefix(record.Key, oauthKey("provider", ""))
		if managed.Disabled {
			delete(items, id)
		} else if managed.Provider.ID == id {
			items[id] = managed.Provider
		} else {
			return nil, errors.New("OAuth provider state ID mismatch")
		}
	}
	return items, nil
}
func (m *oauthManager) managedProviderIDs(ctx context.Context) (map[string]bool, error) {
	result := map[string]bool{}
	if m.storage != nil {
		records, err := m.storage.OAuthRecords(ctx, oauthKey("provider", ""))
		if err != nil {
			return nil, statebackend.Unavailable(err)
		}
		for _, r := range records {
			result[strings.TrimPrefix(r.Key, oauthKey("provider", ""))] = true
		}
	}
	return result, nil
}
func (m *oauthManager) saveProvider(ctx context.Context, p oauthclient.Provider) error {
	if err := oauthclient.ValidateProvider(p); err != nil {
		return err
	}
	return m.save(ctx, "provider", p.ID, managedProvider{Provider: p}, time.Time{})
}
func (m *oauthManager) disableProvider(ctx context.Context, id string) error {
	p, ok, err := m.provider(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("unknown provider")
	}
	return m.save(ctx, "provider", id, managedProvider{Provider: p, Disabled: true}, time.Time{})
}
func (m *oauthManager) providerSummary(ctx context.Context) ([]OAuthProviderView, error) {
	all, err := m.allProviders(ctx)
	if err != nil {
		return nil, err
	}
	managed, err := m.managedProviderIDs(ctx)
	if err != nil {
		return nil, err
	}
	result := make([]OAuthProviderView, 0, len(all))
	for _, p := range all {
		result = append(result, OAuthProviderView{
			ID: p.ID, Name: p.Name, Kind: p.Kind, Issuer: p.Issuer, ClientID: p.ClientID,
			RedirectURI: p.RedirectURI, RegistrationEndpoint: p.RegistrationEndpoint, AuthorizationEndpoint: p.AuthorizationEndpoint, TokenEndpoint: p.TokenEndpoint,
			JWKSURI: p.JWKSURI, Scopes: p.Scopes, AllowedOrigins: p.AllowedOrigins,
			HasClientSecret: p.ClientSecret != "", SubjectBindings: len(p.SubjectUserIDs), Managed: managed[p.ID],
		})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result, nil
}
func (m *oauthManager) putPending(ctx context.Context, value oauthPending) error {
	if err := lockservice.ContextError(ctx); err != nil {
		return err
	}
	if m.protector != nil {
		return m.save(ctx, "pending", value.State, value, value.Expires)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pending[value.State] = value
	return nil
}
func (m *oauthManager) takePending(ctx context.Context, state string) (oauthPending, bool, error) {
	var value oauthPending
	if m.protector != nil {
		ok, err := m.read(ctx, "pending", state, &value, true)
		return value, ok, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked()
	value, ok := m.pending[state]
	delete(m.pending, state)
	return value, ok, nil
}
func (m *oauthManager) putGrant(ctx context.Context, id string, value oidcGrant) error {
	if err := lockservice.ContextError(ctx); err != nil {
		return err
	}
	if m.protector != nil {
		return m.save(ctx, "grant", id, value, value.Expires)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.grants[id] = value
	return nil
}
func (m *oauthManager) takeGrant(ctx context.Context, id string) (oidcGrant, bool, error) {
	var value oidcGrant
	if m.protector != nil {
		ok, err := m.read(ctx, "grant", id, &value, true)
		return value, ok, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked()
	value, ok := m.grants[id]
	delete(m.grants, id)
	return value, ok, nil
}
func (m *oauthManager) putTicket(ctx context.Context, id string, value oauthPending) error {
	if err := lockservice.ContextError(ctx); err != nil {
		return err
	}
	if m.protector != nil {
		return m.save(ctx, "ticket", id, value, value.Expires)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tickets[id] = value
	return nil
}
func (m *oauthManager) takeTicket(ctx context.Context, id string) (oauthPending, bool, error) {
	var value oauthPending
	if m.protector != nil {
		ok, err := m.read(ctx, "ticket", id, &value, true)
		return value, ok, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked()
	value, ok := m.tickets[id]
	delete(m.tickets, id)
	return value, ok, nil
}

type persistedOAuthConnection struct {
	Value     oauthConnection `json:"connection"`
	ExpiresAt time.Time       `json:"expiresAt,omitempty"`
}

func (m *oauthManager) putConnection(ctx context.Context, key string, value oauthConnection) error {
	if err := lockservice.ContextError(ctx); err != nil {
		return err
	}
	if m.protector != nil {
		return m.save(ctx, "connection", key, persistedOAuthConnection{Value: value, ExpiresAt: value.Token.ExpiresAt}, time.Time{})
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.connections[key] = value
	return nil
}
func (m *oauthManager) getConnection(ctx context.Context, key string) (oauthConnection, bool, error) {
	if m.protector != nil {
		var saved persistedOAuthConnection
		ok, err := m.read(ctx, "connection", key, &saved, false)
		saved.Value.Token.ExpiresAt = saved.ExpiresAt
		return saved.Value, ok, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	value, ok := m.connections[key]
	return value, ok, nil
}
func (m *oauthManager) deleteConnection(ctx context.Context, key string) error {
	if err := lockservice.ContextError(ctx); err != nil {
		return err
	}
	if m.protector != nil {
		return m.drop(ctx, "connection", key)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.connections, key)
	return nil
}
func (m *oauthManager) decodeConnection(rec store.OAuthStateRecord) (oauthConnection, error) {
	plain, err := m.decrypt(rec)
	if err != nil {
		return oauthConnection{}, err
	}
	defer clear(plain)
	var saved persistedOAuthConnection
	if err := json.Unmarshal(plain, &saved); err != nil {
		return oauthConnection{}, err
	}
	saved.Value.Token.ExpiresAt = saved.ExpiresAt
	return saved.Value, nil
}

func (m *oauthManager) listConnections(ctx context.Context, prefix string) ([]oauthConnection, error) {
	if m.protector == nil {
		m.mu.Lock()
		defer m.mu.Unlock()
		out := []oauthConnection{}
		for key, c := range m.connections {
			if strings.HasPrefix(key, prefix) {
				out = append(out, c)
			}
		}
		return out, nil
	}
	out := []oauthConnection{}
	records, err := m.storage.OAuthRecords(ctx, oauthKey("connection", prefix))
	if err != nil {
		return nil, statebackend.Unavailable(err)
	}
	for _, rec := range records {
		connection, err := m.decodeConnection(rec)
		if err != nil {
			return nil, err
		}
		out = append(out, connection)
	}
	return out, nil
}

// removeConnectionsForGeneration uses the canonical encrypted state store.
// Compare-and-delete prevents a delayed cleanup from deleting a replacement
// connection even if the distributed guard is lost between read and commit.
func (m *oauthManager) removeConnectionsForGeneration(ctx context.Context, apps map[string]bool, installedAt time.Time) error {
	matches := func(c oauthConnection) bool {
		return apps[c.AppID] && c.Binding != "" && c.InstalledAt.Equal(installedAt)
	}
	if err := lockservice.Validate(ctx); err != nil {
		return err
	}
	if m.protector == nil {
		// A node started without a key must not acknowledge encrypted work
		// created by another node after startup.
		if m.storage != nil {
			records, err := m.storage.OAuthRecords(ctx, oauthKey("connection", ""))
			if err != nil {
				return statebackend.Unavailable(err)
			}
			for _, rec := range records {
				parts := strings.Split(strings.TrimPrefix(rec.Key, oauthKey("connection", "")), "|")
				if len(parts) != 4 || apps[parts[2]] {
					return statebackend.Unavailable(errors.New("OAuth cleanup encryption key unavailable"))
				}
			}
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		for key, c := range m.connections {
			if err := lockservice.ContextError(ctx); err != nil {
				return err
			}
			if matches(c) {
				delete(m.connections, key)
			}
		}
		return nil
	}
	records, err := m.storage.OAuthRecords(ctx, oauthKey("connection", ""))
	if err != nil {
		return statebackend.Unavailable(err)
	}
	var failures error
	for _, rec := range records {
		if err := lockservice.ContextError(ctx); err != nil {
			return errors.Join(failures, err)
		}
		parts := strings.Split(strings.TrimPrefix(rec.Key, oauthKey("connection", "")), "|")
		if len(parts) != 4 {
			failures = errors.Join(failures, errors.New("invalid OAuth connection record key"))
			continue
		}
		if !apps[parts[2]] {
			continue
		}
		c, err := m.decodeConnection(rec)
		if err != nil {
			failures = errors.Join(failures, err)
			continue
		}
		if c.UserID != parts[0] || c.OrganizationID != parts[1] || c.AppID != parts[2] || c.ProviderID != parts[3] {
			failures = errors.Join(failures, errors.New("OAuth connection record identity mismatch"))
			continue
		}
		if !matches(c) {
			continue
		}
		if err := lockservice.Validate(ctx); err != nil {
			return errors.Join(failures, err)
		}
		deleted, err := m.storage.DeleteOAuthRecordIfMatch(ctx, rec)
		if err != nil {
			failures = errors.Join(failures, statebackend.Unavailable(err))
		} else if !deleted {
			failures = errors.Join(failures, errors.New("OAuth connection changed during cleanup; retry required"))
		}
	}
	return failures
}
