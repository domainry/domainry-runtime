package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	auditcontract "github.com/domainry/domainry-audit-sdk/contract"
	monitoringsdk "github.com/domainry/domainry-monitoring-sdk"
	monitoringcontract "github.com/domainry/domainry-monitoring-sdk/contract"
	"github.com/domainry/domainry-monitoring-sdk/modulehost"
)

const runtimeMonitoringOwner = "runtime"

type monitoringModuleHost struct {
	identity        monitoringcontract.Identity
	providers       []modulehost.Provider
	detailResolvers map[string]modulehost.TraceDetailResolver
	audit           auditcontract.Appender
}

// monitoringProviderBinding avoids a Descriptor method collision between a
// module SDK Binding and Monitoring's Provider contract. Every embedded
// module exposes its source-owned provider through this narrow bridge; Runtime
// only owns registration and never reaches into module implementation state.
type monitoringProviderBinding interface {
	MonitoringProvider() modulehost.Provider
}

func monitoringProvidersFrom(bindings ...any) []modulehost.Provider {
	providers := make([]modulehost.Provider, 0, len(bindings))
	for _, binding := range bindings {
		providerBinding, available := binding.(monitoringProviderBinding)
		if !available {
			continue
		}
		if provider := providerBinding.MonitoringProvider(); provider != nil {
			providers = append(providers, provider)
		}
	}
	return providers
}

func newMonitoringModuleHost(sources *runtimeMonitoringSources, projectKey, schemaVersion string, audit auditcontract.Appender, providers ...modulehost.Provider) monitoringModuleHost {
	host, err := newMonitoringModuleHostWithResolvers(sources, projectKey, schemaVersion, audit, nil, providers...)
	if err != nil {
		panic(err)
	}
	return host
}

func newMonitoringModuleHostWithResolvers(sources *runtimeMonitoringSources, projectKey, schemaVersion string, audit auditcontract.Appender, resolvers map[string]modulehost.TraceDetailResolver, providers ...modulehost.Provider) (monitoringModuleHost, error) {
	registered := make([]modulehost.Provider, 0, len(providers)+1)
	registered = append(registered, newRuntimeMonitoringProvider(sources))
	registered = append(registered, providers...)
	ownerResolvers := make(map[string]modulehost.TraceDetailResolver, len(resolvers))
	for owner, resolver := range resolvers {
		owner = strings.TrimSpace(owner)
		descriptor := monitoringcontract.SealOwnerDescriptor(monitoringcontract.OwnerDescriptor{Owner: owner, Module: owner, Service: "domainry-runtime", Topology: "module", FreshnessSeconds: 60})
		if resolver == nil || descriptor.Validate() != nil {
			return monitoringModuleHost{}, fmt.Errorf("Monitoring external trace detail resolver %q is invalid", owner)
		}
		for _, provider := range registered {
			if provider != nil && provider.Descriptor().Owner == owner {
				return monitoringModuleHost{}, fmt.Errorf("Monitoring external trace detail resolver %q shadows a local Owner", owner)
			}
		}
		ownerResolvers[owner] = resolver
	}
	return monitoringModuleHost{
		identity:  monitoringcontract.Identity{ServiceName: "domainry-runtime", TemplateID: projectKey, TemplateVersion: schemaVersion},
		providers: registered, detailResolvers: ownerResolvers, audit: audit,
	}, nil
}

func (host monitoringModuleHost) Identity() monitoringcontract.Identity { return host.identity }

func (host monitoringModuleHost) Providers() []modulehost.Provider {
	return append([]modulehost.Provider(nil), host.providers...)
}

// ResolveTraceDetail preserves the source-ownership boundary: Runtime routes a
// bounded selector to the matching Owner, validates the Owner-redacted
// response, then durably records the view before returning any content.
func (host monitoringModuleHost) ResolveTraceDetail(ctx context.Context, request monitoringcontract.TraceDetailRequest, principal monitoringcontract.TraceDetailPrincipal) (monitoringcontract.TraceDetail, error) {
	if err := request.Validate(); err != nil {
		return monitoringcontract.TraceDetail{}, monitoringcontract.NewTraceDetailError(monitoringcontract.TraceDetailErrorInvalid, err)
	}
	if err := principal.Validate(); err != nil {
		return monitoringcontract.TraceDetail{}, monitoringcontract.NewTraceDetailError(monitoringcontract.TraceDetailErrorDenied, err)
	}
	var owner modulehost.Provider
	for _, provider := range host.providers {
		if provider != nil && provider.Descriptor().Owner == request.Owner {
			owner = provider
			break
		}
	}
	var resolver modulehost.TraceDetailResolver
	if owner != nil {
		resolver, _ = owner.(modulehost.TraceDetailResolver)
		if resolver == nil {
			return monitoringcontract.TraceDetail{}, monitoringcontract.NewTraceDetailError(monitoringcontract.TraceDetailErrorUnavailable, nil)
		}
	} else {
		resolver = host.detailResolvers[request.Owner]
		if resolver == nil {
			return monitoringcontract.TraceDetail{}, monitoringcontract.NewTraceDetailError(monitoringcontract.TraceDetailErrorNotFound, nil)
		}
	}
	detail, err := safelyResolveTraceDetail(ctx, resolver, request, principal)
	if err != nil {
		var typed *monitoringcontract.TraceDetailError
		if errors.As(err, &typed) {
			return monitoringcontract.TraceDetail{}, err
		}
		return monitoringcontract.TraceDetail{}, monitoringcontract.NewTraceDetailError(monitoringcontract.TraceDetailErrorUnavailable, err)
	}
	if err := detail.ValidateFor(request); err != nil {
		return monitoringcontract.TraceDetail{}, monitoringcontract.NewTraceDetailError(monitoringcontract.TraceDetailErrorUnavailable, err)
	}
	if host.audit == nil {
		return monitoringcontract.TraceDetail{}, monitoringcontract.NewTraceDetailError(monitoringcontract.TraceDetailErrorAuditUnavailable, nil)
	}
	auditContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if _, err := host.audit.Append(auditContext, traceDetailAuditRequest(request, principal)); err != nil {
		return monitoringcontract.TraceDetail{}, monitoringcontract.NewTraceDetailError(monitoringcontract.TraceDetailErrorAuditUnavailable, err)
	}
	return detail, nil
}

func safelyResolveTraceDetail(ctx context.Context, resolver modulehost.TraceDetailResolver, request monitoringcontract.TraceDetailRequest, principal monitoringcontract.TraceDetailPrincipal) (detail monitoringcontract.TraceDetail, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			detail = monitoringcontract.TraceDetail{}
			err = fmt.Errorf("Monitoring Owner trace detail resolver panicked")
		}
	}()
	return resolver.ResolveTraceDetail(ctx, request, principal)
}

func traceDetailAuditRequest(request monitoringcontract.TraceDetailRequest, principal monitoringcontract.TraceDetailPrincipal) auditcontract.AppendRequest {
	attempt, step := any(nil), any(nil)
	if request.Attempt != nil {
		attempt = *request.Attempt
	}
	if request.Step != nil {
		step = *request.Step
	}
	metadata := map[string]any{
		"owner": request.Owner, "span_kind": request.SpanKind, "operation_key": request.OperationKey,
		"content_reference_present": request.ContentReference != "", "attempt": attempt, "step": step,
	}
	return auditcontract.AppendRequest{
		IdempotencyKey: traceDetailAuditIdempotencyKey(request, principal), OperationID: principal.RequestID,
		CausationID: principal.RequestID, OwnerRunID: request.OwnerExecutionID,
		Family: auditcontract.EventFamilyRuntimeOperations, Event: "monitoring.trace_detail.viewed",
		ObjectKey: "monitoring.trace_detail", RecordID: request.OwnerExecutionID,
		Actor: auditcontract.Actor{
			WorkspaceID: principal.WorkspaceID, SubjectID: principal.SubjectID, RoleKey: principal.RoleKey,
			Kind: "human", RequestID: principal.RequestID, AuthorizationRevision: principal.AuthorizationRevision,
		},
		Summary: "Viewed Owner-redacted sensitive trace detail", Metadata: metadata,
	}
}

func traceDetailAuditIdempotencyKey(request monitoringcontract.TraceDetailRequest, principal monitoringcontract.TraceDetailPrincipal) string {
	payload, _ := json.Marshal(struct {
		Request   monitoringcontract.TraceDetailRequest   `json:"request"`
		Principal monitoringcontract.TraceDetailPrincipal `json:"principal"`
	}{Request: request, Principal: principal})
	digest := sha256.Sum256(payload)
	return "monitoring-trace-detail:" + hex.EncodeToString(digest[:])
}

var _ modulehost.Host = monitoringModuleHost{}
var _ modulehost.TraceDetailHost = monitoringModuleHost{}
var _ modulehost.Provider = runtimeMonitoringProvider{}

func openMonitoringBinding(ctx context.Context, factory monitoringsdk.Factory, application monitoringsdk.ApplicationRef, host monitoringModuleHost) (monitoringsdk.Binding, error) {
	var (
		binding monitoringsdk.Binding
		err     error
	)
	if typed, ok := factory.(modulehost.Factory); ok {
		binding, err = typed.OpenModule(ctx, application, host)
	} else {
		binding, err = factory.Open(ctx, application)
	}
	if err != nil {
		return nil, err
	}
	if binding == nil {
		return nil, errors.New("Monitoring SDK Factory returned no Binding")
	}
	if err := binding.Descriptor().Validate(); err != nil {
		return nil, err
	}
	return binding, nil
}
