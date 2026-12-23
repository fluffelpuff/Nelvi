package server

import (
	"nelvi/internal/authz"

	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"nelvi/internal/coremodel"
	"nelvi/internal/networkgateway"
	"nelvi/internal/protocol"
	secretservice "nelvi/internal/secrets"
	"nelvi/internal/store"
)

func (s *Server) dispatchNetwork(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	request := rc.request
	switch request.Method {
	case "network.status":
		permissionAuthority1, permissionAuthorityErr1 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr1 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr1)), true
		}
		if !permissionAuthority1.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority1.User
		if !authz.DecideSnapshot(permissionAuthority1, "nelvi.network.read").Allowed {
			return immediate(permissionDenied(request.ID, "nelvi.network.read")), true
		}
		auditCount, err := s.store.NetworkAuditCountForOrganization(rc, user.OrganizationID)
		if err != nil {
			return immediate(stateFailure(request.ID, err)), true
		}
		return immediate(protocol.OK(request.ID, NetworkStatusView{Gateway: s.network.Status(), SystemPolicy: s.systemNetworkPolicy(), BundlePolicies: s.currentRegistry().NetworkPolicies(), AuditRecords: auditCount})), true
	case "network.audit.list":
		permissionAuthority2, permissionAuthorityErr2 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr2 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr2)), true
		}
		if !permissionAuthority2.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
		}
		user = permissionAuthority2.User
		if !authz.DecideSnapshot(permissionAuthority2, "nelvi.network.read").Allowed || !authz.DecideSnapshot(permissionAuthority2, "nelvi.audit.read").Allowed {
			permissionAuthority3, permissionAuthorityErr3 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
			if permissionAuthorityErr3 != nil {
				return immediate(stateFailure(rc.request.ID, permissionAuthorityErr3)), true
			}
			if !permissionAuthority3.Found {
				return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
			}
			user = permissionAuthority3.User
			if !authz.DecideSnapshot(permissionAuthority3, "nelvi.network.read").Allowed {
				return immediate(permissionDenied(request.ID, "nelvi.network.read")), true
			}
			return immediate(permissionDenied(request.ID, "nelvi.audit.read")), true
		}
		var input struct {
			Limit int `json:"limit"`
		}
		if len(request.Params) > 0 {
			if err := decode(request.Params, &input); err != nil {
				return immediate(invalidParams(request.ID, err)), true
			}
		}
		if input.Limit < 0 || input.Limit > 1000 {
			return immediate(invalidParams(request.ID, fmt.Errorf("limit muss zwischen 0 und 1000 liegen"))), true
		}
		items, err := s.store.ListNetworkAuditForOrganization(rc, user.OrganizationID, input.Limit)
		if err != nil {
			return immediate(stateFailure(request.ID, err)), true
		}
		auditCount, err := s.store.NetworkAuditCountForOrganization(rc, user.OrganizationID)
		if err != nil {
			return immediate(stateFailure(request.ID, err)), true
		}
		return immediate(protocol.OK(request.ID, map[string]any{"items": items, "total": auditCount})), true
	case "network.request":
		return s.executeNetworkRequest(rc, user), true
	default:
		return dispatchResult{}, false
	}
}

func (s *Server) executeNetworkRequest(rc *requestContext, user store.PublicUser) dispatchResult {
	request := rc.request
	var input struct {
		Method        string                        `json:"method"`
		URL           string                        `json:"url"`
		Headers       map[string]string             `json:"headers"`
		Body          string                        `json:"body"`
		BodyBase64    string                        `json:"bodyBase64"`
		SecretHeaders []networkgateway.SecretHeader `json:"secretHeaders"`
	}
	if err := decode(request.Params, &input); err != nil {
		return immediate(invalidParams(request.ID, err))
	}
	if input.Body != "" && input.BodyBase64 != "" {
		return immediate(invalidParams(request.ID, errors.New("body und bodyBase64 dürfen nicht gleichzeitig gesetzt sein")))
	}
	var body []byte
	if input.BodyBase64 != "" {
		decoded, err := base64.StdEncoding.DecodeString(input.BodyBase64)
		if err != nil {
			return immediate(invalidParams(request.ID, fmt.Errorf("bodyBase64: %w", err)))
		}
		body = decoded
	} else {
		body = []byte(input.Body)
	}

	policy, consumer, permission, err := s.networkPolicyForRequest(request, user)
	if err != nil {
		return immediate(failureResponse(request.ID, protocol.Error{Code: "NETWORK_POLICY_DENIED", Message: err.Error(), Category: "permission", Retryable: false}, err))
	}
	permissionAuthority4, permissionAuthorityErr4 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
	if permissionAuthorityErr4 != nil {
		return immediate(stateFailure(rc.request.ID, permissionAuthorityErr4))
	}
	if !permissionAuthority4.Found {
		return immediate(permissionDenied(rc.request.ID, "authenticated identity"))
	}
	user = permissionAuthority4.User
	if permission != "" && !authz.DecideSnapshot(permissionAuthority4, permission).Allowed {
		return immediate(permissionDenied(request.ID, permission))
	}

	started := time.Now()
	response, auditInfo, callErr := s.network.Do(rc.Context, policy, networkgateway.Request{Method: input.Method, URL: input.URL, Headers: input.Headers, Body: body, SecretHeaders: input.SecretHeaders}, func(ctx context.Context, binding networkgateway.SecretHeader) ([]byte, error) {
		meta, ok, readErr := s.secrets.MetadataByReference(ctx, binding.Reference)
		if readErr != nil {
			return nil, readErr
		}
		if !ok {
			return nil, &networkgateway.Error{Code: "NETWORK_SECRET_NOT_FOUND", Message: "referenziertes Secret wurde nicht gefunden", Retryable: false}
		}
		if !secretAllowedForConsumer(meta, consumer) {
			return nil, &networkgateway.Error{Code: "NETWORK_SECRET_SCOPE_DENIED", Message: "Secret-Scope passt nicht zum Network-Consumer", Retryable: false}
		}
		value, err := s.secrets.Resolve(ctx, binding.Reference, secretResolveContext(consumer, ""), s.secretAuditContext(rc, user))
		if err != nil {
			return nil, &networkgateway.Error{Code: "NETWORK_SECRET_RESOLVE_FAILED", Message: "Secret konnte nicht serverseitig aufgelöst werden", Retryable: false, Cause: err}
		}
		return value, nil
	})
	duration := time.Since(started).Milliseconds()
	entry := store.NetworkAuditEntry{Method: auditInfo.Method, Scheme: auditInfo.Scheme, Host: auditInfo.Host, Port: auditInfo.Port, Path: auditInfo.Path, DurationMs: duration, SecretCount: auditInfo.SecretCount}
	if callErr != nil {
		entry.Outcome = "error"
		entry.ErrorCode = networkgateway.ErrorCode(callErr)
		_ = s.appendNetworkAuditAndBroadcast(entry, s.networkAuditContext(rc, user, consumer))
		return immediate(networkError(request.ID, callErr))
	}
	entry.Outcome = "success"
	entry.StatusCode = response.Status
	entry.ResponseBytes = response.Bytes
	entry.DurationMs = response.DurationMs
	_ = s.appendNetworkAuditAndBroadcast(entry, s.networkAuditContext(rc, user, consumer))
	return immediate(protocol.OK(request.ID, response))
}

type networkConsumer struct{ Kind, ID, BundleID, InstallationID, OrganizationID string }

func (s *Server) networkPolicyForRequest(request protocol.Request, user store.PublicUser) (networkgateway.Policy, networkConsumer, string, error) {
	if request.Context != nil && strings.TrimSpace(request.Context.AppID) != "" {
		return networkgateway.Policy{}, networkConsumer{}, "", errors.New("Apps haben keine eigene Network-Policy")
	}
	consumer := networkConsumer{Kind: "system", ID: user.ID, OrganizationID: user.OrganizationID}
	policy := s.systemNetworkPolicy()
	policy.ConsumerID = user.ID
	return policy, consumer, "nelvi.network.request", nil
}

func (s *Server) systemNetworkPolicy() networkgateway.Policy {
	private := map[string]bool{}
	for _, host := range s.cfg.NetworkAllowPrivateHosts {
		private[normalizeNetworkHost(host)] = true
	}
	targets := make([]networkgateway.Target, 0, len(s.cfg.NetworkAllowedHosts))
	for _, raw := range s.cfg.NetworkAllowedHosts {
		host, explicitPort := parseNetworkHostEntry(raw)
		if host == "" {
			continue
		}
		schemes := []string{"https"}
		ports := []int{443}
		if s.cfg.NetworkAllowHTTP {
			schemes = append(schemes, "http")
			ports = append(ports, 80)
		}
		if explicitPort > 0 {
			ports = []int{explicitPort}
		}
		targets = append(targets, networkgateway.Target{Host: host, Schemes: schemes, Ports: ports, Methods: []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE"}, AllowPrivate: private[host], RateLimitPerMinute: s.cfg.NetworkRateLimitPerMinute, MaxResponseBytes: int64(s.cfg.NetworkMaxResponseBytes)})
	}
	return networkgateway.Policy{ConsumerKind: "system", ConsumerID: "core", Targets: targets}
}

func gatewayPolicy(consumer networkConsumer, policy coremodel.NetworkPolicyDefinition) networkgateway.Policy {
	result := networkgateway.Policy{ConsumerKind: consumer.Kind, ConsumerID: consumer.ID, BundleID: consumer.BundleID}
	for _, target := range policy.Targets {
		result.Targets = append(result.Targets, networkgateway.Target{Host: target.Host, Schemes: target.Schemes, Ports: target.Ports, Methods: target.Methods, AllowPrivate: target.AllowPrivate, RateLimitPerMinute: target.RateLimitPerMinute, MaxResponseBytes: target.MaxResponseBytes})
	}
	return result
}

func (s *Server) bundleInstallationID(bundleID string) string {
	items, err := s.installer.List()
	if err != nil {
		return ""
	}
	for _, item := range items {
		if item.Enabled && item.BundleID == bundleID {
			return item.ID
		}
	}
	return ""
}

func secretAllowedForConsumer(secret store.PublicSecret, consumer networkConsumer) bool {
	sameOrganization := consumer.OrganizationID != "" && secret.OrganizationID == consumer.OrganizationID
	switch consumer.Kind {
	case "system":
		return secret.Scope == store.SecretScopeSystem || (secret.Scope == store.SecretScopeOrganization && sameOrganization)
	case "app":
		return sameOrganization && secret.Scope == store.SecretScopeBundle && consumer.InstallationID != "" && secret.ScopeID == consumer.InstallationID
	case "addon":
		return sameOrganization && secret.Scope == store.SecretScopeAddon && secret.ScopeID == consumer.ID
	default:
		return false
	}
}
func secretResolveContext(consumer networkConsumer, host string) secretservice.ResolveContext {
	return secretservice.ResolveContext{ConsumerKind: consumer.Kind, ConsumerID: consumer.ID, Purpose: "network.request " + host}
}

func (s *Server) networkAuditContext(rc *requestContext, user store.PublicUser, consumer networkConsumer) store.NetworkAuditContext {
	return store.NetworkAuditContext{OrganizationID: user.OrganizationID, UserID: user.ID, Username: user.Username, RequestID: rc.request.ID, ClientKind: rc.client.clientInfo.Kind, ClientName: rc.client.clientName, ConsumerKind: consumer.Kind, ConsumerID: consumer.ID, BundleID: consumer.BundleID, Retention: s.cfg.NetworkAuditRetention}
}

func networkError(id string, err error) protocol.Response {
	if response, ok := persistenceResponse(id, err); ok {
		return response
	}
	code := networkgateway.ErrorCode(err)
	category := "network"
	if code == "NETWORK_TARGET_NOT_ALLOWED" || code == "NETWORK_PRIVATE_TARGET_BLOCKED" || code == "NETWORK_SECRET_SCOPE_DENIED" {
		category = "permission"
	}
	if code == "NETWORK_INVALID_URL" || code == "NETWORK_INVALID_PORT" || code == "NETWORK_SCHEME_NOT_ALLOWED" || code == "NETWORK_METHOD_NOT_ALLOWED" || code == "NETWORK_INVALID_HEADER" || code == "NETWORK_HEADER_NOT_ALLOWED" || code == "NETWORK_INVALID_SECRET_BINDING" {
		category = "validation"
	}
	return failureResponse(id, protocol.Error{Code: code, Message: err.Error(), Category: category, Retryable: networkgateway.Retryable(err)}, err)
}

func normalizeNetworkHost(value string) string {
	host, _ := parseNetworkHostEntry(value)
	return host
}

func parseNetworkHostEntry(value string) (string, int) {
	value = strings.TrimSpace(value)
	if strings.Contains(value, "://") {
		if u, err := url.Parse(value); err == nil {
			port := 0
			if u.Port() != "" {
				port, _ = strconv.Atoi(u.Port())
			}
			return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(u.Hostname())), "."), port
		}
	}
	if host, portText, err := net.SplitHostPort(value); err == nil {
		port, _ := strconv.Atoi(portText)
		return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), "."), port
	}
	if strings.Count(value, ":") == 1 {
		parts := strings.SplitN(value, ":", 2)
		if port, err := strconv.Atoi(parts[1]); err == nil && port > 0 && port <= 65535 {
			return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(parts[0])), "."), port
		}
	}
	return strings.TrimSuffix(strings.ToLower(strings.Trim(strings.TrimSpace(value), "[]")), "."), 0
}
