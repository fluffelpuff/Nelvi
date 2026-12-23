package server

import (
	"nelvi/internal/authz"

	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"nelvi/internal/bundle"
	"nelvi/internal/coremodel"
	"nelvi/internal/lockservice"
	"nelvi/internal/persistence"
	"nelvi/internal/protocol"
	"nelvi/internal/registry"
	"nelvi/internal/runtimeprovider"
	"nelvi/internal/statebackend"
	"nelvi/internal/store"
	"nelvi/internal/workspace"
)

func validateStoredEntities(ctx context.Context, dataStore persistence.EntityStore, reg *registry.Registry) error {
	counts, err := dataStore.EntityCounts(ctx)
	if err != nil {
		return err
	}
	for entityType, count := range counts {
		registered, ok := reg.Entity(entityType)
		if !ok {
			return fmt.Errorf("stored entity type %s has %d records but is not registered", entityType, count)
		}
		records, err := dataStore.ListEntities(ctx, entityType)
		if err != nil {
			return err
		}
		for _, record := range records {
			if err := coremodel.ValidateObject(coremodel.ObjectSchema{Fields: registered.Definition.Fields}, record.Data); err != nil {
				return fmt.Errorf("stored entity %s/%s violates active schema: %w", entityType, record.ID, err)
			}
		}
	}
	return nil
}

func (s *Server) currentRegistry() *registry.Registry {
	s.registryMu.RLock()
	defer s.registryMu.RUnlock()
	return s.registry
}

func (s *Server) validateRegistryLoad(ctx context.Context, loaded bundle.LoadResult, generation uint64) (*registry.Registry, error) {
	next, err := registry.Build(loaded.Manifests, generation)
	if err != nil {
		return nil, err
	}
	if err := validateStoredEntities(ctx, s.store, next); err != nil {
		return nil, err
	}
	groups, err := s.store.ListGroups(ctx)
	if err != nil {
		return nil, err
	}
	for _, group := range groups {
		for _, permission := range group.Permissions {
			if permission == "*" {
				continue
			}
			if !next.HasPermission(permission) {
				return nil, fmt.Errorf("group %s references permission %s that would disappear", group.Name, permission)
			}
		}
	}
	return next, nil
}

func (s *Server) reloadRegistry(ctx context.Context) (registry.Snapshot, error) {
	loaded, err := s.installer.ActiveManifests()
	if err != nil {
		return registry.Snapshot{}, err
	}
	current := s.currentRegistry()
	next, err := s.validateRegistryLoad(ctx, loaded, current.Generation()+1)
	if err != nil {
		return registry.Snapshot{}, err
	}
	if _, err := registry.ValidateSchemaTransition(current, next); err != nil {
		return registry.Snapshot{}, err
	}
	s.registryMu.Lock()
	defer s.registryMu.Unlock()
	if err := lockservice.Validate(ctx); err != nil {
		return registry.Snapshot{}, fmt.Errorf("%w: registry guard: %w", statebackend.ErrUnavailable, err)
	}
	s.registry = next
	s.bundleScan = loaded.Scanned
	return next.Snapshot(), nil
}

// A local registry reload may have succeeded even when its notification failed.
// Keep that notification pending until the existing event bus accepts it.
func (s *Server) reloadRegistryForPublication(ctx context.Context) (registry.Snapshot, error) {
	snapshot, err := s.reloadRegistry(ctx)
	if err == nil {
		s.registryPublishPending.Store(true)
	}
	return snapshot, err
}

func (s *Server) publishRegistryReload(ctx context.Context, snapshot registry.Snapshot) error {
	if err := s.publishBundleEvent(ctx, "nelvi.registry.reloaded", map[string]any{"generation": snapshot.Generation, "bundles": len(snapshot.Bundles), "originNode": s.node.ID}); err != nil {
		return err
	}
	s.registryPublishPending.Store(false)
	return nil
}

// The installed bundle state is canonical. No second persistent registry state
// is needed to detect a missed or interrupted registry publication.
func (s *Server) registryMatchesInstallations(items []bundle.Installation) bool {
	s.registryMu.RLock()
	defer s.registryMu.RUnlock()
	count := 0
	for _, item := range items {
		if !item.Enabled {
			continue
		}
		count++
		info, ok := s.registry.Bundle(item.BundleID)
		if !ok || info.Version != item.CurrentVersion || filepath.Base(filepath.Dir(filepath.Dir(info.Path))) != item.ID {
			return false
		}
	}
	return count == s.bundleScan
}

// Use the existing Core maintenance loop, bundle lock, canonical installer and
// registry reload. A failed post-commit publication is recovered without a
// second mutation or administrator intervention. Every Core independently
// compares the installed state, so an origin-node crash cannot hide a change.
func (s *Server) reconcileBundleRegistry(ctx context.Context) error {
	if s.locks == nil {
		return nil
	} // dedicated file service has no registry authority
	items, err := s.installer.List()
	if err != nil {
		return err
	}
	if s.registryMatchesInstallations(items) && !s.registryPublishPending.Load() {
		return nil
	}
	guard, err := s.locks.Acquire(ctx, "bundle.registry")
	if err != nil {
		return err
	}
	defer guard.Release()
	items, err = s.installer.List()
	if err != nil {
		return err
	}
	if !s.registryMatchesInstallations(items) {
		snapshot, err := s.reloadRegistryForPublication(guard.Context())
		if err != nil {
			return err
		}
		return s.publishRegistryReload(guard.Context(), snapshot)
	}
	if s.registryPublishPending.Load() {
		return s.publishRegistryReload(guard.Context(), s.currentRegistry().Snapshot())
	}
	return nil
}

func (s *Server) validateBundleCandidate(ctx context.Context, loaded bundle.LoadResult) (registry.SchemaTransitionReport, error) {
	current := s.currentRegistry()
	next, err := s.validateRegistryLoad(ctx, loaded, current.Generation()+1)
	if err != nil {
		return registry.SchemaTransitionReport{}, err
	}
	return registry.ValidateSchemaTransition(current, next)
}

func (s *Server) publishBundleEvent(ctx context.Context, topic string, data any) error {
	if err := lockservice.Validate(ctx); err != nil {
		return fmt.Errorf("%w: bundle publication: %w", statebackend.ErrUnavailable, err)
	}
	if _, err := s.publishEventContext(ctx, "", topic, "", data); err != nil {
		return fmt.Errorf("%w: bundle event: %w", statebackend.ErrUnavailable, err)
	}
	return nil
}

func bundleMutationError(id, code string, inst bundle.Installation, err error) protocol.Response {
	if inst.ID == "" {
		return applicationError(id, code, err)
	}
	return protocol.FailWith(id, protocol.Error{Code: code, Message: "Bundle-Zustand wurde bereits gespeichert; Folgeoperation fehlgeschlagen: " + err.Error(), Category: "conflict", Retryable: false, Details: map[string]any{"installation": inst, "committed": true}})
}

func (s *Server) dispatchCoreModel(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	request := rc.request
	switch request.Method {
	case "registry.reload", "bundles.install", "bundles.enable", "bundles.disable", "bundles.rollback", "bundles.uninstall":
		guard, lockErr := s.locks.Acquire(rc.Context, "bundle.registry")
		if lockErr != nil {
			return immediate(lockFailure(request.ID, lockErr)), true
		}
		parentContext := rc.Context
		rc.Context = guard.Context()
		unlock := func() { guard.Release(); rc.Context = parentContext }
		defer unlock()
		if err := lockservice.ContextError(rc.Context); err != nil {
			return immediate(guardFailure(request.ID, err)), true
		}
	}
	reg := s.currentRegistry()
	var decisionAuthority store.AuthorizationSnapshot
	require := func(permission string) (dispatchResult, bool) {
		if rc.visitorScope != nil && user.Kind == store.PrincipalComposeVisitor {
			visitor, ok, err := s.store.ComposeVisitorByID(rc.Context, user.ID, user.OrganizationID, rc.visitorScope.AppID)
			if err != nil {
				return immediate(stateFailure(request.ID, err)), true
			}
			if !ok || visitor.ID != rc.visitorScope.UserID {
				return immediate(permissionDenied(request.ID, permission)), true
			}
			user = visitor
			allowed, err := s.composeVisitorEntityPermission(rc.Context, user, rc.visitorScope.AppID, permission)
			if err != nil {
				return immediate(stateFailure(request.ID, err)), true
			}
			if allowed {
				return dispatchResult{}, false
			}
			return immediate(permissionDenied(request.ID, permission)), true
		}
		authority, err := s.actorAuthority(rc.Context, user)
		if err != nil {
			return immediate(stateFailure(request.ID, err)), true
		}
		decisionAuthority = authority
		if authority.Found {
			user = authority.User
			if user.Kind != store.PrincipalComposeVisitor && authz.DecideSnapshot(authority, permission).Allowed {
				return dispatchResult{}, false
			}
		}
		return immediate(permissionDenied(request.ID, permission)), true
	}
	switch request.Method {
	case "apps.catalog":
		catalog, err := s.appCatalog(rc.Context, user, requestLocale(request))
		if err != nil {
			if response, ok := persistenceResponse(request.ID, err); ok {
				return immediate(response), true
			}
			return immediate(applicationError(request.ID, "APP_CATALOG_UNAVAILABLE", err)), true
		}
		return immediate(protocol.OK(request.ID, catalog)), true
	case "registry.snapshot":
		if result, denied := require("nelvi.registry.read"); denied {
			return result, true
		}
		snapshot := s.registrySnapshotForAuthority(decisionAuthority)
		return immediate(protocol.OK(request.ID, snapshot)), true
	case "schemas.list":
		if result, denied := require("nelvi.registry.read"); denied {
			return result, true
		}
		snapshot := s.registrySnapshotForAuthority(decisionAuthority)
		return immediate(protocol.OK(request.ID, snapshot.Schemas)), true
	case "audit.commands.list":
		if result, denied := require("nelvi.audit.read"); denied {
			return result, true
		}
		var input struct {
			Limit int `json:"limit"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		if input.Limit < 0 || input.Limit > 1000 {
			return immediate(invalidParams(request.ID, fmt.Errorf("limit muss zwischen 0 und 1000 liegen"))), true
		}
		if user.OrganizationID != "" {
			items, err := s.store.ListCommandAuditForOrganization(rc, user.OrganizationID, input.Limit)
			if err != nil {
				return immediate(stateFailure(request.ID, err)), true
			}
			total, err := s.store.CommandAuditCountForOrganization(rc, user.OrganizationID)
			if err != nil {
				return immediate(stateFailure(request.ID, err)), true
			}
			return immediate(protocol.OK(request.ID, map[string]any{"items": items, "total": total})), true
		}
		items, err := s.store.ListCommandAudit(rc, input.Limit)
		if err != nil {
			return immediate(stateFailure(request.ID, err)), true
		}
		total, err := s.store.CommandAuditCount(rc)
		if err != nil {
			return immediate(stateFailure(request.ID, err)), true
		}
		return immediate(protocol.OK(request.ID, map[string]any{"items": items, "total": total})), true
	case "schemas.get":
		if result, denied := require("nelvi.registry.read"); denied {
			return result, true
		}
		var input struct {
			ID string `json:"id"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		schema, ok := reg.Schema(strings.TrimSpace(input.ID))
		var orgCondition2 bool
		var orgReadErr2 error
		orgCondition2 = !ok
		if !orgCondition2 {
			orgCondition2, orgReadErr2 = s.registrySourceVisible(rc.Context, user, schema.Summary.Source)
			if orgReadErr2 != nil {
				return immediate(stateFailure(request.ID, orgReadErr2)), true
			}
			orgCondition2 = !orgCondition2
		}
		if orgCondition2 {
			return immediate(notFound(request.ID, "SCHEMA_NOT_FOUND", "Schema wurde nicht gefunden.")), true
		}
		return immediate(protocol.OK(request.ID, schema)), true
	case "registry.reload":
		if result, denied := require("nelvi.registry.reload"); denied {
			return result, true
		}
		snapshot, err := s.reloadRegistryForPublication(rc.Context)
		if err != nil {
			if response, ok := persistenceResponse(request.ID, err); ok {
				return immediate(response), true
			}
			return immediate(failureResponse(request.ID, protocol.Error{Code: "REGISTRY_RELOAD_FAILED", Message: err.Error(), Category: "conflict", Retryable: false}, err)), true
		}
		if err := s.publishRegistryReload(rc.Context, snapshot); err != nil {
			return immediate(applicationError(request.ID, "BUNDLE_EVENT_FAILED", err)), true
		}
		return immediate(protocol.OK(request.ID, snapshot)), true
	case "bundles.list":
		if result, denied := require("nelvi.bundles.read"); denied {
			return result, true
		}
		items, err := s.installer.List()
		if err != nil {
			return immediate(applicationError(request.ID, "BUNDLE_LIST_FAILED", err)), true
		}
		if !technicalAdmin(user) {
			allowed := map[string]bool{}
			assignments, readErr := s.store.ListOrganizationBundles(rc.Context, user.OrganizationID)
			if readErr != nil {
				return immediate(stateFailure(request.ID, readErr)), true
			}
			for _, assignment := range assignments {
				allowed[assignment.InstallationID] = true
			}
			filtered := items[:0]
			for _, item := range items {
				if allowed[item.ID] {
					filtered = append(filtered, item)
				}
			}
			items = filtered
		}
		return immediate(protocol.OK(request.ID, map[string]any{"installations": items, "upload": "file-service"})), true
	case "bundles.prepare":
		if result, denied := require("nelvi.bundles.manage"); denied {
			return result, true
		}
		var input struct {
			FileID string `json:"fileId"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		item, ok, storageReadErr1 := s.store.FileByID(rc.Context, strings.TrimSpace(input.FileID))
		if storageReadErr1 != nil {
			return immediate(stateFailure(request.ID, storageReadErr1)), true
		}

		if !ok || item.Kind != store.FileKindFile {
			return immediate(notFound(request.ID, "FILE_NOT_FOUND", "Bundle-Datei wurde nicht gefunden.")), true
		}
		var fileCondition1 bool
		var fileReadErr1 error
		fileCondition1, fileReadErr1 = s.canReadFile(rc.Context, request, user, item)
		if fileReadErr1 != nil {
			return immediate(stateFailure(request.ID, fileReadErr1)), true
		}
		fileCondition1 = !fileCondition1
		if fileCondition1 {
			return immediate(permissionDenied(request.ID, "nelvi.files.use")), true
		}
		var review bundle.Review
		err := s.store.WithFileBlobAuthority(rc.Context, func() error {
			blob, err := s.fileBlobs.Open(item.BlobKey)
			if err != nil {
				return err
			}
			defer blob.Close()
			review, err = s.installer.PrepareFile(item.Name, blob, item.Size, item.SHA256)
			return err
		})
		if err != nil {
			if response, ok := persistenceResponse(request.ID, err); ok {
				return immediate(response), true
			}
			return immediate(failureResponse(request.ID, protocol.Error{Code: "BUNDLE_VALIDATION_FAILED", Message: err.Error(), Category: "validation", Retryable: false}, err)), true
		}
		suggested := review.Manifest.ID
		if review.Existing != nil {
			suggested = review.Existing.ID
		}
		candidate, err := s.installer.CandidateManifests(suggested, review.StageID)
		var transition registry.SchemaTransitionReport
		if err == nil {
			transition, err = s.validateBundleCandidate(rc.Context, candidate)
		}
		if err != nil {
			if response, ok := persistenceResponse(request.ID, err); ok {
				return immediate(response), true
			}
			return immediate(failureResponse(request.ID, protocol.Error{Code: "BUNDLE_DRY_RUN_FAILED", Message: err.Error(), Category: "conflict", Retryable: false, Details: map[string]any{"stageId": review.StageID, "review": review}}, err)), true
		}
		review.SchemaTransition = &transition
		return immediate(protocol.OK(request.ID, map[string]any{"review": review, "suggestedInstallationId": suggested, "dryRun": "passed"})), true
	case "bundles.install":
		if result, denied := require("nelvi.bundles.manage"); denied {
			return result, true
		}
		var input struct {
			StageID        string `json:"stageId"`
			InstallationID string `json:"installationId"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		candidate, err := s.installer.CandidateManifests(input.InstallationID, input.StageID)
		if err == nil {
			_, err = s.validateBundleCandidate(rc.Context, candidate)
		}
		if err != nil {
			if response, ok := persistenceResponse(request.ID, err); ok {
				return immediate(response), true
			}
			return immediate(failureResponse(request.ID, protocol.Error{Code: "BUNDLE_DRY_RUN_FAILED", Message: err.Error(), Category: "conflict", Retryable: false}, err)), true
		}
		if !technicalAdmin(user) {
			assignments, readErr := s.store.ListAllOrganizationBundles(rc.Context)
			if readErr != nil {
				return immediate(stateFailure(request.ID, readErr)), true
			}
			for _, assignment := range assignments {
				if assignment.InstallationID == input.InstallationID && assignment.OrganizationID != user.OrganizationID {
					return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "BUNDLE_SHARED_UPDATE_REQUIRES_PLATFORM_ADMIN", Message: "Diese Bundle-Installation wird bereits von einer anderen Organisation verwendet und kann nur durch einen Plattformadministrator aktualisiert werden.", Category: "conflict", Retryable: false})), true
				}
			}
		}
		var inst bundle.Installation
		err = s.store.WithFileBlobAuthority(rc.Context, func() error {
			var installErr error
			inst, installErr = s.installer.Install(rc.Context, input.StageID, input.InstallationID)
			return installErr
		})
		if err != nil {
			return immediate(bundleMutationError(request.ID, "BUNDLE_INSTALL_FAILED", inst, err)), true
		}
		if user.OrganizationID != "" {
			if _, assignErr := s.store.AssignOrganizationBundle(rc.Context, user.OrganizationID, inst.ID, inst.BundleID, true); assignErr != nil {
				return immediate(bundleMutationError(request.ID, "ORGANIZATION_BUNDLE_ASSIGN_FAILED", inst, assignErr)), true
			}
		}
		snapshot, err := s.reloadRegistryForPublication(rc.Context)
		if err != nil {
			return immediate(bundleMutationError(request.ID, "BUNDLE_ACTIVATION_FAILED", inst, err)), true
		}
		s.auditBundle(rc.Context, user, "bundle.install", inst)
		if err := s.publishBundleEvent(rc.Context, "nelvi.bundle.installed", map[string]any{"installation": inst, "registryGeneration": snapshot.Generation}); err != nil {
			return immediate(bundleMutationError(request.ID, "BUNDLE_EVENT_FAILED", inst, err)), true
		}
		if err := s.publishRegistryReload(rc.Context, snapshot); err != nil {
			return immediate(bundleMutationError(request.ID, "BUNDLE_EVENT_FAILED", inst, err)), true
		}
		return immediate(protocol.OK(request.ID, map[string]any{"installation": inst, "registry": snapshot})), true
	case "bundles.enable", "bundles.disable":
		if result, denied := require("nelvi.bundles.manage"); denied {
			return result, true
		}
		if !technicalAdmin(user) {
			return immediate(permissionDenied(request.ID, "nelvi.platform.manage")), true
		}
		var input struct {
			ID string `json:"id"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		enabled := request.Method == "bundles.enable"
		candidate, err := s.installer.CandidateSetEnabled(input.ID, enabled)
		if err == nil {
			_, err = s.validateBundleCandidate(rc.Context, candidate)
		}
		if err != nil {
			if response, ok := persistenceResponse(request.ID, err); ok {
				return immediate(response), true
			}
			return immediate(failureResponse(request.ID, protocol.Error{Code: "BUNDLE_STATE_CONFLICT", Message: err.Error(), Category: "conflict", Retryable: false}, err)), true
		}
		inst, err := s.installer.SetEnabled(rc.Context, input.ID, enabled)
		if err != nil {
			return immediate(bundleMutationError(request.ID, "BUNDLE_STATE_FAILED", inst, err)), true
		}
		snapshot, err := s.reloadRegistryForPublication(rc.Context)
		if err != nil {
			return immediate(bundleMutationError(request.ID, "BUNDLE_STATE_FAILED", inst, err)), true
		}
		s.auditBundle(rc.Context, user, request.Method, inst)
		if err := s.publishBundleEvent(rc.Context, "nelvi.bundle.state", map[string]any{"installation": inst}); err != nil {
			return immediate(bundleMutationError(request.ID, "BUNDLE_EVENT_FAILED", inst, err)), true
		}
		if err := s.publishRegistryReload(rc.Context, snapshot); err != nil {
			return immediate(bundleMutationError(request.ID, "BUNDLE_EVENT_FAILED", inst, err)), true
		}
		return immediate(protocol.OK(request.ID, map[string]any{"installation": inst, "registry": snapshot})), true
	case "bundles.rollback":
		if result, denied := require("nelvi.bundles.manage"); denied {
			return result, true
		}
		if !technicalAdmin(user) {
			return immediate(permissionDenied(request.ID, "nelvi.platform.manage")), true
		}
		var input struct {
			ID string `json:"id"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		candidate, err := s.installer.CandidateRollback(input.ID)
		if err == nil {
			_, err = s.validateBundleCandidate(rc.Context, candidate)
		}
		if err != nil {
			if response, ok := persistenceResponse(request.ID, err); ok {
				return immediate(response), true
			}
			return immediate(failureResponse(request.ID, protocol.Error{Code: "BUNDLE_ROLLBACK_CONFLICT", Message: err.Error(), Category: "conflict", Retryable: false}, err)), true
		}
		inst, err := s.installer.Rollback(rc.Context, input.ID)
		if err != nil {
			return immediate(bundleMutationError(request.ID, "BUNDLE_ROLLBACK_FAILED", inst, err)), true
		}
		snapshot, err := s.reloadRegistryForPublication(rc.Context)
		if err != nil {
			return immediate(bundleMutationError(request.ID, "BUNDLE_ROLLBACK_FAILED", inst, err)), true
		}
		s.auditBundle(rc.Context, user, "bundle.rollback", inst)
		if err := s.publishBundleEvent(rc.Context, "nelvi.bundle.rolledback", map[string]any{"installation": inst}); err != nil {
			return immediate(bundleMutationError(request.ID, "BUNDLE_EVENT_FAILED", inst, err)), true
		}
		if err := s.publishRegistryReload(rc.Context, snapshot); err != nil {
			return immediate(bundleMutationError(request.ID, "BUNDLE_EVENT_FAILED", inst, err)), true
		}
		return immediate(protocol.OK(request.ID, map[string]any{"installation": inst, "registry": snapshot})), true
	case "bundles.uninstall":
		if result, denied := require("nelvi.bundles.manage"); denied {
			return result, true
		}
		if !technicalAdmin(user) {
			return immediate(permissionDenied(request.ID, "nelvi.platform.manage")), true
		}
		var input struct {
			ID          string `json:"id"`
			DeleteFiles bool   `json:"deleteFiles"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		secrets, readErr := s.store.ListSecrets(rc.Context)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		for _, secret := range secrets {
			if secret.Scope == store.SecretScopeBundle && secret.ScopeID == strings.TrimSpace(input.ID) {
				return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "BUNDLE_UNINSTALL_CONFLICT", Message: "Bundle kann nicht entfernt werden, solange Bundle-Scopes Secrets enthalten. Secret zuerst löschen oder bewusst in einen anderen Scope neu anlegen.", Category: "conflict", Retryable: false, Details: map[string]any{"secretReference": secret.Reference}})), true
			}
		}
		candidate, err := s.installer.CandidateUninstall(input.ID)
		if err == nil {
			_, err = s.validateBundleCandidate(rc.Context, candidate)
		}
		if err != nil {
			if response, ok := persistenceResponse(request.ID, err); ok {
				return immediate(response), true
			}
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "BUNDLE_UNINSTALL_CONFLICT", Message: "Bundle kann nicht entfernt werden, solange Daten, Gruppenrechte oder andere Registry-Abhängigkeiten davon abhängen: " + err.Error(), Category: "conflict", Retryable: false})), true
		}
		var inst bundle.Installation
		err = s.store.WithFileBlobAuthority(rc.Context, func() error {
			var uninstallErr error
			inst, uninstallErr = s.installer.Uninstall(rc.Context, input.ID, input.DeleteFiles)
			return uninstallErr
		})
		if err != nil {
			return immediate(bundleMutationError(request.ID, "BUNDLE_UNINSTALL_FAILED", inst, err)), true
		}
		snapshot, err := s.reloadRegistryForPublication(rc.Context)
		if err != nil {
			return immediate(bundleMutationError(request.ID, "BUNDLE_UNINSTALL_FAILED", inst, err)), true
		}
		s.auditBundle(rc.Context, user, "bundle.uninstall", map[string]any{"installation": inst, "deleteFiles": input.DeleteFiles})
		if err := s.publishBundleEvent(rc.Context, "nelvi.bundle.uninstalled", map[string]any{"installation": inst}); err != nil {
			return immediate(bundleMutationError(request.ID, "BUNDLE_EVENT_FAILED", inst, err)), true
		}
		if err := s.publishRegistryReload(rc.Context, snapshot); err != nil {
			return immediate(bundleMutationError(request.ID, "BUNDLE_EVENT_FAILED", inst, err)), true
		}
		return immediate(protocol.OK(request.ID, map[string]any{"installation": inst, "registry": snapshot})), true
	case "permissions.effective":
		authority, err := s.actorAuthority(rc.Context, user)
		if err != nil {
			return immediate(stateFailure(request.ID, err)), true
		}
		if !authority.Found {
			return immediate(permissionDenied(request.ID, "authenticated identity")), true
		}
		user = authority.User
		permissions := authz.EffectiveSnapshot(authority)
		return immediate(protocol.OK(request.ID, map[string]any{"permissions": permissions, "groups": user.GroupIDs, "admin": user.Role == "admin"})), true
	case "permissions.catalog":
		if result, denied := require("nelvi.registry.read"); denied {
			return result, true
		}
		snapshot := s.registrySnapshotForAuthority(decisionAuthority)
		return immediate(protocol.OK(request.ID, snapshot.Permissions)), true
	case "groups.list":
		if result, denied := require("nelvi.groups.manage"); denied {
			return result, true
		}
		var input listQuery
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		groups, identityErr := s.store.ListGroups(rc.Context)
		if identityErr != nil {
			return immediate(stateFailure(request.ID, identityErr)), true
		}
		platformGroups := groups[:0]
		for _, g := range groups {
			if g.OrganizationID == "" || g.OrganizationID == store.DefaultOrganizationID {
				platformGroups = append(platformGroups, g)
			}
		}
		groups = platformGroups
		if strings.TrimSpace(input.Query) != "" {
			filtered := groups[:0]
			for _, item := range groups {
				if matchesListQuery(input.Query, item.ID, item.Name, item.Description) {
					filtered = append(filtered, item)
				}
			}
			groups = filtered
		}
		page, err := paginate(groups, input.Limit, input.Cursor)
		if err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		return immediate(protocol.OK(request.ID, page)), true
	case "groups.create":
		if result, denied := require("nelvi.groups.manage"); denied {
			return result, true
		}
		var input struct {
			Name           string   `json:"name"`
			Description    string   `json:"description"`
			Permissions    []string `json:"permissions"`
			MemberGroupIDs []string `json:"memberGroupIds"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		if len(input.MemberGroupIDs) > 0 && !platformRootAdmin(user) {
			return immediate(privilegeDenied(request.ID)), true
		}
		valid, unknown := s.authz.ValidateAssignments(input.Permissions, reg)
		if !technicalAdmin(user) && s.permissionsPrivileged(reg, valid) {
			return immediate(privilegeDenied(request.ID)), true
		}
		if len(unknown) > 0 {
			return immediate(unknownPermissions(request.ID, unknown)), true
		}
		group, err := s.store.CreateGroup(rc.Context, input.Name, input.Description, valid, input.MemberGroupIDs)
		if err != nil {
			return immediate(applicationError(request.ID, "GROUP_CREATE_FAILED", err)), true
		}
		s.revokeSystemSurfaces(func(systemSurfaceSession) bool { return true })
		s.wakeRuntimeScopes()
		s.broadcast("nelvi.identity.updated", map[string]any{"kind": "group", "id": group.ID})
		return immediate(protocol.OK(request.ID, group)), true
	case "groups.update":
		if result, denied := require("nelvi.groups.manage"); denied {
			return result, true
		}
		var input struct {
			ID             string   `json:"id"`
			Name           string   `json:"name"`
			Description    string   `json:"description"`
			Permissions    []string `json:"permissions"`
			MemberGroupIDs []string `json:"memberGroupIds"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		valid, unknown := s.authz.ValidateAssignments(input.Permissions, reg)
		existing, found := groupByIDIn(decisionAuthority.Groups, input.ID)
		if !found {
			return immediate(notFound(request.ID, "GROUP_NOT_FOUND", "Rechtegruppe wurde nicht gefunden.")), true
		}
		if input.MemberGroupIDs != nil && !sameGroupMembers(existing.MemberGroupIDs, input.MemberGroupIDs) && !platformRootAdmin(user) {
			return immediate(privilegeDenied(request.ID)), true
		}
		if !technicalAdmin(user) && (s.groupIDsPrivilegedIn(reg, decisionAuthority.Groups, []string{existing.ID}) || s.permissionsPrivileged(reg, valid)) {
			return immediate(privilegeDenied(request.ID)), true
		}
		if input.ID == "nelvi-administrators" {
			valid = []string{"*"}
			unknown = nil
		}
		if len(unknown) > 0 {
			return immediate(unknownPermissions(request.ID, unknown)), true
		}
		group, err := s.store.UpdateGroup(rc.Context, input.ID, input.Name, input.Description, valid, input.MemberGroupIDs)
		if err != nil {
			return immediate(applicationError(request.ID, "GROUP_UPDATE_FAILED", err)), true
		}
		s.revokeSystemSurfaces(func(systemSurfaceSession) bool { return true })
		s.wakeRuntimeScopes()
		s.broadcast("nelvi.identity.updated", map[string]any{"kind": "group", "id": group.ID})
		return immediate(protocol.OK(request.ID, group)), true
	case "groups.delete":
		if result, denied := require("nelvi.groups.manage"); denied {
			return result, true
		}
		var input struct {
			ID string `json:"id"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		if !technicalAdmin(user) {
			existing, found := groupByIDIn(decisionAuthority.Groups, input.ID)
			if !found {
				return immediate(notFound(request.ID, "GROUP_NOT_FOUND", "Rechtegruppe wurde nicht gefunden.")), true
			}
			if s.groupIDsPrivilegedIn(reg, decisionAuthority.Groups, []string{existing.ID}) {
				return immediate(privilegeDenied(request.ID)), true
			}
		}
		if err := s.store.DeleteGroup(rc.Context, input.ID); err != nil {
			return immediate(applicationError(request.ID, "GROUP_DELETE_FAILED", err)), true
		}
		s.revokeSystemSurfaces(func(systemSurfaceSession) bool { return true })
		s.wakeRuntimeScopes()
		s.broadcast("nelvi.identity.updated", map[string]any{"kind": "group", "id": input.ID})
		return immediate(protocol.OK(request.ID, map[string]any{"deleted": true, "id": input.ID})), true
	case "entities.get":
		var input struct {
			Type string `json:"type"`
			ID   string `json:"id"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		entity, ok := reg.Entity(input.Type)
		if !ok {
			return immediate(notFound(request.ID, "ENTITY_TYPE_NOT_FOUND", "Entity-Typ wurde nicht registriert")), true
		}
		visible := false
		if rc.visitorScope != nil && user.Kind == store.PrincipalComposeVisitor {
			var err error
			visible, err = s.registrySourceVisible(rc.Context, user, entity.Source)
			if err != nil {
				return immediate(stateFailure(request.ID, err)), true
			}
		} else {
			authority, err := s.actorAuthority(rc.Context, user)
			if err != nil {
				return immediate(stateFailure(request.ID, err)), true
			}
			decisionAuthority = authority
			visible = registrySourceVisibleIn(authority, entity.Source)
		}
		if !visible {
			return immediate(notFound(request.ID, "ENTITY_TYPE_NOT_FOUND", "Entity-Typ wurde nicht registriert")), true
		}
		if rc.visitorScope != nil && user.Kind == store.PrincipalComposeVisitor {
			if result, denied := require(entity.Definition.Permissions.Read); denied {
				return result, true
			}
		} else {
			user = decisionAuthority.User
			if !authz.DecideSnapshot(decisionAuthority, entity.Definition.Permissions.Read).Allowed {
				return immediate(permissionDenied(request.ID, entity.Definition.Permissions.Read)), true
			}
		}
		record, ok, readErr := s.store.EntityForOrganization(rc, user.OrganizationID, input.Type, input.ID)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr)), true
		}
		if rc.visitorScope != nil && (!ok || record.VisitorOwnerID != rc.visitorScope.UserID || record.VisitorAppID != rc.visitorScope.AppID) {
			ok = false
		}
		if !ok {
			return immediate(notFound(request.ID, "ENTITY_NOT_FOUND", "Entity wurde nicht gefunden")), true
		}
		return immediate(protocol.OK(request.ID, record)), true
	case "entities.query":
		var input entityQuery
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		entity, ok := reg.Entity(input.Type)
		if !ok {
			return immediate(notFound(request.ID, "ENTITY_TYPE_NOT_FOUND", "Entity-Typ wurde nicht registriert")), true
		}
		visible := false
		if rc.visitorScope != nil && user.Kind == store.PrincipalComposeVisitor {
			var err error
			visible, err = s.registrySourceVisible(rc.Context, user, entity.Source)
			if err != nil {
				return immediate(stateFailure(request.ID, err)), true
			}
		} else {
			authority, err := s.actorAuthority(rc.Context, user)
			if err != nil {
				return immediate(stateFailure(request.ID, err)), true
			}
			decisionAuthority = authority
			visible = registrySourceVisibleIn(authority, entity.Source)
		}
		if !visible {
			return immediate(notFound(request.ID, "ENTITY_TYPE_NOT_FOUND", "Entity-Typ wurde nicht registriert")), true
		}
		if rc.visitorScope != nil && user.Kind == store.PrincipalComposeVisitor {
			if result, denied := require(entity.Definition.Permissions.Read); denied {
				return result, true
			}
		} else {
			user = decisionAuthority.User
			if !authz.DecideSnapshot(decisionAuthority, entity.Definition.Permissions.Read).Allowed {
				return immediate(permissionDenied(request.ID, entity.Definition.Permissions.Read)), true
			}
		}
		page, err := s.queryEntitiesScoped(rc, user, entity.Definition, input, rc.visitorScope)
		if response, ok := persistenceResponse(request.ID, err); ok {
			return immediate(response), true
		}
		if err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		return immediate(protocol.OK(request.ID, page)), true
	case "entities.create":
		var input struct {
			Type string         `json:"type"`
			Data map[string]any `json:"data"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		meta, metaError := s.mutationMeta(request, user)
		if rc.visitorScope != nil {
			meta.VisitorOwnerID = rc.visitorScope.UserID
			meta.VisitorAppID = rc.visitorScope.AppID
			// Prevent replay of a Workspace mutation under a visitor identity.
			meta.Scope = "visitor:" + user.OrganizationID + ":" + rc.visitorScope.AppID + ":" + rc.visitorScope.UserID
		}
		if metaError != nil {
			return immediate(*metaError), true
		}
		record, _, response := s.createEntity(rc.Context, request.ID, user, input.Type, input.Data, meta)
		if response != nil {
			return immediate(*response), true
		}
		s.flushOutbox()
		return immediate(protocol.OK(request.ID, record)), true
	case "entities.update":
		var input struct {
			Type             string         `json:"type"`
			ID               string         `json:"id"`
			Data             map[string]any `json:"data"`
			ExpectedRevision uint64         `json:"expectedRevision"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		if input.ExpectedRevision == 0 {
			return immediate(invalidParams(request.ID, fmt.Errorf("expectedRevision ist für Updates erforderlich"))), true
		}
		meta, metaError := s.mutationMeta(request, user)
		if rc.visitorScope != nil {
			meta.VisitorOwnerID = rc.visitorScope.UserID
			meta.VisitorAppID = rc.visitorScope.AppID
			// Prevent replay of a Workspace mutation under a visitor identity.
			meta.Scope = "visitor:" + user.OrganizationID + ":" + rc.visitorScope.AppID + ":" + rc.visitorScope.UserID
		}
		if metaError != nil {
			return immediate(*metaError), true
		}
		record, _, response := s.updateEntity(rc.Context, request.ID, user, input.Type, input.ID, input.Data, input.ExpectedRevision, meta)
		if response != nil {
			return immediate(*response), true
		}
		s.flushOutbox()
		return immediate(protocol.OK(request.ID, record)), true
	case "entities.delete":
		var input struct {
			Type             string `json:"type"`
			ID               string `json:"id"`
			ExpectedRevision uint64 `json:"expectedRevision"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		if input.ExpectedRevision == 0 {
			return immediate(invalidParams(request.ID, fmt.Errorf("expectedRevision ist für Löschungen erforderlich"))), true
		}
		meta, metaError := s.mutationMeta(request, user)
		if rc.visitorScope != nil {
			meta.VisitorOwnerID = rc.visitorScope.UserID
			meta.VisitorAppID = rc.visitorScope.AppID
			// Prevent replay of a Workspace mutation under a visitor identity.
			meta.Scope = "visitor:" + user.OrganizationID + ":" + rc.visitorScope.AppID + ":" + rc.visitorScope.UserID
		}
		if metaError != nil {
			return immediate(*metaError), true
		}
		result, _, response := s.deleteEntity(rc.Context, request.ID, user, input.Type, input.ID, input.ExpectedRevision, meta)
		if response != nil {
			return immediate(*response), true
		}
		s.flushOutbox()
		return immediate(protocol.OK(request.ID, result)), true
	case "commands.execute":
		var input struct {
			Command string         `json:"command"`
			Input   map[string]any `json:"input"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err)), true
		}
		meta, metaError := s.mutationMeta(request, user)
		if metaError != nil {
			return immediate(*metaError), true
		}
		return immediate(s.executeRegisteredCommand(rc, user, input.Command, input.Input, meta)), true
	}
	return dispatchResult{}, false
}

type entityQuery struct {
	Type      string         `json:"type"`
	Query     string         `json:"query"`
	Filter    map[string]any `json:"filter"`
	Sort      string         `json:"sort"`
	Direction string         `json:"direction"`
	Offset    int            `json:"offset"`
	Limit     int            `json:"limit"`
}

type entityPage struct {
	Items  []store.EntityRecord `json:"items"`
	Total  int                  `json:"total"`
	Offset int                  `json:"offset"`
	Limit  int                  `json:"limit"`
}

func (s *Server) queryEntities(user store.PublicUser, def coremodel.EntityDefinition, input entityQuery) (entityPage, error) {
	return s.queryEntitiesScoped(context.Background(), user, def, input, nil)
}

func (s *Server) queryEntitiesScoped(ctx context.Context, user store.PublicUser, def coremodel.EntityDefinition, input entityQuery, owner *visitorEntityScope) (entityPage, error) {
	if input.Offset < 0 {
		return entityPage{}, fmt.Errorf("offset darf nicht negativ sein")
	}
	if input.Limit == 0 {
		input.Limit = 50
	}
	if input.Limit < 1 || input.Limit > 200 {
		return entityPage{}, fmt.Errorf("limit muss zwischen 1 und 200 liegen")
	}
	input.Direction = strings.ToLower(strings.TrimSpace(input.Direction))
	if input.Direction == "" {
		input.Direction = "asc"
	}
	if input.Direction != "asc" && input.Direction != "desc" {
		return entityPage{}, fmt.Errorf("direction muss asc oder desc sein")
	}
	fields := map[string]coremodel.FieldDefinition{}
	searchable := []string{}
	for _, field := range def.Fields {
		fields[field.ID] = field
		if field.Searchable {
			searchable = append(searchable, field.ID)
		}
	}
	if input.Sort != "" {
		field, ok := fields[input.Sort]
		if !ok || !field.Sortable {
			return entityPage{}, fmt.Errorf("Feld %s ist nicht sortierbar", input.Sort)
		}
	}
	for key, value := range input.Filter {
		field, ok := fields[key]
		if !ok {
			return entityPage{}, fmt.Errorf("unbekanntes Filterfeld %s", key)
		}
		if err := coremodel.ValidateFieldValue(field, value); err != nil {
			return entityPage{}, fmt.Errorf("ungültiger Filter %s: %w", key, err)
		}
	}
	query := strings.ToLower(strings.TrimSpace(input.Query))
	items := []store.EntityRecord{}
	records, err := s.store.ListEntitiesForOrganization(ctx, user.OrganizationID, def.ID)
	if err != nil {
		return entityPage{}, err
	}
	for _, record := range records {
		if owner != nil && (record.VisitorOwnerID != owner.UserID || record.VisitorAppID != owner.AppID) {
			continue
		}
		match := true
		for key, want := range input.Filter {
			if !reflect.DeepEqual(record.Data[key], want) {
				match = false
				break
			}
		}
		if !match {
			continue
		}
		if query != "" {
			found := false
			for _, key := range searchable {
				if strings.Contains(strings.ToLower(fmt.Sprint(record.Data[key])), query) {
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}
		items = append(items, record)
	}
	if input.Sort != "" {
		field := fields[input.Sort]
		sort.SliceStable(items, func(i, j int) bool {
			cmp := compareEntityValues(field, items[i].Data[input.Sort], items[j].Data[input.Sort])
			if input.Direction == "desc" {
				return cmp > 0
			}
			return cmp < 0
		})
	}
	total := len(items)
	if input.Offset >= total {
		return entityPage{Items: []store.EntityRecord{}, Total: total, Offset: input.Offset, Limit: input.Limit}, nil
	}
	end := input.Offset + input.Limit
	if end > total {
		end = total
	}
	return entityPage{Items: items[input.Offset:end], Total: total, Offset: input.Offset, Limit: input.Limit}, nil
}

func compareEntityValues(field coremodel.FieldDefinition, a, b any) int {
	if a == nil && b == nil {
		return 0
	}
	if a == nil {
		return -1
	}
	if b == nil {
		return 1
	}
	switch field.Type {
	case coremodel.TypeInteger, coremodel.TypeNumber:
		af, aok := numericValue(a)
		bf, bok := numericValue(b)
		if aok && bok {
			switch {
			case af < bf:
				return -1
			case af > bf:
				return 1
			default:
				return 0
			}
		}
	case coremodel.TypeBoolean:
		ab, aok := a.(bool)
		bb, bok := b.(bool)
		if aok && bok {
			if ab == bb {
				return 0
			}
			if !ab {
				return -1
			}
			return 1
		}
	}
	as := strings.ToLower(fmt.Sprint(a))
	bs := strings.ToLower(fmt.Sprint(b))
	switch {
	case as < bs:
		return -1
	case as > bs:
		return 1
	default:
		return 0
	}
}

func numericValue(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, true
	case float32:
		return float64(v), true
	case int:
		return float64(v), true
	case int8:
		return float64(v), true
	case int16:
		return float64(v), true
	case int32:
		return float64(v), true
	case int64:
		return float64(v), true
	case uint:
		return float64(v), true
	case uint8:
		return float64(v), true
	case uint16:
		return float64(v), true
	case uint32:
		return float64(v), true
	case uint64:
		return float64(v), true
	default:
		return 0, false
	}
}

func (s *Server) createEntity(ctx context.Context, requestID string, user store.PublicUser, entityType string, data map[string]any, meta store.MutationMeta) (store.EntityRecord, bool, *protocol.Response) {
	reg := s.currentRegistry()
	entity, ok := reg.Entity(entityType)
	authority, authorityErr := s.actorAuthority(ctx, user)
	if authorityErr != nil {
		response := stateFailure(requestID, authorityErr)
		return store.EntityRecord{}, false, &response
	}
	visible := ok && registrySourceVisibleIn(authority, entity.Source)
	if ok && user.Kind == store.PrincipalComposeVisitor && meta.VisitorOwnerID != "" {
		var err error
		visible, err = s.registrySourceVisible(ctx, user, entity.Source)
		if err != nil {
			response := stateFailure(requestID, err)
			return store.EntityRecord{}, false, &response
		}
	}
	if !visible {
		response := notFound(requestID, "ENTITY_TYPE_NOT_FOUND", "Entity-Typ wurde nicht registriert")
		return store.EntityRecord{}, false, &response
	}
	permission := entity.Definition.Permissions.Create
	if permission == "" {
		response := protocol.FailWith(requestID, protocol.Error{Code: "ENTITY_CREATE_DISABLED", Message: "Dieser Entity-Typ erlaubt keine Erstellung über Nelvi Core.", Category: "permission", Retryable: false})
		return store.EntityRecord{}, false, &response
	}
	var orgCondition6 bool
	var orgReadErr6 error
	orgCondition6 = !authz.DecideSnapshot(authority, permission).Allowed
	if orgCondition6 {
		orgCondition6 = user.Kind == store.PrincipalComposeVisitor && meta.VisitorOwnerID != ""
		if orgCondition6 {
			orgCondition6, orgReadErr6 = s.composeVisitorEntityPermission(ctx, user, meta.VisitorAppID, permission)
			if orgReadErr6 != nil {
				response := stateFailure(requestID, orgReadErr6)
				return store.EntityRecord{}, false, &response
			}
		}
		orgCondition6 = !orgCondition6
	}
	if orgCondition6 {
		response := permissionDenied(requestID, permission)
		return store.EntityRecord{}, false, &response
	}
	if err := validateWritableEntity(entity.Definition, data); err != nil {
		response := schemaValidationResponse(requestID, err)
		return store.EntityRecord{}, false, &response
	}
	record, replayed, err := s.store.CreateEntityTransactional(ctx, entityType, data, meta)
	if err != nil {
		response := reliabilityStoreError(requestID, "ENTITY_CREATE_FAILED", err)
		return store.EntityRecord{}, false, &response
	}
	return record, replayed, nil
}
func (s *Server) updateEntity(ctx context.Context, requestID string, user store.PublicUser, entityType, id string, data map[string]any, revision uint64, meta store.MutationMeta) (store.EntityRecord, bool, *protocol.Response) {
	reg := s.currentRegistry()
	entity, ok := reg.Entity(entityType)
	authority, authorityErr := s.actorAuthority(ctx, user)
	if authorityErr != nil {
		response := stateFailure(requestID, authorityErr)
		return store.EntityRecord{}, false, &response
	}
	visible := ok && registrySourceVisibleIn(authority, entity.Source)
	if ok && user.Kind == store.PrincipalComposeVisitor && meta.VisitorOwnerID != "" {
		var err error
		visible, err = s.registrySourceVisible(ctx, user, entity.Source)
		if err != nil {
			response := stateFailure(requestID, err)
			return store.EntityRecord{}, false, &response
		}
	}
	if !visible {
		response := notFound(requestID, "ENTITY_TYPE_NOT_FOUND", "Entity-Typ wurde nicht registriert")
		return store.EntityRecord{}, false, &response
	}
	permission := entity.Definition.Permissions.Update
	if permission == "" {
		response := protocol.FailWith(requestID, protocol.Error{Code: "ENTITY_UPDATE_DISABLED", Message: "Dieser Entity-Typ erlaubt keine Aktualisierung über Nelvi Core.", Category: "permission", Retryable: false})
		return store.EntityRecord{}, false, &response
	}
	var orgCondition8 bool
	var orgReadErr8 error
	orgCondition8 = !authz.DecideSnapshot(authority, permission).Allowed
	if orgCondition8 {
		orgCondition8 = user.Kind == store.PrincipalComposeVisitor && meta.VisitorOwnerID != ""
		if orgCondition8 {
			orgCondition8, orgReadErr8 = s.composeVisitorEntityPermission(ctx, user, meta.VisitorAppID, permission)
			if orgReadErr8 != nil {
				response := stateFailure(requestID, orgReadErr8)
				return store.EntityRecord{}, false, &response
			}
		}
		orgCondition8 = !orgCondition8
	}
	if orgCondition8 {
		response := permissionDenied(requestID, permission)
		return store.EntityRecord{}, false, &response
	}
	if err := validateWritableEntity(entity.Definition, data); err != nil {
		response := schemaValidationResponse(requestID, err)
		return store.EntityRecord{}, false, &response
	}
	record, replayed, err := s.store.UpdateEntityTransactional(ctx, entityType, id, data, revision, meta)
	if errors.Is(err, store.ErrRevisionConflict) {
		response := protocol.FailWith(requestID, protocol.Error{Code: "REVISION_CONFLICT", Message: "Entity wurde zwischenzeitlich geändert.", Category: "conflict", Retryable: true})
		return store.EntityRecord{}, false, &response
	}
	if errors.Is(err, store.ErrIdempotencyConflict) {
		response := idempotencyConflictResponse(requestID)
		return store.EntityRecord{}, false, &response
	}
	if err != nil {
		response := reliabilityStoreError(requestID, "ENTITY_NOT_FOUND", err)
		return store.EntityRecord{}, false, &response
	}
	return record, replayed, nil
}
func (s *Server) deleteEntity(ctx context.Context, requestID string, user store.PublicUser, entityType, id string, revision uint64, meta store.MutationMeta) (map[string]any, bool, *protocol.Response) {
	reg := s.currentRegistry()
	entity, ok := reg.Entity(entityType)
	authority, authorityErr := s.actorAuthority(ctx, user)
	if authorityErr != nil {
		response := stateFailure(requestID, authorityErr)
		return nil, false, &response
	}
	visible := ok && registrySourceVisibleIn(authority, entity.Source)
	if ok && user.Kind == store.PrincipalComposeVisitor && meta.VisitorOwnerID != "" {
		var err error
		visible, err = s.registrySourceVisible(ctx, user, entity.Source)
		if err != nil {
			response := stateFailure(requestID, err)
			return nil, false, &response
		}
	}
	if !visible {
		response := notFound(requestID, "ENTITY_TYPE_NOT_FOUND", "Entity-Typ wurde nicht registriert")
		return nil, false, &response
	}
	permission := entity.Definition.Permissions.Delete
	if permission == "" {
		response := protocol.FailWith(requestID, protocol.Error{Code: "ENTITY_DELETE_DISABLED", Message: "Dieser Entity-Typ erlaubt keine Löschung über Nelvi Core.", Category: "permission", Retryable: false})
		return nil, false, &response
	}
	var orgCondition10 bool
	var orgReadErr10 error
	orgCondition10 = !authz.DecideSnapshot(authority, permission).Allowed
	if orgCondition10 {
		orgCondition10 = user.Kind == store.PrincipalComposeVisitor && meta.VisitorOwnerID != ""
		if orgCondition10 {
			orgCondition10, orgReadErr10 = s.composeVisitorEntityPermission(ctx, user, meta.VisitorAppID, permission)
			if orgReadErr10 != nil {
				response := stateFailure(requestID, orgReadErr10)
				return nil, false, &response
			}
		}
		orgCondition10 = !orgCondition10
	}
	if orgCondition10 {
		response := permissionDenied(requestID, permission)
		return nil, false, &response
	}
	result, replayed, err := s.store.DeleteEntityTransactional(ctx, entityType, id, revision, meta)
	if errors.Is(err, store.ErrRevisionConflict) {
		response := protocol.FailWith(requestID, protocol.Error{Code: "REVISION_CONFLICT", Message: "Entity wurde zwischenzeitlich geändert.", Category: "conflict", Retryable: true})
		return nil, false, &response
	}
	if errors.Is(err, store.ErrIdempotencyConflict) {
		response := idempotencyConflictResponse(requestID)
		return nil, false, &response
	}
	if err != nil {
		response := reliabilityStoreError(requestID, "ENTITY_NOT_FOUND", err)
		return nil, false, &response
	}
	return result, replayed, nil
}

func sensitiveFieldIDs(def coremodel.EntityDefinition) []string {
	result := []string{}
	for _, field := range def.Fields {
		if field.Sensitive {
			result = append(result, field.ID)
		}
	}
	return result
}

func validateWritableEntity(def coremodel.EntityDefinition, data map[string]any) error {
	for _, field := range def.Fields {
		if field.ReadOnly {
			if _, exists := data[field.ID]; exists {
				return &coremodel.ValidationError{Issues: []coremodel.ValidationIssue{{Path: field.ID, Code: "READ_ONLY", Message: fmt.Sprintf("%s ist schreibgeschützt", field.Label)}}}
			}
		}
	}
	return coremodel.ValidateObject(coremodel.ObjectSchema{Fields: def.Fields}, data)
}

func (s *Server) executeRegisteredCommand(rc *requestContext, user store.PublicUser, commandID string, input map[string]any, meta store.MutationMeta) protocol.Response {
	requestID := rc.request.ID
	registered, ok := s.currentRegistry().Command(commandID)
	permissionAuthority1, permissionAuthorityErr1 := s.actorAuthority(rc.Context, user)
	if permissionAuthorityErr1 != nil {
		return stateFailure(requestID, permissionAuthorityErr1)
	}
	if !ok || !registrySourceVisibleIn(permissionAuthority1, registered.Source) {
		return notFound(requestID, "COMMAND_NOT_FOUND", "Command wurde nicht registriert")
	}
	command := registered.Definition
	if meta.Key != "" && !command.Idempotent {
		return protocol.FailWith(requestID, protocol.Error{Code: "IDEMPOTENCY_NOT_SUPPORTED", Message: "Dieser Command ist nicht als idempotent registriert.", Category: "validation", Retryable: false})
	}
	user = permissionAuthority1.User
	if !authz.DecideSnapshot(permissionAuthority1, command.Permission).Allowed {
		return permissionDenied(requestID, command.Permission)
	}
	if input == nil {
		input = map[string]any{}
	}
	if err := coremodel.ValidateObject(command.Input, input); err != nil {
		return schemaValidationResponse(requestID, err)
	}
	if command.Execution == coremodel.CommandWorker {
		return s.enqueueWorkerCommand(rc, user, command, input, meta)
	}
	return s.executeCommandImplementation(rc, user, command, input, meta)
}

func (s *Server) executeWorkerCommandNow(rc *requestContext, user store.PublicUser, commandID string, input map[string]any, meta store.MutationMeta) protocol.Response {
	requestID := rc.request.ID
	registered, ok := s.currentRegistry().Command(commandID)
	permissionAuthority2, permissionAuthorityErr2 := s.actorAuthority(rc.Context, user)
	if permissionAuthorityErr2 != nil {
		return stateFailure(requestID, permissionAuthorityErr2)
	}
	if !ok || !registrySourceVisibleIn(permissionAuthority2, registered.Source) {
		return notFound(requestID, "COMMAND_NOT_FOUND", "Worker-Command wurde nicht registriert")
	}
	command := registered.Definition
	if command.Execution != coremodel.CommandWorker {
		return protocol.FailWith(requestID, protocol.Error{Code: "WORKER_COMMAND_CHANGED", Message: "Command ist nicht mehr als Worker-Command registriert.", Category: "conflict", Retryable: false})
	}
	user = permissionAuthority2.User
	if !authz.DecideSnapshot(permissionAuthority2, command.Permission).Allowed {
		return permissionDenied(requestID, command.Permission)
	}
	if input == nil {
		input = map[string]any{}
	}
	if err := coremodel.ValidateObject(command.Input, input); err != nil {
		return schemaValidationResponse(requestID, err)
	}
	return s.executeCommandImplementation(rc, user, command, input, meta)
}

func (s *Server) executeCommandImplementation(rc *requestContext, user store.PublicUser, command coremodel.CommandDefinition, input map[string]any, meta store.MutationMeta) protocol.Response {
	requestID := rc.request.ID
	reg := s.currentRegistry()
	if command.Execution == coremodel.CommandAddon || (command.Execution == coremodel.CommandWorker && strings.TrimSpace(command.Addon) != "") {
		return s.executeAddonRegisteredCommand(rc, user, command.Addon, command, input, meta)
	}
	if command.Handler == nil {
		return protocol.FailWith(requestID, protocol.Error{Code: "COMMAND_HANDLER_UNAVAILABLE", Message: "Für diesen Command ist keine ausführbare Implementierung registriert.", Category: "application", Retryable: false})
	}

	// Validate registry contracts and permissions before entering the store lock.
	// Revision/existence checks still happen inside the transaction itself.
	entity, ok := reg.Entity(command.Handler.EntityType)
	authority, err := s.actorAuthority(rc.Context, user)
	if err != nil {
		return stateFailure(requestID, err)
	}
	if !ok || !registrySourceVisibleIn(authority, entity.Source) {
		return notFound(requestID, "ENTITY_TYPE_NOT_FOUND", "Entity-Typ wurde nicht registriert")
	}
	user = authority.User
	if !authz.DecideSnapshot(authority, command.Permission).Allowed {
		return permissionDenied(requestID, command.Permission)
	}
	switch command.Handler.Kind {
	case "entity.create":
		permission := entity.Definition.Permissions.Create
		if permission == "" {
			return protocol.FailWith(requestID, protocol.Error{Code: "ENTITY_CREATE_DISABLED", Message: "Dieser Entity-Typ erlaubt keine Erstellung über Nelvi Core.", Category: "permission", Retryable: false})
		}
		if !authz.DecideSnapshot(authority, permission).Allowed {
			return permissionDenied(requestID, permission)
		}
		if err := validateWritableEntity(entity.Definition, input); err != nil {
			return schemaValidationResponse(requestID, err)
		}
	case "entity.update":
		permission := entity.Definition.Permissions.Update
		if permission == "" {
			return protocol.FailWith(requestID, protocol.Error{Code: "ENTITY_UPDATE_DISABLED", Message: "Dieser Entity-Typ erlaubt keine Aktualisierung über Nelvi Core.", Category: "permission", Retryable: false})
		}
		if !authz.DecideSnapshot(authority, permission).Allowed {
			return permissionDenied(requestID, permission)
		}
		data, _ := input["data"].(map[string]any)
		if err := validateWritableEntity(entity.Definition, data); err != nil {
			return schemaValidationResponse(requestID, err)
		}
		if uint64(numberValue(input["expectedRevision"])) == 0 {
			return invalidParams(requestID, fmt.Errorf("expectedRevision ist für Updates erforderlich"))
		}
	case "entity.delete":
		permission := entity.Definition.Permissions.Delete
		if permission == "" {
			return protocol.FailWith(requestID, protocol.Error{Code: "ENTITY_DELETE_DISABLED", Message: "Dieser Entity-Typ erlaubt keine Löschung über Nelvi Core.", Category: "permission", Retryable: false})
		}
		if !authz.DecideSnapshot(authority, permission).Allowed {
			return permissionDenied(requestID, permission)
		}
		if uint64(numberValue(input["expectedRevision"])) == 0 {
			return invalidParams(requestID, fmt.Errorf("expectedRevision ist für Löschungen erforderlich"))
		}
	default:
		return protocol.FailWith(requestID, protocol.Error{Code: "COMMAND_HANDLER_INVALID", Message: "Registrierter Command-Handler ist ungültig.", Category: "internal", Retryable: false})
	}

	audit := store.CommandAuditContext{
		OrganizationID:  user.OrganizationID,
		UserID:          user.ID,
		Username:        user.Username,
		CommandID:       command.ID,
		RequestID:       requestID,
		TraceID:         rc.traceID,
		ClientKind:      rc.client.clientInfo.Kind,
		ClientName:      rc.client.clientName,
		Retention:       s.cfg.CommandAuditRetention,
		SensitiveFields: map[string][]string{entity.Definition.ID: sensitiveFieldIDs(entity.Definition)},
	}
	raw, _, err := s.store.RunCommandTransaction(rc.Context, meta, audit, func(tx store.CommandTx) (any, error) {
		var result any
		switch command.Handler.Kind {
		case "entity.create":
			record, txErr := tx.CreateEntity(command.Handler.EntityType, input)
			if txErr != nil {
				return nil, txErr
			}
			result = record
		case "entity.update":
			id, _ := input["id"].(string)
			data, _ := input["data"].(map[string]any)
			revision := uint64(numberValue(input["expectedRevision"]))
			record, txErr := tx.UpdateEntity(command.Handler.EntityType, id, data, revision)
			if txErr != nil {
				return nil, txErr
			}
			result = record
		case "entity.delete":
			id, _ := input["id"].(string)
			revision := uint64(numberValue(input["expectedRevision"]))
			deleted, txErr := tx.DeleteEntity(command.Handler.EntityType, id, revision)
			if txErr != nil {
				return nil, txErr
			}
			result = deleted
		}

		if len(command.Output.Fields) > 0 {
			if err := coremodel.ValidateObject(command.Output, toMap(result)); err != nil {
				return nil, &commandBoundaryError{response: protocol.FailWith(requestID, protocol.Error{Code: "COMMAND_OUTPUT_INVALID", Message: "Command-Ergebnis verletzt sein registriertes Output-Schema.", Category: "internal", Retryable: false, Details: validationDetails(err)})}
			}
		}
		for _, eventID := range command.Emits {
			event, found := reg.Event(eventID)
			if !found {
				return nil, &commandBoundaryError{response: protocol.FailWith(requestID, protocol.Error{Code: "COMMAND_EVENT_NOT_FOUND", Message: "Registrierter Command referenziert ein nicht verfügbares Event.", Category: "internal", Retryable: false, Details: map[string]any{"event": eventID}})}
			}
			payload := toMap(result)
			if err := coremodel.ValidateObject(event.Definition.Payload, payload); err != nil {
				return nil, &commandBoundaryError{response: protocol.FailWith(requestID, protocol.Error{Code: "EVENT_PAYLOAD_INVALID", Message: "Command-Ergebnis verletzt das Event-Schema.", Category: "internal", Retryable: false, Details: validationDetails(err)})}
			}
			if err := tx.Emit(eventID, result); err != nil {
				return nil, err
			}
		}
		return result, nil
	})
	if err != nil {
		var boundaryErr *commandBoundaryError
		if errors.As(err, &boundaryErr) {
			return boundaryErr.response
		}
		if errors.Is(err, store.ErrRevisionConflict) {
			return protocol.FailWith(requestID, protocol.Error{Code: "REVISION_CONFLICT", Message: "Entity wurde zwischenzeitlich geändert.", Category: "conflict", Retryable: true})
		}
		if errors.Is(err, store.ErrIdempotencyConflict) {
			return idempotencyConflictResponse(requestID)
		}
		if strings.Contains(err.Error(), "entity not found") {
			return notFound(requestID, "ENTITY_NOT_FOUND", "Entity wurde nicht gefunden")
		}
		return applicationError(requestID, "COMMAND_TRANSACTION_FAILED", err)
	}

	var result any
	if err := json.Unmarshal(raw, &result); err != nil {
		return protocol.FailWith(requestID, protocol.Error{Code: "COMMAND_RESULT_DECODE_FAILED", Message: "Gespeichertes Command-Ergebnis konnte nicht gelesen werden.", Category: "internal", Retryable: false})
	}
	s.flushOutbox()
	return protocol.OK(requestID, result)
}

type commandBoundaryError struct {
	response protocol.Response
}

func (e *commandBoundaryError) Error() string {
	if e == nil {
		return "command transaction failed"
	}
	return e.response.Error.Code
}

func entityEventData(record store.EntityRecord) map[string]any {
	return map[string]any{"entityType": record.Type, "entity": record}
}
func toMap(value any) map[string]any {
	raw, _ := json.Marshal(value)
	var result map[string]any
	_ = json.Unmarshal(raw, &result)
	if result == nil {
		result = map[string]any{}
	}
	return result
}
func numberValue(value any) float64 {
	switch current := value.(type) {
	case float64:
		return current
	case int:
		return float64(current)
	case int64:
		return float64(current)
	case uint64:
		return float64(current)
	default:
		return 0
	}
}

func registrySourceVisibleIn(authority store.AuthorizationSnapshot, source registry.Source) bool {
	return authority.Found && (technicalAdmin(authority.User) || source.Kind == "core" || (source.Kind == "bundle" && authority.AllowedBundles[source.ID]))
}

func (s *Server) registrySourceVisible(ctx context.Context, user store.PublicUser, source registry.Source) (bool, error) {
	// The dedicated visitor transport validates the scoped visitor separately.
	if user.Kind == store.PrincipalComposeVisitor {
		if source.Kind == "core" {
			return true, nil
		}
		if source.Kind != "bundle" {
			return false, nil
		}
		return s.store.OrganizationBundleAllowed(ctx, user.OrganizationID, source.ID)
	}
	authority, err := s.actorAuthority(ctx, user)
	return registrySourceVisibleIn(authority, source), err
}

func (s *Server) registrySnapshotFor(ctx context.Context, user store.PublicUser) (registry.Snapshot, error) {
	authority, err := s.actorAuthority(ctx, user)
	if err != nil {
		return registry.Snapshot{}, err
	}
	if !authority.Found {
		return registry.Snapshot{}, errors.New("registry identity is no longer authorized")
	}
	return s.registrySnapshotForAuthority(authority), nil
}

func (s *Server) registrySnapshotForAuthority(authority store.AuthorizationSnapshot) registry.Snapshot {
	snapshot := s.currentRegistry().Snapshot()
	if !authority.Found {
		return registry.Snapshot{}
	}
	if technicalAdmin(authority.User) {
		return snapshot
	}
	allowedBundle := func(id string) bool { return authority.AllowedBundles[id] }
	bundles := snapshot.Bundles[:0]
	for _, item := range snapshot.Bundles {
		if allowedBundle(item.ID) {
			bundles = append(bundles, item)
		}
	}
	snapshot.Bundles = bundles
	filterSource := func(source registry.Source) bool {
		return source.Kind == "core" || (source.Kind == "bundle" && allowedBundle(source.ID))
	}
	addons := snapshot.Addons[:0]
	for _, item := range snapshot.Addons {
		if filterSource(item.Source) {
			addons = append(addons, item)
		}
	}
	snapshot.Addons = addons
	entities := snapshot.Entities[:0]
	for _, item := range snapshot.Entities {
		if filterSource(item.Source) {
			entities = append(entities, item)
		}
	}
	snapshot.Entities = entities
	commands := snapshot.Commands[:0]
	for _, item := range snapshot.Commands {
		if filterSource(item.Source) {
			commands = append(commands, item)
		}
	}
	snapshot.Commands = commands
	events := snapshot.Events[:0]
	for _, item := range snapshot.Events {
		if filterSource(item.Source) {
			events = append(events, item)
		}
	}
	snapshot.Events = events
	permissions := snapshot.Permissions[:0]
	for _, item := range snapshot.Permissions {
		if filterSource(item.Source) {
			permissions = append(permissions, item)
		}
	}
	snapshot.Permissions = permissions
	capabilities := snapshot.Capabilities[:0]
	for _, item := range snapshot.Capabilities {
		if filterSource(item.Source) {
			capabilities = append(capabilities, item)
		}
	}
	snapshot.Capabilities = capabilities
	schemas := snapshot.Schemas[:0]
	for _, item := range snapshot.Schemas {
		if filterSource(item.Source) {
			schemas = append(schemas, item)
		}
	}
	snapshot.Schemas = schemas
	migrations := snapshot.SchemaMigrations[:0]
	for _, item := range snapshot.SchemaMigrations {
		if filterSource(item.Source) {
			migrations = append(migrations, item)
		}
	}
	snapshot.SchemaMigrations = migrations
	policies := snapshot.NetworkPolicies[:0]
	for _, item := range snapshot.NetworkPolicies {
		if filterSource(item.Source) {
			policies = append(policies, item)
		}
	}
	snapshot.NetworkPolicies = policies
	requirements := snapshot.Requirements[:0]
	for _, item := range snapshot.Requirements {
		if allowedBundle(item.BundleID) {
			requirements = append(requirements, item)
		}
	}
	snapshot.Requirements = requirements
	// Capability providers currently carry only a provider ID, not a registry Source.
	// Hide non-core provider metadata from tenant-scoped snapshots rather than risking
	// disclosure of another organization's bundle catalogue.
	snapshot.Providers = nil
	return snapshot
}

func permissionDenied(id, permission string) protocol.Response {
	return protocol.FailWith(id, protocol.Error{Code: "PERMISSION_DENIED", Message: "Erforderliche Nelvi-Berechtigung fehlt.", Category: "permission", Retryable: false, Details: map[string]any{"permission": permission}})
}
func unknownPermissions(id string, permissions []string) protocol.Response {
	return protocol.FailWith(id, protocol.Error{Code: "UNKNOWN_PERMISSION", Message: "Mindestens eine Berechtigung ist nicht registriert.", Category: "validation", Retryable: false, Details: map[string]any{"permissions": permissions}})
}
func notFound(id, code, message string) protocol.Response {
	return protocol.FailWith(id, protocol.Error{Code: code, Message: message, Category: "not_found", Retryable: false})
}
func stateUnavailable(id string) protocol.Response {
	return stateFailure(id, statebackend.ErrUnavailable)
}
func applicationError(id, code string, err error) protocol.Response {
	if response, ok := persistenceResponse(id, err); ok {
		return response
	}
	return failureResponse(id, protocol.Error{Code: code, Message: err.Error(), Category: "application", Retryable: false}, err)
}
func schemaValidationResponse(id string, err error) protocol.Response {
	return protocol.FailWith(id, protocol.Error{Code: "SCHEMA_VALIDATION_FAILED", Message: "Eingabe entspricht nicht dem registrierten Schema.", Category: "validation", Retryable: false, Details: validationDetails(err)})
}
func validationDetails(err error) any {
	var value *coremodel.ValidationError
	if errors.As(err, &value) {
		return map[string]any{"issues": value.Issues}
	}
	return map[string]any{"error": err.Error()}
}

func (s *Server) eventAllowed(c *client, event protocol.Event) (bool, error) {
	ctx := adminWorkspaceContext(context.Background(), c.adminWorkspace)
	user, authenticated, err := s.currentAuthenticatedUser(ctx, c)
	if err != nil {
		return false, err
	}
	if !authenticated {
		return false, nil
	}
	authority, err := s.actorAuthority(ctx, user)
	if err != nil || !authority.Found {
		return false, err
	}
	user = authority.User
	consumer := s.isConsumerWorkspace(ctx)
	if consumer {
		scope, err := s.workspaceAccessScope(ctx, user, c.workspaceHost)
		if errors.Is(err, workspace.ErrNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		ctx = context.WithValue(ctx, workspaceAccessScopeKey{}, scope)
	}
	can := func(permission string) (bool, error) { return authz.DecideSnapshot(authority, permission).Allowed, nil }
	if event.OrganizationID != "" && user.OrganizationID != event.OrganizationID {
		return false, nil
	}
	if event.Topic == "nelvi.workspace.policy.updated" {
		if event.OrganizationID == "" || user.OrganizationID != event.OrganizationID {
			return false, nil
		}
		if payload, ok := event.Data.(map[string]any); ok {
			if onlyUser, _ := payload["userId"].(string); onlyUser != "" && onlyUser != user.ID {
				return false, nil
			}
		}
		return true, nil
	}
	if strings.HasPrefix(event.Topic, "nelvi.file.") {
		return s.fileEventAllowed(ctx, user, event.Data)
	}
	if event.Topic == "nelvi.notification.created" {
		if data, ok := event.Data.(map[string]any); ok {
			if userID, _ := data["userId"].(string); strings.TrimSpace(userID) != "" && userID != user.ID {
				return false, nil
			}
		}
		return true, nil
	}
	if consumer && (event.Topic == "nelvi.runtime.provider.updated" || event.Topic == "nelvi.runtime.provider.removed") {
		// These administrative inventory events carry provider endpoints, internal
		// metadata and aggregate counts. Consumer callers use scoped provider reads.
		return false, nil
	}
	if event.Topic == "nelvi.runtime.session.updated" {
		if consumer && !authz.DecideSnapshot(authority, "nelvi.runtime.use").Allowed {
			return false, nil
		}
		if data, ok := event.Data.(map[string]any); ok && data["nativeChanged"] == true {
			ownerID, _ := data["ownerId"].(string)
			if event.OrganizationID != user.OrganizationID {
				return false, nil
			}
			if consumer {
				scope, _ := ctx.Value(workspaceAccessScopeKey{}).(string)
				return scope != "" && data["accessScope"] == scope && ownerID == user.ID, nil
			}
			if ownerID == user.ID {
				return true, nil
			}
			return can("nelvi.runtime.manage")
		}
		if consumer {
			// Local EventBus delivers a typed Session, Redis/Postgres a JSON object.
			// Decode both through the same contract; fail closed on invalid payloads.
			raw, err := json.Marshal(event.Data)
			if err != nil {
				return false, nil
			}
			var session runtimeprovider.Session
			if json.Unmarshal(raw, &session) != nil || session.ID == "" {
				return false, nil
			}
			return s.consumerRuntimeSessionAllowed(ctx, user, session), nil
		}
	}
	if event.Topic == "nelvi.job.updated" {
		if job, ok := jobEventFields(event.Data); ok {
			ownerID := job.OwnerID
			if consumer {
				scope, _ := ctx.Value(workspaceAccessScopeKey{}).(string)
				return scope != "" && job.AccessScope == scope && ownerID == user.ID && event.OrganizationID == user.OrganizationID && s.consumerJobAllowed(job.Type, job.AppID), nil
			}
			if ownerID == user.ID {
				return true, nil
			}
			return can("nelvi.jobs.read")
		}
		if consumer {
			return false, nil
		}
		return can("nelvi.jobs.read")
	}
	if event.Topic == "nelvi.entity.created" || event.Topic == "nelvi.entity.updated" || event.Topic == "nelvi.entity.deleted" {
		entityType := ""
		if data, ok := event.Data.(map[string]any); ok {
			entityType, _ = data["entityType"].(string)
		}
		if entityType == "" {
			return !consumer && user.Role == "admin", nil
		}
		entity, ok := s.currentRegistry().Entity(entityType)
		if !ok {
			return false, nil
		}
		return can(entity.Definition.Permissions.Read)
	}
	if registered, ok := s.currentRegistry().Event(event.Topic); ok {
		return can(registered.Definition.Permission)
	}
	return !consumer && user.Role == "admin", nil
}

func validateGroupIDsIn(groups []store.Group, groupIDs []string) []string {
	known := map[string]bool{}
	for _, group := range groups {
		known[group.ID] = true
	}
	unknown := []string{}
	seen := map[string]bool{}
	for _, id := range groupIDs {
		id = strings.TrimSpace(id)
		if id != "" && !known[id] && !seen[id] {
			unknown = append(unknown, id)
			seen[id] = true
		}
	}
	sort.Strings(unknown)
	return unknown
}

// jobEventFields reads the owner and scope of a job event. Local deliveries carry
// the typed JobView; events that crossed the cluster arrive as decoded JSON.
func jobEventFields(data any) (JobView, bool) {
	switch value := data.(type) {
	case JobView:
		return value, true
	case map[string]any:
		var job JobView
		job.OwnerID, _ = value["ownerId"].(string)
		job.Type, _ = value["type"].(string)
		job.AppID, _ = value["appId"].(string)
		job.AccessScope, _ = value["accessScope"].(string)
		return job, true
	}
	return JobView{}, false
}
