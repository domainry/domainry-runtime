package runtime

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	actioncontract "github.com/domainry/domainry-foundation/action"
	"github.com/domainry/domainry-foundation/requestcontext"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	actionservice "github.com/domainry/domainry-runtime/runtime/domain/action/service"
	appschemamodel "github.com/domainry/domainry-runtime/runtime/domain/appschema/model"
	endpointmodel "github.com/domainry/domainry-runtime/runtime/domain/endpoint/model"
	operationsprojection "github.com/domainry/domainry-runtime/runtime/domain/operations/projection"
	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
	persistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/sqlite"
)

// reconcileRuntimeIdentityAuthorization registers the Runtime application and
// submits one complete PermissionDefinition snapshot per canonical Action
// owner. Object fields, references and facts stay in Runtime metadata and are
// intentionally absent from the Identity contract.
func reconcileRuntimeIdentityAuthorization(ctx context.Context, binding identitysdk.Binding, snapshot appschemamodel.ApplicationSchemaSnapshot, moduleActions []actioncontract.ActionDefinition, previousRegistry *actioncontract.Registry, roles []projectmodel.Role, tenantID, applicationKey string, redirectURLs []string, selected ...persistence.RuntimeSchemaCapabilities) (*actioncontract.Registry, error) {
	registry, err := runtimeAuthorizationActionRegistry(snapshot, applicationKey, moduleActions, selected...)
	if err != nil {
		return nil, err
	}
	if err := validateRuntimeAuthorizationReferences(snapshot, roles, registry); err != nil {
		return nil, err
	}
	if binding == nil {
		return registry, nil
	}
	application := identitysdk.ApplicationRef{
		TenantID:       identitysdk.TenantID(strings.TrimSpace(tenantID)),
		ApplicationKey: identitysdk.ApplicationKey(strings.TrimSpace(applicationKey)),
	}
	// A global SaaS Identity binding resolves its tenant from request context.
	// Runtime bootstrap is not entered through HTTP middleware, so scope the
	// registration and permission-catalog calls explicitly before using the
	// binding. Without this, the remote SDK omits X-Domainry-Tenant-ID and
	// Identity correctly rejects the service credential as unscoped.
	ctx = requestcontext.WithTenantID(ctx, strings.TrimSpace(tenantID))
	if _, err := binding.Applications().Register(ctx, identitysdk.ApplicationRegistration{Application: application, RedirectURLs: append([]string(nil), redirectURLs...)}); err != nil {
		return nil, fmt.Errorf("register Runtime Identity application: %w", err)
	}
	if err := reconcileRuntimePermissionRegistries(ctx, binding.Permissions(), previousRegistry, registry); err != nil {
		return nil, err
	}
	return registry, nil
}

// validateRuntimeAuthorizationReferences runs only after the complete Runtime
// Action registry has been assembled. At this point application metadata,
// embedded modules and HTTP endpoint adapters are all present, so the Runtime
// can reject orphan grants without asking the Blueprint model to duplicate a
// Permission resource catalog it cannot know completely.
func validateRuntimeAuthorizationReferences(snapshot appschemamodel.ApplicationSchemaSnapshot, roles []projectmodel.Role, registry *actioncontract.Registry) error {
	known := map[string]bool{}
	if registry != nil {
		for _, permission := range registry.PermissionDefinitions() {
			known[strings.TrimSpace(permission.Key)] = true
		}
	}
	type permissionReference struct {
		path, key, sourceKind string
	}
	references := []permissionReference{}
	for roleIndex, role := range roles {
		for permissionIndex, permission := range role.Permissions {
			references = append(references, permissionReference{path: fmt.Sprintf("roles[%d].permissions[%d].permission_key", roleIndex, permissionIndex), key: permission.PermissionKey, sourceKind: "role"})
		}
	}
	for reportIndex, report := range snapshot.Reports {
		for permissionIndex, permission := range report.RequiredPermissions {
			references = append(references, permissionReference{path: fmt.Sprintf("reports[%d].required_permissions[%d]", reportIndex, permissionIndex), key: permission, sourceKind: "report"})
		}
	}
	for entrypointIndex, entrypoint := range snapshot.AgentEntrypoints {
		for permissionIndex, permission := range entrypoint.RequiredPermissions {
			references = append(references, permissionReference{path: fmt.Sprintf("agent_entrypoints[%d].required_permissions[%d]", entrypointIndex, permissionIndex), key: permission, sourceKind: "agent_entrypoint"})
		}
	}
	for bindingIndex, profile := range snapshot.IdentityProfileExtensions {
		for permissionIndex, permission := range profile.RequiredPermissions {
			references = append(references, permissionReference{path: fmt.Sprintf("identity_profile_extensions[%d].required_permissions[%d]", bindingIndex, permissionIndex), key: permission, sourceKind: "identity_profile_extension"})
		}
	}
	unknown := []AuthorizationReferenceDiagnostic{}
	for _, reference := range references {
		key := strings.TrimSpace(reference.key)
		if key == "" || !known[key] {
			unknown = append(unknown, AuthorizationReferenceDiagnostic{Code: "runtime.authorization.permission_unknown", Path: reference.path, PermissionKey: key, SourceKind: reference.sourceKind})
		}
	}
	if len(unknown) == 0 {
		return nil
	}
	sort.Slice(unknown, func(i, j int) bool {
		if unknown[i].Path != unknown[j].Path {
			return unknown[i].Path < unknown[j].Path
		}
		return unknown[i].PermissionKey < unknown[j].PermissionKey
	})
	return &AuthorizationReferenceError{Diagnostics: unknown, KnownPermissionCount: len(known)}
}

type AuthorizationReferenceDiagnostic struct {
	Code          string `json:"code"`
	Path          string `json:"path"`
	PermissionKey string `json:"permission_key"`
	SourceKind    string `json:"source_kind"`
}

type AuthorizationReferenceError struct {
	Diagnostics          []AuthorizationReferenceDiagnostic `json:"diagnostics"`
	KnownPermissionCount int                                `json:"known_permission_count"`
}

func (e *AuthorizationReferenceError) Error() string {
	unknown := make([]string, 0, len(e.Diagnostics))
	for _, diagnostic := range e.Diagnostics {
		unknown = append(unknown, fmt.Sprintf("%s=%q", diagnostic.Path, diagnostic.PermissionKey))
	}
	return "Runtime authorization references unknown generated permissions: " + strings.Join(unknown, ", ")
}

func (e *AuthorizationReferenceError) Diagnostic() map[string]any {
	return map[string]any{
		"contract_version":       "domainry-runtime-authorization-diagnostic-v1",
		"code":                   "runtime.authorization.references_invalid",
		"known_permission_count": e.KnownPermissionCount,
		"diagnostics":            append([]AuthorizationReferenceDiagnostic(nil), e.Diagnostics...),
	}
}

func reconcileRuntimePermissionRegistries(ctx context.Context, permissions identitysdk.PermissionRegistry, previousRegistry, nextRegistry *actioncontract.Registry) error {
	if permissions == nil {
		return errors.New("Runtime Identity permission registry is unavailable")
	}
	snapshotReader, ok := permissions.(identitysdk.PermissionSnapshotReader)
	if !ok {
		return errors.New("Runtime Identity permission snapshot reader is unavailable")
	}
	nextDefinitionsByOwner := runtimePermissionDefinitionsByOwner(nextRegistry)
	previousOwners := runtimePermissionDefinitionsByOwner(previousRegistry)
	owners := make([]string, 0, len(nextDefinitionsByOwner))
	for owner := range nextDefinitionsByOwner {
		owners = append(owners, owner)
	}
	for owner := range previousOwners {
		if _, retained := nextDefinitionsByOwner[owner]; !retained {
			owners = append(owners, owner)
			nextDefinitionsByOwner[owner] = []identitysdk.PermissionDefinition{}
		}
	}
	sort.Strings(owners)
	previousDefinitionsByOwner := make(map[string][]identitysdk.PermissionDefinition, len(owners))
	// Prepare every owner before the first write. A malformed later
	// definition must not leave earlier owners partially updated.
	requests := make([]identitysdk.PermissionReconcileRequest, 0, len(owners))
	for _, owner := range owners {
		request := identitysdk.PermissionSourceSnapshotRequest{SourceOwner: owner}
		snapshot, err := snapshotReader.CurrentSourceSnapshot(ctx, request)
		if err != nil {
			return fmt.Errorf("read current Runtime Identity permissions for %q: %w", owner, err)
		}
		if err := snapshot.ValidateFor(request); err != nil {
			return fmt.Errorf("validate current Runtime Identity permissions for %q: %w", owner, err)
		}
		forward, err := identitysdk.NewPermissionReconcileRequest(owner, snapshot.SnapshotHash, nextDefinitionsByOwner[owner])
		if err != nil {
			return fmt.Errorf("build Runtime Identity permission snapshot for %q: %w", owner, err)
		}
		previousDefinitionsByOwner[owner] = append([]identitysdk.PermissionDefinition(nil), snapshot.Definitions...)
		requests = append(requests, forward)
	}
	applied := make([]identitysdk.PermissionReconcileRequest, 0, len(requests))
	for _, request := range requests {
		receipt, err := writePermissionSnapshot(ctx, permissions, request)
		if err != nil {
			forwardErr := fmt.Errorf("reconcile Runtime Identity permissions for %q: %w", request.SourceOwner, err)
			return errors.Join(forwardErr, compensateRuntimePermissionReconcileBounded(ctx, permissions, previousDefinitionsByOwner, applied))
		}
		receiptErr := receipt.ValidateFor(request)
		// Identity can acknowledge an already-applied snapshot after a
		// concurrent publisher won the CAS. Never undo that publisher's work.
		if request.SnapshotHash != request.PreviousSnapshotHash && (receiptErr != nil || receipt.PreviousSnapshotHash != request.SnapshotHash) {
			applied = append(applied, request)
		}
		if receiptErr != nil {
			forwardErr := fmt.Errorf("validate Runtime Identity permission receipt for %q: %w", request.SourceOwner, receiptErr)
			return errors.Join(forwardErr, compensateRuntimePermissionReconcileBounded(ctx, permissions, previousDefinitionsByOwner, applied))
		}
	}
	return nil
}

// SQLite can reject a deferred transaction upgrading its read snapshot to
// a writer while another embedded module is committing. Each SDK call owns
// its transaction. Retry only this immutable CAS, never the whole publication
// or an updated baseline that could overwrite a competing publisher.
func writePermissionSnapshot(ctx context.Context, permissions identitysdk.PermissionRegistry, request identitysdk.PermissionReconcileRequest) (identitysdk.PermissionReconcileReceipt, error) {
	const maxAttempts = 5
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return identitysdk.PermissionReconcileReceipt{}, err
		}
		receipt, err := permissions.Reconcile(ctx, request)
		if err == nil || attempt >= maxAttempts || !sqlite.IsBusy(err) {
			return receipt, err
		}
		select {
		case <-ctx.Done():
			return identitysdk.PermissionReconcileReceipt{}, ctx.Err()
		case <-time.After(time.Duration(attempt) * 5 * time.Millisecond):
		}
	}
}

func compensateRuntimePermissionReconcileBounded(ctx context.Context, permissions identitysdk.PermissionRegistry, previousDefinitionsByOwner map[string][]identitysdk.PermissionDefinition, applied []identitysdk.PermissionReconcileRequest) error {
	compensationCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return compensateRuntimePermissionReconcile(compensationCtx, permissions, previousDefinitionsByOwner, applied)
}

func compensateRuntimePermissionReconcile(ctx context.Context, permissions identitysdk.PermissionRegistry, previousDefinitionsByOwner map[string][]identitysdk.PermissionDefinition, applied []identitysdk.PermissionReconcileRequest) error {
	var result error
	for index := len(applied) - 1; index >= 0; index-- {
		forward := applied[index]
		rollback, err := identitysdk.NewPermissionReconcileRequest(forward.SourceOwner, forward.SnapshotHash, previousDefinitionsByOwner[forward.SourceOwner])
		if err != nil {
			result = errors.Join(result, fmt.Errorf("build Runtime Identity permission compensation for %q: %w", forward.SourceOwner, err))
			continue
		}
		receipt, err := writePermissionSnapshot(ctx, permissions, rollback)
		if err != nil {
			result = errors.Join(result, fmt.Errorf("compensate Runtime Identity permissions for %q: %w", forward.SourceOwner, err))
			continue
		}
		if err := receipt.ValidateFor(rollback); err != nil {
			result = errors.Join(result, fmt.Errorf("validate Runtime Identity permission compensation for %q: %w", forward.SourceOwner, err))
		}
	}
	return result
}

func runtimePermissionDefinitionsByOwner(registry *actioncontract.Registry) map[string][]identitysdk.PermissionDefinition {
	result := map[string][]identitysdk.PermissionDefinition{}
	if registry == nil {
		return result
	}
	for _, definition := range registry.Definitions() {
		if definition.Permission == nil {
			continue
		}
		permission := definition.Permission
		owner := strings.TrimSpace(permission.Owner)
		result[owner] = append(result[owner], identitysdk.PermissionDefinition{
			PermissionKey: permission.Key, ModuleKey: permission.ModuleKey, GroupKey: permission.GroupKey,
			ResourceKey: permission.ResourceKey, OperationKey: permission.OperationKey,
			Label: permission.Label, Description: permission.Description, Category: permission.Category,
			SourceKind: definition.SourceKind, GrantMode: string(permission.GrantMode), ScopeKind: string(permission.ScopeKind),
			ObjectKey: permission.ObjectKey, DefaultLocale: permission.DefaultLocale, I18n: runtimePermissionTextToSDK(permission.I18n),
		})
	}
	return result
}

func runtimePermissionTextToSDK(source actioncontract.PermissionLocalizedText) identitysdk.PermissionLocalizedText {
	result := make(identitysdk.PermissionLocalizedText, len(source))
	for locale, text := range source {
		result[locale] = identitysdk.PermissionText{
			ModuleLabel: text.ModuleLabel, GroupLabel: text.GroupLabel, ResourceLabel: text.ResourceLabel,
			OperationLabel: text.OperationLabel, Label: text.Label, Description: text.Description,
		}
	}
	return result
}

// runtimeAuthorizationRegistrySnapshot atomically publishes only frozen
// registries. Candidate registries remain private until Identity reconcile has
// acknowledged their PermissionDefinition snapshots.
type runtimeAuthorizationRegistrySnapshot struct {
	current atomic.Pointer[actioncontract.Registry]
}

func (snapshot *runtimeAuthorizationRegistrySnapshot) Store(registry *actioncontract.Registry) {
	if snapshot == nil || registry == nil || !registry.Frozen() {
		return
	}
	snapshot.current.Store(registry)
}

func (snapshot *runtimeAuthorizationRegistrySnapshot) Load() *actioncontract.Registry {
	if snapshot == nil {
		return nil
	}
	return snapshot.current.Load()
}

func (snapshot *runtimeAuthorizationRegistrySnapshot) QueryPermissionUsages(ctx context.Context, request actioncontract.PermissionUsageRequest) (actioncontract.PermissionUsageSnapshot, error) {
	registry := snapshot.Load()
	if registry == nil {
		return actioncontract.PermissionUsageSnapshot{}, errors.New("Runtime authorization Action registry is unavailable")
	}
	return registry.QueryPermissionUsages(ctx, request)
}

var _ actioncontract.PermissionUsageProvider = (*runtimeAuthorizationRegistrySnapshot)(nil)

func runtimeAuthorizationActionRegistry(snapshot appschemamodel.ApplicationSchemaSnapshot, applicationKey string, moduleActions []actioncontract.ActionDefinition, selected ...persistence.RuntimeSchemaCapabilities) (*actioncontract.Registry, error) {
	capabilities := selectedRuntimeSchemaCapabilities(selected)
	endpointContracts := runtimeEndpointContractsForCapabilities(capabilities)
	operationsActions, err := operationsprojection.OperationsAuthorizationActions()
	if err != nil {
		return nil, err
	}
	contributed := make([]actioncontract.ActionDefinition, 0, len(moduleActions)+len(runtimeModuleInventoryActions(applicationKey, capabilities))+len(operationsActions))
	for index := range moduleActions {
		if !runtimeActionSelected(moduleActions[index].Key, capabilities) {
			continue
		}
		contributed = append(contributed, actioncontract.CloneDefinition(moduleActions[index]))
	}
	contributed = append(contributed, runtimeModuleInventoryActions(applicationKey, capabilities)...)
	for index := range operationsActions {
		if runtimeActionSelected(operationsActions[index].Key, capabilities) {
			contributed = append(contributed, operationsActions[index])
		}
	}
	knownActionKeys := make(map[string]bool, len(contributed)+len(endpointContracts))
	for _, action := range contributed {
		knownActionKeys[action.Key] = true
	}
	for _, endpoint := range endpointContracts {
		knownActionKeys[endpoint.ActionKey] = true
	}
	nonHTTPBindings := operationsprojection.OperationsAuthorizationBindings()
	for actionKey := range nonHTTPBindings {
		if !knownActionKeys[actionKey] {
			delete(nonHTTPBindings, actionKey)
		}
	}
	return actionservice.BuildAuthorizationRegistry(actionservice.AuthorizationRegistryInput{
		Snapshot: snapshot, ApplicationKey: applicationKey, ContributedActions: contributed, EndpointContracts: endpointContracts,
		NonHTTPBindings: nonHTTPBindings,
	})
}

func runtimeEndpointContractsForCapabilities(capabilities persistence.RuntimeSchemaCapabilities) map[string]endpointmodel.RuntimeEndpointContractV1 {
	contracts := make(map[string]endpointmodel.RuntimeEndpointContractV1, len(endpointmodel.CompiledEndpointContracts))
	for identity, contract := range endpointmodel.CompiledEndpointContracts {
		if !runtimeActionSelected(contract.ActionKey, capabilities) {
			continue
		}
		switch strings.TrimSpace(contract.SourceOwner) {
		case "workflows":
			if !capabilities.Workflow {
				continue
			}
		case "automation":
			if !capabilities.Automation {
				continue
			}
		case "uploads":
			if !capabilities.Uploads {
				continue
			}
		}
		contracts[identity] = contract
	}
	return contracts
}

func runtimeActionSelected(actionKey string, capabilities persistence.RuntimeSchemaCapabilities) bool {
	actionKey = strings.TrimSpace(actionKey)
	switch {
	case strings.HasPrefix(actionKey, "runtime.workflows."):
		return capabilities.Workflow
	case strings.HasPrefix(actionKey, "runtime.automation."):
		return capabilities.Automation
	case strings.HasPrefix(actionKey, "runtime.uploads."), actionKey == "runtime.public_resources.files.read":
		return capabilities.Uploads
	case strings.HasPrefix(actionKey, "lifecycle."), actionKey == "runtime.operations.run_lifecycle_cleanup_job":
		return capabilities.Lifecycle
	default:
		return true
	}
}
