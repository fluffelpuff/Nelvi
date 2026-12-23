package nar

import (
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

func Encode(document *Document) ([]byte, error) {
	if err := document.Validate(); err != nil {
		return nil, err
	}
	encoded, err := EncodeCanonical(documentMap(document, true))
	if err != nil {
		return nil, err
	}
	if len(encoded) > MaxArtifactBytes {
		return nil, fmt.Errorf("NAR artifact exceeds %d bytes", MaxArtifactBytes)
	}
	return encoded, nil
}

func Decode(data []byte) (*Document, error) {
	if len(data) > MaxArtifactBytes {
		return nil, fmt.Errorf("NAR artifact exceeds %d bytes", MaxArtifactBytes)
	}
	value, err := DecodeCanonical(data)
	if err != nil {
		return nil, err
	}
	root, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("NAR root must be a CBOR map")
	}
	document, err := documentFromMap(root)
	if err != nil {
		return nil, err
	}
	if err := document.Validate(); err != nil {
		return nil, err
	}
	if document.Signature != nil {
		if err := Verify(document); err != nil {
			return nil, err
		}
	}
	return document, nil
}

func ReadFile(path string) (*Document, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("NAR artifact must be a regular file: %s", path)
	}
	if info.Size() > MaxArtifactBytes {
		return nil, fmt.Errorf("NAR artifact exceeds %d bytes", MaxArtifactBytes)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	document, err := Decode(raw)
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w", path, err)
	}
	expected := document.Extension()
	if expected != "" && strings.ToLower(filepath.Ext(path)) != expected {
		return nil, fmt.Errorf("artifact format %s requires %s extension", document.Format, expected)
	}
	return document, nil
}

func WriteFile(path string, document *Document) error {
	if expected := document.Extension(); expected == "" || strings.ToLower(filepath.Ext(path)) != expected {
		return fmt.Errorf("output extension must be %s", expected)
	}
	raw, err := Encode(document)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".nelvi-nar-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		_ = tmp.Close()
		if !ok {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	ok = true
	return nil
}

func SigningPayload(document *Document) ([]byte, error) {
	clone := *document
	clone.Signature = nil
	if err := clone.Validate(); err != nil {
		return nil, err
	}
	return EncodeCanonical(documentMap(&clone, false))
}

func Sign(document *Document, privateKey ed25519.PrivateKey, keyID string) error {
	if len(privateKey) != ed25519.PrivateKeySize {
		return fmt.Errorf("ed25519 private key must contain %d bytes", ed25519.PrivateKeySize)
	}
	clone := *document
	clone.Signature = nil
	payload, err := SigningPayload(&clone)
	if err != nil {
		return err
	}
	document.Signature = &Signature{
		Algorithm: "ed25519",
		KeyID:     strings.TrimSpace(keyID),
		PublicKey: append([]byte(nil), privateKey.Public().(ed25519.PublicKey)...),
		Value:     ed25519.Sign(privateKey, payload),
	}
	return document.Validate()
}

func Verify(document *Document) error {
	if document.Signature == nil {
		return nil
	}
	if err := validateSignature(*document.Signature); err != nil {
		return err
	}
	payload, err := SigningPayload(document)
	if err != nil {
		return err
	}
	if !ed25519.Verify(ed25519.PublicKey(document.Signature.PublicKey), payload, document.Signature.Value) {
		return errors.New("NAR signature verification failed")
	}
	return nil
}

func Embed(document *Document) (EmbeddedComponent, error) {
	if document.Format == FormatBundle {
		return EmbeddedComponent{}, errors.New("bundles cannot be embedded in bundles")
	}
	raw, err := Encode(document)
	if err != nil {
		return EmbeddedComponent{}, err
	}
	sum := sha256.Sum256(raw)
	kind := map[string]string{FormatApp: "app", FormatService: "service", FormatAddon: "addon"}[document.Format]
	return EmbeddedComponent{Kind: kind, ID: document.ID, SHA256: append([]byte(nil), sum[:]...), Artifact: raw}, nil
}

func documentMap(d *Document, includeSignature bool) map[string]any {
	out := map[string]any{
		"format":        d.Format,
		"formatVersion": d.FormatVersion,
		"id":            d.ID,
		"version":       d.Version,
		"metadata":      metadataMap(d.Metadata),
	}
	if len(d.Permissions) > 0 {
		permissions := append([]string(nil), d.Permissions...)
		sort.Strings(permissions)
		out["permissions"] = stringsToAny(permissions)
	}
	if len(d.Resources) > 0 {
		resources := append([]Resource(nil), d.Resources...)
		SortResources(resources)
		values := make([]any, 0, len(resources))
		for _, resource := range resources {
			values = append(values, resourceMap(resource))
		}
		out["resources"] = values
	}
	switch d.Format {
	case FormatApp:
		out["app"] = appMap(*d.App)
	case FormatService:
		out["service"] = serviceMap(*d.Service)
	case FormatAddon:
		out["addon"] = addonMap(*d.Addon)
	case FormatBundle:
		out["bundle"] = bundleMap(*d.Bundle)
	}
	if includeSignature && d.Signature != nil {
		out["signature"] = signatureMap(*d.Signature)
	}
	return out
}

func metadataMap(v Metadata) map[string]any {
	out := map[string]any{"name": v.Name}
	if v.Description != "" {
		out["description"] = v.Description
	}
	if v.Publisher != "" {
		out["publisher"] = v.Publisher
	}
	if v.IconResource != "" {
		out["iconResource"] = v.IconResource
	}
	return out
}

func resourceMap(v Resource) map[string]any {
	out := map[string]any{"id": v.ID, "type": v.Type, "content": v.Content, "sha256": v.SHA256}
	if v.MediaType != "" {
		out["mediaType"] = v.MediaType
	}
	return out
}

func retryMap(v RetryPolicy) map[string]any {
	out := map[string]any{}
	if v.MaxAttempts != 0 {
		out["maxAttempts"] = v.MaxAttempts
	}
	if v.Strategy != "" {
		out["strategy"] = v.Strategy
	}
	return out
}

func workerMap(v WorkerDefinition) map[string]any {
	out := map[string]any{"id": v.ID, "runtime": v.Runtime, "entry": v.Entry, "idempotent": v.Idempotent}
	if v.TimeoutMs != 0 {
		out["timeoutMs"] = v.TimeoutMs
	}
	if v.Priority != 0 {
		out["priority"] = v.Priority
	}
	if v.Retry.MaxAttempts != 0 || v.Retry.Strategy != "" {
		out["retry"] = retryMap(v.Retry)
	}
	return out
}

func workersAny(values []WorkerDefinition) []any {
	sorted := append([]WorkerDefinition(nil), values...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	out := make([]any, 0, len(sorted))
	for _, v := range sorted {
		out = append(out, workerMap(v))
	}
	return out
}

func workerScheduleMap(v WorkerSchedule) map[string]any {
	out := map[string]any{"id": v.ID, "worker": v.WorkerID, "scope": v.Scope}
	if v.EveryMs != 0 {
		out["everyMs"] = v.EveryMs
	}
	if v.Cron != "" {
		out["cron"] = v.Cron
	}
	return out
}

func workerSchedulesAny(values []WorkerSchedule) []any {
	sorted := append([]WorkerSchedule(nil), values...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	out := make([]any, 0, len(sorted))
	for _, v := range sorted {
		out = append(out, workerScheduleMap(v))
	}
	return out
}

func workerSubscriptionMap(v WorkerEventSubscription) map[string]any {
	return map[string]any{"event": v.Event, "worker": v.WorkerID, "scope": v.Scope}
}

func workerSubscriptionsAny(values []WorkerEventSubscription) []any {
	sorted := append([]WorkerEventSubscription(nil), values...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Event != sorted[j].Event {
			return sorted[i].Event < sorted[j].Event
		}
		if sorted[i].WorkerID != sorted[j].WorkerID {
			return sorted[i].WorkerID < sorted[j].WorkerID
		}
		return sorted[i].Scope < sorted[j].Scope
	})
	out := make([]any, 0, len(sorted))
	for _, v := range sorted {
		out = append(out, workerSubscriptionMap(v))
	}
	return out
}

func windowMap(v WindowDefinition) map[string]any {
	out := map[string]any{"id": v.ID, "title": v.Title}
	if v.UI != "" {
		out["ui"] = v.UI
	}
	if v.Initial {
		out["initial"] = true
	}
	if v.Singleton {
		out["singleton"] = true
	}
	if v.Width != 0 {
		out["width"] = v.Width
	}
	if v.Height != 0 {
		out["height"] = v.Height
	}
	if v.MinWidth != 0 {
		out["minWidth"] = v.MinWidth
	}
	if v.MinHeight != 0 {
		out["minHeight"] = v.MinHeight
	}
	if v.Resizable != nil {
		out["resizable"] = *v.Resizable
	}
	if v.AllowMaximize != nil {
		out["allowMaximize"] = *v.AllowMaximize
	}
	if v.Controls != "" {
		out["controls"] = v.Controls
	}
	if v.ResizeWidth != nil {
		out["resizeWidth"] = *v.ResizeWidth
	}
	if v.ResizeHeight != nil {
		out["resizeHeight"] = *v.ResizeHeight
	}
	if v.Fixed != nil {
		out["fixed"] = *v.Fixed
	}
	return out
}

func fileAssociationsAny(values []FileAssociation) []any {
	out := make([]any, 0, len(values))
	for _, association := range values {
		mimes := append([]string(nil), association.MIMETypes...)
		extensions := append([]string(nil), association.Extensions...)
		sort.Strings(mimes)
		sort.Strings(extensions)
		entry := map[string]any{}
		if len(mimes) > 0 {
			values := make([]any, 0, len(mimes))
			for _, value := range mimes {
				values = append(values, strings.ToLower(strings.TrimSpace(value)))
			}
			entry["mimeTypes"] = values
		}
		if len(extensions) > 0 {
			values := make([]any, 0, len(extensions))
			for _, value := range extensions {
				values = append(values, strings.TrimPrefix(strings.ToLower(strings.TrimSpace(value)), "."))
			}
			entry["extensions"] = values
		}
		out = append(out, entry)
	}
	return out
}

func serviceDependenciesAny(dependencies []ServiceDependency) []any {
	items := append([]ServiceDependency(nil), dependencies...)
	sort.Slice(items, func(i, j int) bool { return items[i].ServiceID < items[j].ServiceID })
	values := make([]any, 0, len(items))
	for _, dependency := range items {
		methods := append([]string(nil), dependency.Methods...)
		sort.Strings(methods)
		item := map[string]any{"serviceId": dependency.ServiceID, "methods": stringsToAny(methods)}
		if dependency.Version != "" {
			item["version"] = dependency.Version
		}
		values = append(values, item)
	}
	return values
}

func serviceDependenciesFromArray(raw []any, owner string) ([]ServiceDependency, error) {
	dependencies := make([]ServiceDependency, 0, len(raw))
	for i, item := range raw {
		obj, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%s.serviceDependencies[%d] must be a map", owner, i)
		}
		if err := keys(obj, []string{"serviceId", "version", "methods"}, []string{"serviceId", "methods"}); err != nil {
			return nil, fmt.Errorf("%s.serviceDependencies[%d]: %w", owner, i, err)
		}
		serviceID, err := text(obj, "serviceId", true)
		if err != nil {
			return nil, err
		}
		version, err := text(obj, "version", false)
		if err != nil {
			return nil, err
		}
		methods, err := textArray(obj, "methods")
		if err != nil {
			return nil, err
		}
		dependencies = append(dependencies, ServiceDependency{ServiceID: serviceID, Version: version, Methods: methods})
	}
	return dependencies, nil
}

func appMap(v AppSpec) map[string]any {
	windows := append([]WindowDefinition(nil), v.Windows...)
	sort.Slice(windows, func(i, j int) bool { return windows[i].ID < windows[j].ID })
	outWindows := make([]any, 0, len(windows))
	for _, window := range windows {
		outWindows = append(outWindows, windowMap(window))
	}
	out := map[string]any{"windows": outWindows}
	if v.Type != "" {
		out["type"] = v.Type
	}
	if v.Native != nil {
		out["native"] = nativeAppMap(*v.Native)
	}
	if v.NativeInstall != nil {
		out["nativeInstall"] = nativeInstallMap(*v.NativeInstall)
	}
	if v.LaunchPermission != "" {
		out["launchPermission"] = v.LaunchPermission
	}
	if v.GuestAccess {
		out["guestAccess"] = true
	}
	if len(v.Targets) > 0 {
		targets := append([]string(nil), v.Targets...)
		sort.Strings(targets)
		outTargets := make([]any, 0, len(targets))
		for _, target := range targets {
			outTargets = append(outTargets, target)
		}
		out["targets"] = outTargets
	}
	if v.SingleInstance {
		out["singleInstance"] = true
	}
	if len(v.FileAssociations) > 0 {
		out["fileAssociations"] = fileAssociationsAny(v.FileAssociations)
	}
	if v.PickFileOnLaunch {
		out["pickFileOnLaunch"] = true
	}
	if len(v.OAuthIntegrations) > 0 {
		items := make([]any, 0, len(v.OAuthIntegrations))
		for _, item := range v.OAuthIntegrations {
			entry := map[string]any{"provider": item.Provider, "scopes": stringsToAny(item.Scopes)}
			if r := item.Registration; r != nil {
				reg := map[string]any{"name": r.Name, "authorizationEndpoint": r.AuthorizationEndpoint,
					"tokenEndpoint": r.TokenEndpoint, "registrationEndpoint": r.RegistrationEndpoint,
					"allowedOrigins": stringsToAny(r.AllowedOrigins)}
				if r.Issuer != "" {
					reg["issuer"] = r.Issuer
				}
				if r.JWKSURI != "" {
					reg["jwksUri"] = r.JWKSURI
				}
				if r.DiscoverRegistration {
					reg["discoverRegistration"] = true
				}
				entry["registration"] = reg
			}
			items = append(items, entry)
		}
		out["oauthIntegrations"] = items
	}
	if len(v.ServiceDependencies) > 0 {
		out["serviceDependencies"] = serviceDependenciesAny(v.ServiceDependencies)
	}
	if len(v.Workers) > 0 {
		out["workers"] = workersAny(v.Workers)
	}
	if len(v.Schedules) > 0 {
		out["schedules"] = workerSchedulesAny(v.Schedules)
	}
	if len(v.WorkerSubscriptions) > 0 {
		out["workerSubscriptions"] = workerSubscriptionsAny(v.WorkerSubscriptions)
	}
	return out
}

func timerMap(v ServiceTimer) map[string]any {
	return map[string]any{"id": v.ID, "everyMs": v.EveryMs, "handler": v.Handler}
}

func subscriptionMap(v ServiceSubscription) map[string]any {
	return map[string]any{"event": v.Event, "handler": v.Handler}
}

func serviceContainerMap(v ServiceContainerSpec) map[string]any {
	files := append([]ServiceContainerFile(nil), v.Files...)
	sort.Slice(files, func(i, j int) bool {
		if files[i].Path != files[j].Path {
			return files[i].Path < files[j].Path
		}
		return files[i].Resource < files[j].Resource
	})
	fileValues := make([]any, 0, len(files))
	for _, file := range files {
		fileValues = append(fileValues, map[string]any{"resource": file.Resource, "path": file.Path, "executable": file.Executable})
	}
	out := map[string]any{"protocol": v.Protocol, "networkPolicy": v.NetworkPolicy, "files": fileValues, "args": stringsToAny(v.Args)}
	if v.APIPort != 0 {
		out["apiPort"] = v.APIPort
	}
	if v.Healthcheck != nil {
		out["healthcheck"] = map[string]any{"kind": v.Healthcheck.Kind, "intervalMs": v.Healthcheck.IntervalMs, "timeoutMs": v.Healthcheck.TimeoutMs, "retries": v.Healthcheck.Retries}
	}
	return out
}

func serviceMap(v ServiceSpec) map[string]any {
	out := map[string]any{"runtime": v.Runtime, "entry": v.Entry, "scope": v.Scope, "start": v.Start, "restart": v.Restart}
	if v.Execution != "" && v.Execution != "callback" {
		out["execution"] = v.Execution
	}
	if v.Container != nil {
		out["container"] = serviceContainerMap(*v.Container)
	}
	if len(v.APIMethods) > 0 {
		methods := append([]ServiceAPIMethod(nil), v.APIMethods...)
		sort.Slice(methods, func(i, j int) bool { return methods[i].ID < methods[j].ID })
		values := make([]any, 0, len(methods))
		for _, method := range methods {
			values = append(values, map[string]any{"id": method.ID, "permission": method.Permission})
		}
		out["apiMethods"] = values
	}
	if len(v.ServiceDependencies) > 0 {
		out["serviceDependencies"] = serviceDependenciesAny(v.ServiceDependencies)
	}
	if len(v.Configuration) > 0 {
		fields := append([]ServiceConfigField(nil), v.Configuration...)
		sort.Slice(fields, func(i, j int) bool { return fields[i].Key < fields[j].Key })
		values := make([]any, 0, len(fields))
		for _, field := range fields {
			item := map[string]any{"key": field.Key, "type": field.Type}
			if field.Description != "" {
				item["description"] = field.Description
			}
			if field.Required {
				item["required"] = true
			}
			if field.Default != nil {
				item["default"] = field.Default
			}
			if len(field.Enum) > 0 {
				item["enum"] = stringsToAny(field.Enum)
			}
			if field.MaxLength > 0 {
				item["maxLength"] = field.MaxLength
			}
			values = append(values, item)
		}
		out["configuration"] = values
	}
	if len(v.Secrets) > 0 {
		items := append([]ServiceSecret(nil), v.Secrets...)
		sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
		values := make([]any, 0, len(items))
		for _, secret := range items {
			item := map[string]any{"id": secret.ID}
			if secret.Description != "" {
				item["description"] = secret.Description
			}
			if secret.Required {
				item["required"] = true
			}
			values = append(values, item)
		}
		out["secrets"] = values
	}
	if v.MemoryMB != 0 {
		out["memoryMb"] = v.MemoryMB
	}
	if v.CPUMillis != 0 {
		out["cpuMillis"] = v.CPUMillis
	}
	if v.PIDsLimit != 0 {
		out["pidsLimit"] = v.PIDsLimit
	}
	if v.CallbackTimeoutMs != 0 {
		out["callbackTimeoutMs"] = v.CallbackTimeoutMs
	}
	if len(v.Timers) > 0 {
		timers := append([]ServiceTimer(nil), v.Timers...)
		sort.Slice(timers, func(i, j int) bool { return timers[i].ID < timers[j].ID })
		values := make([]any, 0, len(timers))
		for _, timer := range timers {
			values = append(values, timerMap(timer))
		}
		out["timers"] = values
	}
	if len(v.Subscriptions) > 0 {
		subs := append([]ServiceSubscription(nil), v.Subscriptions...)
		sort.Slice(subs, func(i, j int) bool {
			if subs[i].Event != subs[j].Event {
				return subs[i].Event < subs[j].Event
			}
			return subs[i].Handler < subs[j].Handler
		})
		values := make([]any, 0, len(subs))
		for _, sub := range subs {
			values = append(values, subscriptionMap(sub))
		}
		out["subscriptions"] = values
	}
	if len(v.Workers) > 0 {
		out["workers"] = workersAny(v.Workers)
	}
	if len(v.Schedules) > 0 {
		out["schedules"] = workerSchedulesAny(v.Schedules)
	}
	if len(v.WorkerSubscriptions) > 0 {
		out["workerSubscriptions"] = workerSubscriptionsAny(v.WorkerSubscriptions)
	}
	return out
}

func addonCommandMap(v AddonCommand) map[string]any {
	out := map[string]any{"id": v.ID, "handler": v.Handler}
	if v.Permission != "" {
		out["permission"] = v.Permission
	}
	return out
}

func addonAPIMap(v AddonAPI) map[string]any {
	out := map[string]any{"id": v.ID, "handler": v.Handler}
	if v.Permission != "" {
		out["permission"] = v.Permission
	}
	return out
}

func addonSubscriptionMap(v AddonSubscription) map[string]any {
	return map[string]any{"event": v.Event, "handler": v.Handler}
}

func addonMap(v AddonSpec) map[string]any {
	out := map[string]any{"runtime": v.Runtime, "entry": v.Entry, "protocol": v.Protocol}
	if v.MemoryMB != 0 {
		out["memoryMb"] = v.MemoryMB
	}
	if v.TimeoutMs != 0 {
		out["timeoutMs"] = v.TimeoutMs
	}
	if len(v.Commands) > 0 {
		values := append([]AddonCommand(nil), v.Commands...)
		sort.Slice(values, func(i, j int) bool { return values[i].ID < values[j].ID })
		outValues := make([]any, 0, len(values))
		for _, value := range values {
			outValues = append(outValues, addonCommandMap(value))
		}
		out["commands"] = outValues
	}
	if len(v.APIs) > 0 {
		values := append([]AddonAPI(nil), v.APIs...)
		sort.Slice(values, func(i, j int) bool { return values[i].ID < values[j].ID })
		outValues := make([]any, 0, len(values))
		for _, value := range values {
			outValues = append(outValues, addonAPIMap(value))
		}
		out["apis"] = outValues
	}
	if len(v.Subscriptions) > 0 {
		values := append([]AddonSubscription(nil), v.Subscriptions...)
		sort.Slice(values, func(i, j int) bool {
			if values[i].Event != values[j].Event {
				return values[i].Event < values[j].Event
			}
			return values[i].Handler < values[j].Handler
		})
		outValues := make([]any, 0, len(values))
		for _, value := range values {
			outValues = append(outValues, addonSubscriptionMap(value))
		}
		out["subscriptions"] = outValues
	}
	if len(v.Workers) > 0 {
		out["workers"] = workersAny(v.Workers)
	}
	if len(v.Schedules) > 0 {
		out["schedules"] = workerSchedulesAny(v.Schedules)
	}
	if len(v.WorkerSubscriptions) > 0 {
		out["workerSubscriptions"] = workerSubscriptionsAny(v.WorkerSubscriptions)
	}
	return out
}

func bundleMap(v BundleSpec) map[string]any {
	components := append([]EmbeddedComponent(nil), v.Components...)
	sort.Slice(components, func(i, j int) bool { return components[i].ID < components[j].ID })
	values := make([]any, 0, len(components))
	for _, component := range components {
		values = append(values, map[string]any{
			"kind":     component.Kind,
			"id":       component.ID,
			"sha256":   component.SHA256,
			"artifact": component.Artifact,
		})
	}
	return map[string]any{"components": values}
}

func signatureMap(v Signature) map[string]any {
	out := map[string]any{"algorithm": v.Algorithm, "publicKey": v.PublicKey, "value": v.Value}
	if v.KeyID != "" {
		out["keyId"] = v.KeyID
	}
	return out
}

func documentFromMap(root map[string]any) (*Document, error) {
	if err := keys(root, []string{"format", "formatVersion", "id", "version", "metadata", "permissions", "resources", "app", "service", "addon", "bundle", "signature"}, []string{"format", "formatVersion", "id", "version", "metadata"}); err != nil {
		return nil, err
	}
	format, err := text(root, "format", true)
	if err != nil {
		return nil, err
	}
	formatVersion, err := unsigned(root, "formatVersion", true)
	if err != nil {
		return nil, err
	}
	id, err := text(root, "id", true)
	if err != nil {
		return nil, err
	}
	version, err := text(root, "version", true)
	if err != nil {
		return nil, err
	}
	metaObject, err := object(root, "metadata", true)
	if err != nil {
		return nil, err
	}
	metadata, err := metadataFromMap(metaObject)
	if err != nil {
		return nil, err
	}
	permissions, err := textArray(root, "permissions")
	if err != nil {
		return nil, err
	}
	resourcesRaw, err := array(root, "resources")
	if err != nil {
		return nil, err
	}
	resources := make([]Resource, 0, len(resourcesRaw))
	for i, raw := range resourcesRaw {
		item, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("resources[%d] must be a map", i)
		}
		value, err := resourceFromMap(item)
		if err != nil {
			return nil, fmt.Errorf("resources[%d]: %w", i, err)
		}
		resources = append(resources, value)
	}
	d := &Document{Format: format, FormatVersion: formatVersion, ID: id, Version: version, Metadata: metadata, Permissions: permissions, Resources: resources}
	switch format {
	case FormatApp:
		raw, err := object(root, "app", true)
		if err != nil {
			return nil, err
		}
		spec, err := appFromMap(raw)
		if err != nil {
			return nil, err
		}
		d.App = &spec
	case FormatService:
		raw, err := object(root, "service", true)
		if err != nil {
			return nil, err
		}
		spec, err := serviceFromMap(raw)
		if err != nil {
			return nil, err
		}
		d.Service = &spec
	case FormatAddon:
		raw, err := object(root, "addon", true)
		if err != nil {
			return nil, err
		}
		spec, err := addonFromMap(raw)
		if err != nil {
			return nil, err
		}
		d.Addon = &spec
	case FormatBundle:
		raw, err := object(root, "bundle", true)
		if err != nil {
			return nil, err
		}
		spec, err := bundleFromMap(raw)
		if err != nil {
			return nil, err
		}
		d.Bundle = &spec
	default:
		return nil, fmt.Errorf("unsupported NAR format %q", format)
	}
	if raw, ok := root["signature"]; ok {
		object, ok := raw.(map[string]any)
		if !ok {
			return nil, errors.New("signature must be a map")
		}
		signature, err := signatureFromMap(object)
		if err != nil {
			return nil, err
		}
		d.Signature = &signature
	}
	return d, nil
}

func metadataFromMap(m map[string]any) (Metadata, error) {
	if err := keys(m, []string{"name", "description", "publisher", "iconResource"}, []string{"name"}); err != nil {
		return Metadata{}, err
	}
	name, err := text(m, "name", true)
	if err != nil {
		return Metadata{}, err
	}
	description, err := text(m, "description", false)
	if err != nil {
		return Metadata{}, err
	}
	publisher, err := text(m, "publisher", false)
	if err != nil {
		return Metadata{}, err
	}
	icon, err := text(m, "iconResource", false)
	if err != nil {
		return Metadata{}, err
	}
	return Metadata{Name: name, Description: description, Publisher: publisher, IconResource: icon}, nil
}

func resourceFromMap(m map[string]any) (Resource, error) {
	if err := keys(m, []string{"id", "type", "mediaType", "content", "sha256"}, []string{"id", "type", "content", "sha256"}); err != nil {
		return Resource{}, err
	}
	id, err := text(m, "id", true)
	if err != nil {
		return Resource{}, err
	}
	typ, err := text(m, "type", true)
	if err != nil {
		return Resource{}, err
	}
	media, err := text(m, "mediaType", false)
	if err != nil {
		return Resource{}, err
	}
	content, err := bytesValue(m, "content", true)
	if err != nil {
		return Resource{}, err
	}
	hash, err := bytesValue(m, "sha256", true)
	if err != nil {
		return Resource{}, err
	}
	return Resource{ID: id, Type: typ, MediaType: media, Content: content, SHA256: hash}, nil
}

func windowFromMap(m map[string]any) (WindowDefinition, error) {
	if err := keys(m, []string{"id", "title", "ui", "initial", "singleton", "width", "height", "minWidth", "minHeight", "resizable", "allowMaximize", "controls", "resizeWidth", "resizeHeight", "fixed"}, []string{"id", "title"}); err != nil {
		return WindowDefinition{}, err
	}
	id, err := text(m, "id", true)
	if err != nil {
		return WindowDefinition{}, err
	}
	title, err := text(m, "title", true)
	if err != nil {
		return WindowDefinition{}, err
	}
	ui, err := text(m, "ui", false)
	if err != nil {
		return WindowDefinition{}, err
	}
	initial, err := boolean(m, "initial", false)
	if err != nil {
		return WindowDefinition{}, err
	}
	singleton, err := boolean(m, "singleton", false)
	if err != nil {
		return WindowDefinition{}, err
	}
	width, err := unsigned(m, "width", false)
	if err != nil {
		return WindowDefinition{}, err
	}
	height, err := unsigned(m, "height", false)
	if err != nil {
		return WindowDefinition{}, err
	}
	minWidth, err := unsigned(m, "minWidth", false)
	if err != nil {
		return WindowDefinition{}, err
	}
	minHeight, err := unsigned(m, "minHeight", false)
	if err != nil {
		return WindowDefinition{}, err
	}
	var resizable *bool
	if raw, ok := m["resizable"]; ok {
		value, ok := raw.(bool)
		if !ok {
			return WindowDefinition{}, errors.New("resizable must be boolean")
		}
		resizable = &value
	}
	optionalBool := func(name string) (*bool, error) {
		if raw, exists := m[name]; exists {
			value, ok := raw.(bool)
			if !ok {
				return nil, fmt.Errorf("%s must be boolean", name)
			}
			return &value, nil
		}
		return nil, nil
	}
	allowMaximize, err := optionalBool("allowMaximize")
	if err != nil {
		return WindowDefinition{}, err
	}
	controls, err := text(m, "controls", false)
	if err != nil {
		return WindowDefinition{}, err
	}
	if controls != "" && controls != "standard" && controls != "close-only" {
		return WindowDefinition{}, errors.New("controls must be standard or close-only")
	}
	resizeWidth, err := optionalBool("resizeWidth")
	if err != nil {
		return WindowDefinition{}, err
	}
	resizeHeight, err := optionalBool("resizeHeight")
	if err != nil {
		return WindowDefinition{}, err
	}
	fixed, err := optionalBool("fixed")
	if err != nil {
		return WindowDefinition{}, err
	}
	return WindowDefinition{ID: id, Title: title, UI: ui, Initial: initial, Singleton: singleton, Width: width, Height: height, MinWidth: minWidth, MinHeight: minHeight, Resizable: resizable, AllowMaximize: allowMaximize, Controls: controls, ResizeWidth: resizeWidth, ResizeHeight: resizeHeight, Fixed: fixed}, nil
}

func retryFromMap(m map[string]any) (RetryPolicy, error) {
	if err := keys(m, []string{"maxAttempts", "strategy"}, nil); err != nil {
		return RetryPolicy{}, err
	}
	max, err := unsigned(m, "maxAttempts", false)
	if err != nil {
		return RetryPolicy{}, err
	}
	strategy, err := text(m, "strategy", false)
	if err != nil {
		return RetryPolicy{}, err
	}
	return RetryPolicy{MaxAttempts: max, Strategy: strategy}, nil
}

func workerFromMap(m map[string]any) (WorkerDefinition, error) {
	if err := keys(m, []string{"id", "runtime", "entry", "idempotent", "timeoutMs", "priority", "retry"}, []string{"id", "runtime", "entry", "idempotent"}); err != nil {
		return WorkerDefinition{}, err
	}
	id, err := text(m, "id", true)
	if err != nil {
		return WorkerDefinition{}, err
	}
	runtime, err := text(m, "runtime", true)
	if err != nil {
		return WorkerDefinition{}, err
	}
	entry, err := text(m, "entry", true)
	if err != nil {
		return WorkerDefinition{}, err
	}
	idem, err := boolean(m, "idempotent", true)
	if err != nil {
		return WorkerDefinition{}, err
	}
	timeout, err := unsigned(m, "timeoutMs", false)
	if err != nil {
		return WorkerDefinition{}, err
	}
	priority, err := signed(m, "priority", false)
	if err != nil {
		return WorkerDefinition{}, err
	}
	retry := RetryPolicy{}
	if raw, ok := m["retry"]; ok {
		obj, ok := raw.(map[string]any)
		if !ok {
			return WorkerDefinition{}, errors.New("retry must be a map")
		}
		retry, err = retryFromMap(obj)
		if err != nil {
			return WorkerDefinition{}, err
		}
	}
	return WorkerDefinition{ID: id, Runtime: runtime, Entry: entry, Idempotent: idem, TimeoutMs: timeout, Priority: priority, Retry: retry}, nil
}

func workersFromArray(raw []any) ([]WorkerDefinition, error) {
	out := make([]WorkerDefinition, 0, len(raw))
	for i, item := range raw {
		obj, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("workers[%d] must be a map", i)
		}
		worker, err := workerFromMap(obj)
		if err != nil {
			return nil, fmt.Errorf("workers[%d]: %w", i, err)
		}
		out = append(out, worker)
	}
	return out, nil
}

func workerSchedulesFromArray(raw []any) ([]WorkerSchedule, error) {
	out := make([]WorkerSchedule, 0, len(raw))
	for i, item := range raw {
		obj, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("schedules[%d] must be a map", i)
		}
		if err := keys(obj, []string{"id", "worker", "scope", "everyMs", "cron"}, []string{"id", "worker", "scope"}); err != nil {
			return nil, err
		}
		id, err := text(obj, "id", true)
		if err != nil {
			return nil, err
		}
		worker, err := text(obj, "worker", true)
		if err != nil {
			return nil, err
		}
		scope, err := text(obj, "scope", true)
		if err != nil {
			return nil, err
		}
		every, err := unsigned(obj, "everyMs", false)
		if err != nil {
			return nil, err
		}
		cron, err := text(obj, "cron", false)
		if err != nil {
			return nil, err
		}
		out = append(out, WorkerSchedule{ID: id, WorkerID: worker, Scope: scope, EveryMs: every, Cron: cron})
	}
	return out, nil
}

func workerSubscriptionsFromArray(raw []any) ([]WorkerEventSubscription, error) {
	out := make([]WorkerEventSubscription, 0, len(raw))
	for i, item := range raw {
		obj, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("workerSubscriptions[%d] must be a map", i)
		}
		if err := keys(obj, []string{"event", "worker", "scope"}, []string{"event", "worker", "scope"}); err != nil {
			return nil, err
		}
		event, err := text(obj, "event", true)
		if err != nil {
			return nil, err
		}
		worker, err := text(obj, "worker", true)
		if err != nil {
			return nil, err
		}
		scope, err := text(obj, "scope", true)
		if err != nil {
			return nil, err
		}
		out = append(out, WorkerEventSubscription{Event: event, WorkerID: worker, Scope: scope})
	}
	return out, nil
}

func appFromMap(m map[string]any) (AppSpec, error) {
	if err := keys(m, []string{"type", "native", "nativeInstall", "launchPermission", "guestAccess", "targets", "singleInstance", "windows", "fileAssociations", "pickFileOnLaunch", "serviceDependencies", "oauthIntegrations", "workers", "schedules", "workerSubscriptions"}, []string{"windows"}); err != nil {
		return AppSpec{}, err
	}
	appType, err := text(m, "type", false)
	if err != nil {
		return AppSpec{}, err
	}
	var install *NativeInstallSpec
	if _, ok := m["nativeInstall"]; ok {
		raw, e := object(m, "nativeInstall", true)
		if e != nil {
			return AppSpec{}, e
		}
		s, e := nativeInstallFromMap(raw)
		if e != nil {
			return AppSpec{}, e
		}
		install = &s
	}
	var native *NativeAppSpec
	if _, ok := m["native"]; ok {
		raw, e := object(m, "native", true)
		if e != nil {
			return AppSpec{}, e
		}
		n, e := nativeAppFromMap(raw, install)
		if e != nil {
			return AppSpec{}, e
		}
		native = &n
	}
	launchPermission, err := text(m, "launchPermission", false)
	if err != nil {
		return AppSpec{}, err
	}
	guestAccess, err := boolean(m, "guestAccess", false)
	if err != nil {
		return AppSpec{}, err
	}
	var targets []string
	if _, present := m["targets"]; present {
		rawTargets, err := array(m, "targets")
		if err != nil {
			return AppSpec{}, err
		}
		if len(rawTargets) == 0 {
			return AppSpec{}, fmt.Errorf("app.targets must not be empty when specified")
		}
		for _, value := range rawTargets {
			target, ok := value.(string)
			if !ok {
				return AppSpec{}, fmt.Errorf("app.targets must contain strings")
			}
			targets = append(targets, target)
		}
	}
	singleInstance, err := boolean(m, "singleInstance", false)
	if err != nil {
		return AppSpec{}, err
	}

	pickFileOnLaunch, err := boolean(m, "pickFileOnLaunch", false)
	if err != nil {
		return AppSpec{}, err
	}
	rawWindows, err := array(m, "windows")
	if err != nil {
		return AppSpec{}, err
	}
	windows := make([]WindowDefinition, 0, len(rawWindows))
	for i, item := range rawWindows {
		obj, ok := item.(map[string]any)
		if !ok {
			return AppSpec{}, fmt.Errorf("windows[%d] must be a map", i)
		}
		window, err := windowFromMap(obj)
		if err != nil {
			return AppSpec{}, fmt.Errorf("windows[%d]: %w", i, err)
		}
		windows = append(windows, window)
	}
	rawAssociations, err := array(m, "fileAssociations")
	if err != nil {
		return AppSpec{}, err
	}
	associations := make([]FileAssociation, 0, len(rawAssociations))
	for i, item := range rawAssociations {
		obj, ok := item.(map[string]any)
		if !ok {
			return AppSpec{}, fmt.Errorf("fileAssociations[%d] must be a map", i)
		}
		if err := keys(obj, []string{"mimeTypes", "extensions"}, nil); err != nil {
			return AppSpec{}, fmt.Errorf("fileAssociations[%d]: %w", i, err)
		}
		association := FileAssociation{}
		for _, field := range []struct {
			name   string
			target *[]string
		}{{"mimeTypes", &association.MIMETypes}, {"extensions", &association.Extensions}} {
			values, present := obj[field.name]
			if !present {
				continue
			}
			arrayValues, ok := values.([]any)
			if !ok {
				return AppSpec{}, fmt.Errorf("fileAssociations[%d].%s must be an array", i, field.name)
			}
			for _, raw := range arrayValues {
				value, ok := raw.(string)
				if !ok {
					return AppSpec{}, fmt.Errorf("fileAssociations[%d].%s must contain strings", i, field.name)
				}
				*field.target = append(*field.target, value)
			}
		}
		associations = append(associations, association)
	}
	rawOAuth, err := array(m, "oauthIntegrations")
	if err != nil {
		return AppSpec{}, err
	}
	var integrations []OAuthIntegration
	for _, raw := range rawOAuth {
		item, ok := raw.(map[string]any)
		if !ok {
			return AppSpec{}, errors.New("oauthIntegrations entries must be maps")
		}
		if err := keys(item, []string{"provider", "scopes", "registration"}, []string{"provider", "scopes"}); err != nil {
			return AppSpec{}, err
		}
		provider, err := text(item, "provider", true)
		if err != nil {
			return AppSpec{}, err
		}
		scopes, err := textArray(item, "scopes")
		if err != nil {
			return AppSpec{}, err
		}
		integration := OAuthIntegration{Provider: provider, Scopes: scopes}
		if rawRegistration, present := item["registration"]; present {
			regMap, ok := rawRegistration.(map[string]any)
			if !ok {
				return AppSpec{}, errors.New("OAuth registration must be an object")
			}
			if err := keys(regMap, []string{"name", "issuer", "authorizationEndpoint", "tokenEndpoint", "jwksUri", "registrationEndpoint", "discoverRegistration", "allowedOrigins"}, []string{"name", "authorizationEndpoint", "tokenEndpoint", "allowedOrigins"}); err != nil {
				return AppSpec{}, err
			}
			reg := &OAuthProviderRegistration{}
			for _, field := range []struct {
				key  string
				dest *string
			}{
				{"name", &reg.Name}, {"issuer", &reg.Issuer}, {"authorizationEndpoint", &reg.AuthorizationEndpoint},
				{"tokenEndpoint", &reg.TokenEndpoint}, {"jwksUri", &reg.JWKSURI}, {"registrationEndpoint", &reg.RegistrationEndpoint},
			} {
				value, err := text(regMap, field.key, false)
				if err != nil {
					return AppSpec{}, err
				}
				*field.dest = value
			}
			if rawDiscover, present := regMap["discoverRegistration"]; present {
				flag, ok := rawDiscover.(bool)
				if !ok {
					return AppSpec{}, errors.New("discoverRegistration must be boolean")
				}
				reg.DiscoverRegistration = flag
			}
			allowed, err := textArray(regMap, "allowedOrigins")
			if err != nil {
				return AppSpec{}, err
			}
			reg.AllowedOrigins = allowed
			integration.Registration = reg
		}
		integrations = append(integrations, integration)
	}
	rawDependencies, err := array(m, "serviceDependencies")
	if err != nil {
		return AppSpec{}, err
	}
	dependencies, err := serviceDependenciesFromArray(rawDependencies, "app")
	if err != nil {
		return AppSpec{}, err
	}

	rawWorkers, err := array(m, "workers")
	if err != nil {
		return AppSpec{}, err
	}
	workers, err := workersFromArray(rawWorkers)
	if err != nil {
		return AppSpec{}, err
	}
	rawSchedules, err := array(m, "schedules")
	if err != nil {
		return AppSpec{}, err
	}
	schedules, err := workerSchedulesFromArray(rawSchedules)
	if err != nil {
		return AppSpec{}, err
	}
	rawSubscriptions, err := array(m, "workerSubscriptions")
	if err != nil {
		return AppSpec{}, err
	}
	workerSubscriptions, err := workerSubscriptionsFromArray(rawSubscriptions)
	if err != nil {
		return AppSpec{}, err
	}
	return AppSpec{Type: appType, Native: native, NativeInstall: install, LaunchPermission: launchPermission, GuestAccess: guestAccess, Targets: targets, SingleInstance: singleInstance, Windows: windows, FileAssociations: associations, PickFileOnLaunch: pickFileOnLaunch, ServiceDependencies: dependencies, OAuthIntegrations: integrations, Workers: workers, Schedules: schedules, WorkerSubscriptions: workerSubscriptions}, nil
}

func serviceFromMap(m map[string]any) (ServiceSpec, error) {
	if err := keys(m, []string{"execution", "runtime", "entry", "container", "apiMethods", "serviceDependencies", "configuration", "secrets", "scope", "start", "restart", "memoryMb", "cpuMillis", "pidsLimit", "callbackTimeoutMs", "timers", "subscriptions", "workers", "schedules", "workerSubscriptions"}, []string{"runtime", "entry", "scope", "start", "restart"}); err != nil {
		return ServiceSpec{}, err
	}
	runtime, err := text(m, "runtime", true)
	if err != nil {
		return ServiceSpec{}, err
	}
	entry, err := text(m, "entry", true)
	if err != nil {
		return ServiceSpec{}, err
	}
	scope, err := text(m, "scope", true)
	if err != nil {
		return ServiceSpec{}, err
	}
	start, err := text(m, "start", true)
	if err != nil {
		return ServiceSpec{}, err
	}
	restart, err := text(m, "restart", true)
	if err != nil {
		return ServiceSpec{}, err
	}
	execution, err := text(m, "execution", false)
	if err != nil {
		return ServiceSpec{}, err
	}
	if execution == "" {
		execution = "callback"
	}
	containerRaw, err := object(m, "container", false)
	if err != nil {
		return ServiceSpec{}, err
	}
	var container *ServiceContainerSpec
	if _, exists := m["container"]; exists {
		parsed, parseErr := serviceContainerFromMap(containerRaw)
		if parseErr != nil {
			return ServiceSpec{}, parseErr
		}
		container = &parsed
	}
	rawAPIMethods, err := array(m, "apiMethods")
	if err != nil {
		return ServiceSpec{}, err
	}
	apiMethods := make([]ServiceAPIMethod, 0, len(rawAPIMethods))
	for i, item := range rawAPIMethods {
		obj, ok := item.(map[string]any)
		if !ok {
			return ServiceSpec{}, fmt.Errorf("apiMethods[%d] must be a map", i)
		}
		if err := keys(obj, []string{"id", "permission"}, []string{"id", "permission"}); err != nil {
			return ServiceSpec{}, fmt.Errorf("apiMethods[%d]: %w", i, err)
		}
		id, e := text(obj, "id", true)
		if e != nil {
			return ServiceSpec{}, e
		}
		permission, e := text(obj, "permission", true)
		if e != nil {
			return ServiceSpec{}, e
		}
		apiMethods = append(apiMethods, ServiceAPIMethod{ID: id, Permission: permission})
	}
	rawDependencies, err := array(m, "serviceDependencies")
	if err != nil {
		return ServiceSpec{}, err
	}
	dependencies, err := serviceDependenciesFromArray(rawDependencies, "service")
	if err != nil {
		return ServiceSpec{}, err
	}
	configurationRaw, err := array(m, "configuration")
	if err != nil {
		return ServiceSpec{}, err
	}
	configuration := make([]ServiceConfigField, 0, len(configurationRaw))
	for i, item := range configurationRaw {
		obj, ok := item.(map[string]any)
		if !ok {
			return ServiceSpec{}, fmt.Errorf("configuration[%d] must be a map", i)
		}
		if err := keys(obj, []string{"key", "type", "description", "required", "default", "enum", "maxLength"}, []string{"key", "type"}); err != nil {
			return ServiceSpec{}, fmt.Errorf("configuration[%d]: %w", i, err)
		}
		key, e := text(obj, "key", true)
		if e != nil {
			return ServiceSpec{}, e
		}
		typ, e := text(obj, "type", true)
		if e != nil {
			return ServiceSpec{}, e
		}
		description, e := text(obj, "description", false)
		if e != nil {
			return ServiceSpec{}, e
		}
		required, e := boolean(obj, "required", false)
		if e != nil {
			return ServiceSpec{}, e
		}
		enum, e := textArray(obj, "enum")
		if e != nil {
			return ServiceSpec{}, e
		}
		maxLength, e := unsigned(obj, "maxLength", false)
		if e != nil {
			return ServiceSpec{}, e
		}
		var defaultValue any
		if rawDefault, exists := obj["default"]; exists {
			if rawDefault == nil {
				return ServiceSpec{}, fmt.Errorf("configuration[%d].default must not be null", i)
			}
			defaultValue = rawDefault
		}
		configuration = append(configuration, ServiceConfigField{Key: key, Type: typ, Description: description, Required: required, Default: defaultValue, Enum: enum, MaxLength: maxLength})
	}
	secretsRaw, err := array(m, "secrets")
	if err != nil {
		return ServiceSpec{}, err
	}
	secrets := make([]ServiceSecret, 0, len(secretsRaw))
	for i, item := range secretsRaw {
		obj, ok := item.(map[string]any)
		if !ok {
			return ServiceSpec{}, fmt.Errorf("secrets[%d] must be a map", i)
		}
		if err := keys(obj, []string{"id", "description", "required"}, []string{"id"}); err != nil {
			return ServiceSpec{}, fmt.Errorf("secrets[%d]: %w", i, err)
		}
		id, e := text(obj, "id", true)
		if e != nil {
			return ServiceSpec{}, e
		}
		description, e := text(obj, "description", false)
		if e != nil {
			return ServiceSpec{}, e
		}
		required, e := boolean(obj, "required", false)
		if e != nil {
			return ServiceSpec{}, e
		}
		secrets = append(secrets, ServiceSecret{ID: id, Description: description, Required: required})
	}
	memory, err := unsigned(m, "memoryMb", false)
	if err != nil {
		return ServiceSpec{}, err
	}
	cpuMillis, err := unsigned(m, "cpuMillis", false)
	if err != nil {
		return ServiceSpec{}, err
	}
	pidsLimit, err := unsigned(m, "pidsLimit", false)
	if err != nil {
		return ServiceSpec{}, err
	}
	timeout, err := unsigned(m, "callbackTimeoutMs", false)
	if err != nil {
		return ServiceSpec{}, err
	}
	timersRaw, err := array(m, "timers")
	if err != nil {
		return ServiceSpec{}, err
	}
	timers := make([]ServiceTimer, 0, len(timersRaw))
	for i, item := range timersRaw {
		obj, ok := item.(map[string]any)
		if !ok {
			return ServiceSpec{}, fmt.Errorf("timers[%d] must be a map", i)
		}
		if err := keys(obj, []string{"id", "everyMs", "handler"}, []string{"id", "everyMs", "handler"}); err != nil {
			return ServiceSpec{}, err
		}
		id, e := text(obj, "id", true)
		if e != nil {
			return ServiceSpec{}, e
		}
		every, e := unsigned(obj, "everyMs", true)
		if e != nil {
			return ServiceSpec{}, e
		}
		handler, e := text(obj, "handler", true)
		if e != nil {
			return ServiceSpec{}, e
		}
		timers = append(timers, ServiceTimer{ID: id, EveryMs: every, Handler: handler})
	}
	subsRaw, err := array(m, "subscriptions")
	if err != nil {
		return ServiceSpec{}, err
	}
	subs := make([]ServiceSubscription, 0, len(subsRaw))
	for i, item := range subsRaw {
		obj, ok := item.(map[string]any)
		if !ok {
			return ServiceSpec{}, fmt.Errorf("subscriptions[%d] must be a map", i)
		}
		if err := keys(obj, []string{"event", "handler"}, []string{"event", "handler"}); err != nil {
			return ServiceSpec{}, err
		}
		event, e := text(obj, "event", true)
		if e != nil {
			return ServiceSpec{}, e
		}
		handler, e := text(obj, "handler", true)
		if e != nil {
			return ServiceSpec{}, e
		}
		subs = append(subs, ServiceSubscription{Event: event, Handler: handler})
	}
	workersRaw, err := array(m, "workers")
	if err != nil {
		return ServiceSpec{}, err
	}
	workers, err := workersFromArray(workersRaw)
	if err != nil {
		return ServiceSpec{}, err
	}
	rawSchedules, err := array(m, "schedules")
	if err != nil {
		return ServiceSpec{}, err
	}
	schedules, err := workerSchedulesFromArray(rawSchedules)
	if err != nil {
		return ServiceSpec{}, err
	}
	rawWorkerSubs, err := array(m, "workerSubscriptions")
	if err != nil {
		return ServiceSpec{}, err
	}
	workerSubscriptions, err := workerSubscriptionsFromArray(rawWorkerSubs)
	if err != nil {
		return ServiceSpec{}, err
	}
	return ServiceSpec{Execution: execution, Runtime: runtime, Entry: entry, Container: container, APIMethods: apiMethods, ServiceDependencies: dependencies, Configuration: configuration, Secrets: secrets, Scope: scope, Start: start, Restart: restart, MemoryMB: memory, CPUMillis: cpuMillis, PIDsLimit: pidsLimit, CallbackTimeoutMs: timeout, Timers: timers, Subscriptions: subs, Workers: workers, Schedules: schedules, WorkerSubscriptions: workerSubscriptions}, nil
}

func serviceContainerFromMap(m map[string]any) (ServiceContainerSpec, error) {
	if err := keys(m, []string{"protocol", "networkPolicy", "apiPort", "files", "args", "healthcheck"}, []string{"protocol", "networkPolicy", "files", "healthcheck"}); err != nil {
		return ServiceContainerSpec{}, err
	}
	protocol, err := text(m, "protocol", true)
	if err != nil {
		return ServiceContainerSpec{}, err
	}
	networkPolicy, err := text(m, "networkPolicy", true)
	if err != nil {
		return ServiceContainerSpec{}, err
	}
	apiPort, err := unsigned(m, "apiPort", false)
	if err != nil {
		return ServiceContainerSpec{}, err
	}
	filesRaw, err := array(m, "files")
	if err != nil {
		return ServiceContainerSpec{}, err
	}
	files := make([]ServiceContainerFile, 0, len(filesRaw))
	for i, item := range filesRaw {
		obj, ok := item.(map[string]any)
		if !ok {
			return ServiceContainerSpec{}, fmt.Errorf("container.files[%d] must be a map", i)
		}
		if err := keys(obj, []string{"resource", "path", "executable"}, []string{"resource", "path"}); err != nil {
			return ServiceContainerSpec{}, err
		}
		resource, e := text(obj, "resource", true)
		if e != nil {
			return ServiceContainerSpec{}, e
		}
		filePath, e := text(obj, "path", true)
		if e != nil {
			return ServiceContainerSpec{}, e
		}
		executable, e := boolean(obj, "executable", false)
		if e != nil {
			return ServiceContainerSpec{}, e
		}
		files = append(files, ServiceContainerFile{Resource: resource, Path: filePath, Executable: executable})
	}
	args, err := textArray(m, "args")
	if err != nil {
		return ServiceContainerSpec{}, err
	}
	healthRaw, err := object(m, "healthcheck", true)
	if err != nil {
		return ServiceContainerSpec{}, err
	}
	if err := keys(healthRaw, []string{"kind", "intervalMs", "timeoutMs", "retries"}, []string{"kind", "intervalMs", "timeoutMs", "retries"}); err != nil {
		return ServiceContainerSpec{}, err
	}
	kind, err := text(healthRaw, "kind", true)
	if err != nil {
		return ServiceContainerSpec{}, err
	}
	interval, err := unsigned(healthRaw, "intervalMs", true)
	if err != nil {
		return ServiceContainerSpec{}, err
	}
	timeout, err := unsigned(healthRaw, "timeoutMs", true)
	if err != nil {
		return ServiceContainerSpec{}, err
	}
	retries, err := unsigned(healthRaw, "retries", true)
	if err != nil {
		return ServiceContainerSpec{}, err
	}
	return ServiceContainerSpec{Protocol: protocol, NetworkPolicy: networkPolicy, APIPort: apiPort, Files: files, Args: args, Healthcheck: &ServiceHealthcheck{Kind: kind, IntervalMs: interval, TimeoutMs: timeout, Retries: retries}}, nil
}

func addonFromMap(m map[string]any) (AddonSpec, error) {
	if err := keys(m, []string{"runtime", "entry", "protocol", "memoryMb", "timeoutMs", "commands", "apis", "subscriptions", "workers", "schedules", "workerSubscriptions"}, []string{"runtime", "entry", "protocol"}); err != nil {
		return AddonSpec{}, err
	}
	runtime, err := text(m, "runtime", true)
	if err != nil {
		return AddonSpec{}, err
	}
	entry, err := text(m, "entry", true)
	if err != nil {
		return AddonSpec{}, err
	}
	protocol, err := text(m, "protocol", true)
	if err != nil {
		return AddonSpec{}, err
	}
	memory, err := unsigned(m, "memoryMb", false)
	if err != nil {
		return AddonSpec{}, err
	}
	timeout, err := unsigned(m, "timeoutMs", false)
	if err != nil {
		return AddonSpec{}, err
	}
	commandsRaw, err := array(m, "commands")
	if err != nil {
		return AddonSpec{}, err
	}
	commands := make([]AddonCommand, 0, len(commandsRaw))
	for i, item := range commandsRaw {
		obj, ok := item.(map[string]any)
		if !ok {
			return AddonSpec{}, fmt.Errorf("commands[%d] must be a map", i)
		}
		if err := keys(obj, []string{"id", "handler", "permission"}, []string{"id", "handler"}); err != nil {
			return AddonSpec{}, err
		}
		id, e := text(obj, "id", true)
		if e != nil {
			return AddonSpec{}, e
		}
		handler, e := text(obj, "handler", true)
		if e != nil {
			return AddonSpec{}, e
		}
		permission, e := text(obj, "permission", false)
		if e != nil {
			return AddonSpec{}, e
		}
		commands = append(commands, AddonCommand{ID: id, Handler: handler, Permission: permission})
	}
	apisRaw, err := array(m, "apis")
	if err != nil {
		return AddonSpec{}, err
	}
	apis := make([]AddonAPI, 0, len(apisRaw))
	for i, item := range apisRaw {
		obj, ok := item.(map[string]any)
		if !ok {
			return AddonSpec{}, fmt.Errorf("apis[%d] must be a map", i)
		}
		if err := keys(obj, []string{"id", "handler", "permission"}, []string{"id", "handler"}); err != nil {
			return AddonSpec{}, err
		}
		id, e := text(obj, "id", true)
		if e != nil {
			return AddonSpec{}, e
		}
		handler, e := text(obj, "handler", true)
		if e != nil {
			return AddonSpec{}, e
		}
		permission, e := text(obj, "permission", false)
		if e != nil {
			return AddonSpec{}, e
		}
		apis = append(apis, AddonAPI{ID: id, Handler: handler, Permission: permission})
	}
	subsRaw, err := array(m, "subscriptions")
	if err != nil {
		return AddonSpec{}, err
	}
	subs := make([]AddonSubscription, 0, len(subsRaw))
	for i, item := range subsRaw {
		obj, ok := item.(map[string]any)
		if !ok {
			return AddonSpec{}, fmt.Errorf("subscriptions[%d] must be a map", i)
		}
		if err := keys(obj, []string{"event", "handler"}, []string{"event", "handler"}); err != nil {
			return AddonSpec{}, err
		}
		event, e := text(obj, "event", true)
		if e != nil {
			return AddonSpec{}, e
		}
		handler, e := text(obj, "handler", true)
		if e != nil {
			return AddonSpec{}, e
		}
		subs = append(subs, AddonSubscription{Event: event, Handler: handler})
	}
	workersRaw, err := array(m, "workers")
	if err != nil {
		return AddonSpec{}, err
	}
	workers, err := workersFromArray(workersRaw)
	if err != nil {
		return AddonSpec{}, err
	}
	rawSchedules, err := array(m, "schedules")
	if err != nil {
		return AddonSpec{}, err
	}
	schedules, err := workerSchedulesFromArray(rawSchedules)
	if err != nil {
		return AddonSpec{}, err
	}
	rawWorkerSubs, err := array(m, "workerSubscriptions")
	if err != nil {
		return AddonSpec{}, err
	}
	workerSubscriptions, err := workerSubscriptionsFromArray(rawWorkerSubs)
	if err != nil {
		return AddonSpec{}, err
	}
	return AddonSpec{Runtime: runtime, Entry: entry, Protocol: protocol, MemoryMB: memory, TimeoutMs: timeout, Commands: commands, APIs: apis, Subscriptions: subs, Workers: workers, Schedules: schedules, WorkerSubscriptions: workerSubscriptions}, nil
}

func bundleFromMap(m map[string]any) (BundleSpec, error) {
	if err := keys(m, []string{"components"}, []string{"components"}); err != nil {
		return BundleSpec{}, err
	}
	raw, err := array(m, "components")
	if err != nil {
		return BundleSpec{}, err
	}
	components := make([]EmbeddedComponent, 0, len(raw))
	for i, item := range raw {
		obj, ok := item.(map[string]any)
		if !ok {
			return BundleSpec{}, fmt.Errorf("components[%d] must be a map", i)
		}
		if err := keys(obj, []string{"kind", "id", "sha256", "artifact"}, []string{"kind", "id", "sha256", "artifact"}); err != nil {
			return BundleSpec{}, err
		}
		kind, e := text(obj, "kind", true)
		if e != nil {
			return BundleSpec{}, e
		}
		id, e := text(obj, "id", true)
		if e != nil {
			return BundleSpec{}, e
		}
		hash, e := bytesValue(obj, "sha256", true)
		if e != nil {
			return BundleSpec{}, e
		}
		artifact, e := bytesValue(obj, "artifact", true)
		if e != nil {
			return BundleSpec{}, e
		}
		components = append(components, EmbeddedComponent{Kind: kind, ID: id, SHA256: hash, Artifact: artifact})
	}
	return BundleSpec{Components: components}, nil
}

func signatureFromMap(m map[string]any) (Signature, error) {
	if err := keys(m, []string{"algorithm", "keyId", "publicKey", "value"}, []string{"algorithm", "publicKey", "value"}); err != nil {
		return Signature{}, err
	}
	algorithm, err := text(m, "algorithm", true)
	if err != nil {
		return Signature{}, err
	}
	key, err := text(m, "keyId", false)
	if err != nil {
		return Signature{}, err
	}
	pub, err := bytesValue(m, "publicKey", true)
	if err != nil {
		return Signature{}, err
	}
	value, err := bytesValue(m, "value", true)
	if err != nil {
		return Signature{}, err
	}
	return Signature{Algorithm: algorithm, KeyID: key, PublicKey: pub, Value: value}, nil
}

func keys(m map[string]any, allowed, required []string) error {
	allowedSet := map[string]bool{}
	for _, key := range allowed {
		allowedSet[key] = true
	}
	for key := range m {
		if !allowedSet[key] {
			return fmt.Errorf("unknown field %q", key)
		}
	}
	for _, key := range required {
		if _, ok := m[key]; !ok {
			return fmt.Errorf("required field %q is missing", key)
		}
	}
	return nil
}
func text(m map[string]any, key string, required bool) (string, error) {
	raw, ok := m[key]
	if !ok {
		if required {
			return "", fmt.Errorf("required field %q is missing", key)
		}
		return "", nil
	}
	value, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("field %q must be text", key)
	}
	return value, nil
}
func bytesValue(m map[string]any, key string, required bool) ([]byte, error) {
	raw, ok := m[key]
	if !ok {
		if required {
			return nil, fmt.Errorf("required field %q is missing", key)
		}
		return nil, nil
	}
	value, ok := raw.([]byte)
	if !ok {
		return nil, fmt.Errorf("field %q must be bytes", key)
	}
	return value, nil
}
func object(m map[string]any, key string, required bool) (map[string]any, error) {
	raw, ok := m[key]
	if !ok {
		if required {
			return nil, fmt.Errorf("required field %q is missing", key)
		}
		return map[string]any{}, nil
	}
	value, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("field %q must be a map", key)
	}
	return value, nil
}
func array(m map[string]any, key string) ([]any, error) {
	raw, ok := m[key]
	if !ok {
		return nil, nil
	}
	value, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("field %q must be an array", key)
	}
	return value, nil
}
func unsigned(m map[string]any, key string, required bool) (uint64, error) {
	raw, ok := m[key]
	if !ok {
		if required {
			return 0, fmt.Errorf("required field %q is missing", key)
		}
		return 0, nil
	}
	value, ok := raw.(uint64)
	if !ok {
		return 0, fmt.Errorf("field %q must be an unsigned integer", key)
	}
	return value, nil
}
func signed(m map[string]any, key string, required bool) (int64, error) {
	raw, ok := m[key]
	if !ok {
		if required {
			return 0, fmt.Errorf("required field %q is missing", key)
		}
		return 0, nil
	}
	switch value := raw.(type) {
	case int64:
		return value, nil
	case uint64:
		if value > uint64(^uint64(0)>>1) {
			return 0, fmt.Errorf("field %q exceeds int64", key)
		}
		return int64(value), nil
	default:
		return 0, fmt.Errorf("field %q must be an integer", key)
	}
}
func boolean(m map[string]any, key string, required bool) (bool, error) {
	raw, ok := m[key]
	if !ok {
		if required {
			return false, fmt.Errorf("required field %q is missing", key)
		}
		return false, nil
	}
	value, ok := raw.(bool)
	if !ok {
		return false, fmt.Errorf("field %q must be boolean", key)
	}
	return value, nil
}
func textArray(m map[string]any, key string) ([]string, error) {
	raw, err := array(m, key)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(raw))
	for i, item := range raw {
		value, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("field %q[%d] must be text", key, i)
		}
		out = append(out, value)
	}
	return out, nil
}
func stringsToAny(values []string) []any {
	out := make([]any, 0, len(values))
	for _, value := range values {
		out = append(out, value)
	}
	return out
}
