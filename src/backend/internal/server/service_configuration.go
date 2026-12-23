package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"nelvi/internal/nar"
	"nelvi/internal/serviceruntime"
	"nelvi/internal/store"
)

const (
	serviceConfigNamespacePrefix = "nar.service.config."
	serviceSecretNamespacePrefix = "nar.service.secrets."
	serviceConfigSettingKey      = "values"
	serviceSecretBindingsSetting = "bindings"
	maxServiceConfigBytes        = 64 * 1024
)

func serviceConfigNamespace(instance serviceruntime.Instance) string {
	return serviceConfigNamespacePrefix + strings.ToLower(strings.TrimSpace(instance.ServiceID))
}

func serviceSecretNamespace(instance serviceruntime.Instance) string {
	return serviceSecretNamespacePrefix + strings.ToLower(strings.TrimSpace(instance.ServiceID))
}

func (s *Server) serviceConfigValues(ctx context.Context, instance serviceruntime.Instance, spec nar.ServiceSpec, allowIncomplete bool) (map[string]any, []string, []string, error) {
	if instance.Scope != "organization" || strings.TrimSpace(instance.OrganizationID) == "" {
		return nil, nil, nil, errors.New("service configuration requires an organization-scoped service instance")
	}
	storedValues := map[string]any{}
	item, ok, readErr := s.store.Setting(ctx, store.SettingScopeOrganization, instance.OrganizationID, serviceConfigNamespace(instance), serviceConfigSettingKey)
	if readErr != nil {
		return nil, nil, nil, readErr
	}
	if ok {
		stored, valid := item.Value.(map[string]any)
		if !valid {
			return nil, nil, nil, errors.New("stored service configuration has an invalid format")
		}
		raw, err := json.Marshal(stored)
		if err != nil || len(raw) > maxServiceConfigBytes {
			return nil, nil, nil, fmt.Errorf("stored service configuration exceeds %d bytes or is invalid", maxServiceConfigBytes)
		}
		storedValues = stored
	}
	known := make(map[string]nar.ServiceConfigField, len(spec.Configuration))
	for _, field := range spec.Configuration {
		known[field.Key] = field
	}
	validValues := make(map[string]any, len(storedValues))
	invalidKeys := make([]string, 0)
	for key, value := range storedValues {
		field, exists := known[key]
		if !exists {
			invalidKeys = append(invalidKeys, key)
			continue
		}
		field.Required = false
		field.Default = nil
		normalized, err := nar.ValidateServiceConfiguration([]nar.ServiceConfigField{field}, map[string]any{key: value})
		if err != nil {
			invalidKeys = append(invalidKeys, key)
			continue
		}
		validValues[key] = normalized[key]
	}
	sort.Strings(invalidKeys)
	fields := append([]nar.ServiceConfigField(nil), spec.Configuration...)
	if allowIncomplete {
		for i := range fields {
			fields[i].Required = false
		}
	}
	normalized, err := nar.ValidateServiceConfiguration(fields, validValues)
	if err != nil {
		return nil, nil, invalidKeys, err
	}
	missing := make([]string, 0)
	if allowIncomplete {
		for _, field := range spec.Configuration {
			if field.Required {
				if _, ok := normalized[field.Key]; !ok {
					missing = append(missing, field.Key)
				}
			}
		}
	} else {
		if len(invalidKeys) > 0 {
			return nil, nil, invalidKeys, fmt.Errorf("service configuration contains obsolete or invalid keys: %s", strings.Join(invalidKeys, ", "))
		}
	}
	return normalized, missing, invalidKeys, nil
}

func (s *Server) saveServiceConfig(ctx context.Context, instance serviceruntime.Instance, spec nar.ServiceSpec, values map[string]any) (map[string]any, error) {
	if instance.Scope != "organization" || strings.TrimSpace(instance.OrganizationID) == "" {
		return nil, errors.New("service configuration requires an organization-scoped service instance")
	}
	normalized, err := nar.ValidateServiceConfiguration(spec.Configuration, values)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(normalized)
	if err != nil {
		return nil, fmt.Errorf("encode service configuration: %w", err)
	}
	if len(raw) > maxServiceConfigBytes {
		return nil, fmt.Errorf("service configuration exceeds %d bytes", maxServiceConfigBytes)
	}
	if _, err := s.store.SetSetting(ctx, store.SettingScopeOrganization, instance.OrganizationID, serviceConfigNamespace(instance), serviceConfigSettingKey, normalized); err != nil {
		return nil, err
	}
	return normalized, nil
}

func (s *Server) serviceSecretBindings(ctx context.Context, instance serviceruntime.Instance) (map[string]string, error) {
	if instance.Scope != "organization" || strings.TrimSpace(instance.OrganizationID) == "" {
		return nil, errors.New("service secret bindings require an organization-scoped service instance")
	}
	item, ok, readErr := s.store.Setting(ctx, store.SettingScopeOrganization, instance.OrganizationID, serviceSecretNamespace(instance), serviceSecretBindingsSetting)
	if readErr != nil {
		return nil, readErr
	}
	if !ok {
		return map[string]string{}, nil
	}
	stored, valid := item.Value.(map[string]any)
	if !valid || len(stored) > 64 {
		return nil, errors.New("stored service secret bindings have an invalid format or exceed 64 aliases")
	}
	raw, err := json.Marshal(stored)
	if err != nil || len(raw) > maxServiceConfigBytes {
		return nil, fmt.Errorf("stored service secret bindings exceed %d bytes or are invalid", maxServiceConfigBytes)
	}
	result := make(map[string]string, len(stored))
	for alias, raw := range stored {
		secretID, ok := raw.(string)
		secretID = strings.TrimSpace(secretID)
		if !nar.ValidIdentifier(alias) || !ok || secretID == "" || len(secretID) > 128 {
			return nil, fmt.Errorf("stored service secret binding %q is invalid", alias)
		}
		result[alias] = secretID
	}
	return result, nil
}

func (s *Server) bindServiceSecret(ctx context.Context, instance serviceruntime.Instance, spec nar.ServiceSpec, alias, secretID string) (map[string]string, bool, error) {
	alias = strings.TrimSpace(alias)
	secretID = strings.TrimSpace(secretID)
	if !nar.ValidIdentifier(alias) || !serviceSecretDeclared(spec, alias) {
		return nil, false, errors.New("secret alias is not declared by this service")
	}
	s.serviceSecretBindingsMu.Lock()
	defer s.serviceSecretBindingsMu.Unlock()
	bindings, err := s.serviceSecretBindings(ctx, instance)
	if err != nil {
		return nil, false, err
	}
	if secretID == "" {
		delete(bindings, alias)
	} else {
		secret, ok, readErr := s.store.SecretByIDForOrganization(ctx, instance.OrganizationID, secretID)
		if readErr != nil {
			return nil, false, readErr
		}
		if !ok || secret.Scope != store.SecretScopeOrganization || secret.ScopeID != "" {
			return nil, false, nil
		}
		bindings[alias] = secret.ID
	}
	if err := s.saveServiceSecretBindings(ctx, instance, bindings); err != nil {
		return nil, false, err
	}
	return bindings, true, nil
}

func (s *Server) saveServiceSecretBindings(ctx context.Context, instance serviceruntime.Instance, bindings map[string]string) error {
	if instance.Scope != "organization" || strings.TrimSpace(instance.OrganizationID) == "" {
		return errors.New("service secret bindings require an organization-scoped service instance")
	}
	if len(bindings) > 64 {
		return errors.New("service secret bindings exceed 64 aliases")
	}
	stored := make(map[string]any, len(bindings))
	for alias, secretID := range bindings {
		secretID = strings.TrimSpace(secretID)
		if !nar.ValidIdentifier(alias) || secretID == "" || len(secretID) > 128 {
			return fmt.Errorf("service secret binding %q is invalid", alias)
		}
		stored[alias] = secretID
	}
	raw, err := json.Marshal(stored)
	if err != nil || len(raw) > maxServiceConfigBytes {
		return fmt.Errorf("service secret bindings exceed %d bytes or are invalid", maxServiceConfigBytes)
	}
	_, err = s.store.SetSetting(ctx, store.SettingScopeOrganization, instance.OrganizationID, serviceSecretNamespace(instance), serviceSecretBindingsSetting, stored)
	return err
}

func serviceConfigSchemaView(fields []nar.ServiceConfigField) []ServiceConfigFieldView {
	result := make([]ServiceConfigFieldView, 0, len(fields))
	for _, field := range fields {
		item := ServiceConfigFieldView{Key: field.Key, Type: field.Type, Required: field.Required, Description: field.Description, Default: field.Default, MaxLength: field.MaxLength}
		if len(field.Enum) > 0 {
			item.Enum = append([]string(nil), field.Enum...)
		}
		result = append(result, item)
	}
	return result
}

func serviceSecretBindingsView(ctx context.Context, spec nar.ServiceSpec, bindings map[string]string, dataStore interface {
	SecretByIDForOrganization(context.Context, string, string) (store.SecretRecord, bool, error)
}, organizationID string) ([]ServiceSecretBindingView, error) {
	result := make([]ServiceSecretBindingView, 0, len(spec.Secrets))
	for _, declaration := range spec.Secrets {
		item := ServiceSecretBindingView{ID: declaration.ID, Description: declaration.Description, Required: declaration.Required}
		if secretID := bindings[declaration.ID]; secretID != "" {
			secret, ok, err := dataStore.SecretByIDForOrganization(ctx, organizationID, secretID)
			if err != nil {
				return nil, err
			}
			if ok && secret.Scope == store.SecretScopeOrganization && secret.ScopeID == "" {
				item.Bound = true
				item.Secret = &ServiceSecretRefView{ID: secret.ID, Name: secret.Name, Revision: secret.Revision, UpdatedAt: secret.UpdatedAt}
			}
		}
		result = append(result, item)
	}
	return result, nil
}

func serviceMissingRequiredSecrets(spec nar.ServiceSpec, bindings map[string]string) []string {
	missing := make([]string, 0)
	for _, declaration := range spec.Secrets {
		if declaration.Required && strings.TrimSpace(bindings[declaration.ID]) == "" {
			missing = append(missing, declaration.ID)
		}
	}
	return missing
}

func serviceSecretDeclared(spec nar.ServiceSpec, alias string) bool {
	for _, item := range spec.Secrets {
		if item.ID == alias {
			return true
		}
	}
	return false
}
