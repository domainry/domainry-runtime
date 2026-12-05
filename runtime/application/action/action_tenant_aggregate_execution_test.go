package action

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	aggregatecontract "github.com/domainry/domainry-runtime/runtime/domain/tenantaggregate/contract"
	accessfixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"
)

type tenantAggregateCatalogStub struct {
	tenants []aggregatecontract.Tenant
	err     error
	calls   int
}

func tenantAggregatePrincipal(permissions ...string) principalmodel.Principal {
	return accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, TenantID: "tenant-a"}}, accessfixture.Bundle{
		Key: "tenant_admin", Permissions: permissions,
		DataPolicies:  accessfixture.DataPoliciesForPermissions(permissions, identitysdk.DataScopeAll),
		FieldPolicies: []accessfixture.FieldPolicyFixture{{ObjectKey: "sale", FieldKey: "status", Read: true}, {ObjectKey: "sale", FieldKey: "amount", Read: true}},
	})
}

func (stub *tenantAggregateCatalogStub) ListActive(context.Context, principalmodel.SystemScope, int) ([]aggregatecontract.Tenant, error) {
	stub.calls++
	return append([]aggregatecontract.Tenant(nil), stub.tenants...), stub.err
}

type tenantAggregateRepositoryStub struct {
	result aggregatecontract.Result
	err    error
	calls  int
	query  aggregatecontract.Query
}

func (stub *tenantAggregateRepositoryStub) Aggregate(_ context.Context, query aggregatecontract.Query) (aggregatecontract.Result, error) {
	stub.calls++
	stub.query = query
	return stub.result, stub.err
}

func tenantAggregateTestExecution(principal principalmodel.Principal, catalog aggregatecontract.Catalog, repository aggregatecontract.Repository, audits *[]TenantAggregateAudit) *businessActionExecution {
	object := definitionmodel.ObjectSchema{Key: "sale", Fields: []definitionmodel.FieldSchema{{Key: "status", Type: "select"}, {Key: "amount", Type: "currency"}}}
	return &businessActionExecution{
		dependencies: BusinessHandlerExecutionDependencies{
			ObjectForKey: func(string) (definitionmodel.ObjectSchema, bool) { return object, true },
			NormalizeAggregateQuery: func(_ definitionmodel.ObjectSchema, query recordmodel.RecordListQuery, _ principalmodel.Principal) recordmodel.RecordListQuery {
				query.AuthorizationMode = recordmodel.RecordQueryAuthorizationUnrestricted
				return query
			},
			TenantAggregateCatalog: catalog, TenantAggregateRepository: repository,
			AuditTenantAggregate: func(_ context.Context, value TenantAggregateAudit) error {
				*audits = append(*audits, value)
				return nil
			},
		},
		invocation: actionmodel.ActionInvocation{Principal: principal},
		action:     definitionmodel.ActionSchema{Key: "sale.aggregate", ObjectKey: "sale", EffectSet: &definitionmodel.ActionEffectSet{Read: []definitionmodel.ActionObjectEffect{{ObjectKey: "sale"}}}},
		unitOfWork: &actionUnitOfWork{phases: newActionExecutionPhaseMachine()},
		aggregateGrants: []runtimeext.CrossTenantAggregateCapability{{
			Key: "daily", ObjectKey: "sale", Dimensions: []runtimeext.CrossTenantAggregateDimension{{Key: "tenant", Field: runtimeext.CrossTenantDimensionTenant}},
			Measures:   []runtimeext.CrossTenantAggregateMeasure{{Key: "total", Operation: runtimeext.AggregateSum, Field: "amount"}},
			Filters:    []runtimeext.CrossTenantAggregateFilterCapability{{Field: "status", Operators: []string{"eq"}}},
			MaxTenants: 2, MaxSourceRows: 100, MaxResultRows: 10, TimeoutMilliseconds: 100,
		}},
	}
}

func TestCrossTenantAggregateRequiresExactActionPermissionBeforePersistence(t *testing.T) {
	catalog := &tenantAggregateCatalogStub{tenants: []aggregatecontract.Tenant{{ID: "tenant-a", CanonicalCode: "a"}}}
	repository := &tenantAggregateRepositoryStub{}
	audits := []TenantAggregateAudit{}
	execution := tenantAggregateTestExecution(tenantAggregatePrincipal("sale.read"), catalog, repository, &audits)
	_, err := execution.CrossTenantAggregate(t.Context(), runtimeext.CrossTenantAggregateRequest{CapabilityKey: "daily"})
	if apperror.CodeOf(err) != "backend.action.cross_tenant_aggregate_permission_denied" || catalog.calls != 0 || repository.calls != 0 {
		t.Fatalf("code=%s catalog=%d repository=%d error=%v", apperror.CodeOf(err), catalog.calls, repository.calls, err)
	}
	if len(audits) != 1 || audits[0].Outcome != "denied" || audits[0].SourceRowCount != 0 || audits[0].ResultRowCount != 0 {
		t.Fatalf("audit=%#v", audits)
	}
}

func TestCrossTenantAggregateUsesFrozenGrantAndOpaqueTenantProjection(t *testing.T) {
	catalog := &tenantAggregateCatalogStub{tenants: []aggregatecontract.Tenant{{ID: "tenant-a", CanonicalCode: "north"}, {ID: "tenant-b", CanonicalCode: "south"}}}
	repository := &tenantAggregateRepositoryStub{result: aggregatecontract.Result{Rows: []map[string]string{{"tenant": "north", "total": "12.30"}, {"tenant": "south", "total": "7.70"}}, SourceRowCount: 4}}
	audits := []TenantAggregateAudit{}
	execution := tenantAggregateTestExecution(tenantAggregatePrincipal("sale.aggregate"), catalog, repository, &audits)
	result, err := execution.CrossTenantAggregate(t.Context(), runtimeext.CrossTenantAggregateRequest{CapabilityKey: "daily", Filters: []runtimeext.CrossTenantAggregateFilter{{Field: "status", Operator: "eq", Value: "paid"}}, Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if result.TenantCount != 2 || result.SourceRowCount != 4 || len(result.Rows) != 2 || result.Rows[0].Values["tenant"] != "north" || repository.calls != 1 {
		t.Fatalf("result=%#v calls=%d", result, repository.calls)
	}
	if repository.query.MaxResultRows != 5 || repository.query.RecordQuery.FilterExpression == nil || repository.query.RecordQuery.FilterExpression.Field != "status" {
		t.Fatalf("query=%#v", repository.query)
	}
	if len(audits) != 1 || audits[0].Outcome != "success" || audits[0].ScopeSHA256 == "" || audits[0].TenantCount != 2 || audits[0].SourceRowCount != 4 || audits[0].ResultRowCount != 2 {
		t.Fatalf("audit=%#v", audits)
	}
}

func TestCrossTenantAggregateFailsClosedForGrantPhaseLimitsAndTimeout(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(*businessActionExecution, *tenantAggregateCatalogStub, *tenantAggregateRepositoryStub)
		request runtimeext.CrossTenantAggregateRequest
		code    string
	}{
		{name: "grant", request: runtimeext.CrossTenantAggregateRequest{CapabilityKey: "other"}, code: "backend.action.cross_tenant_aggregate_grant_denied"},
		{name: "physical field", request: runtimeext.CrossTenantAggregateRequest{CapabilityKey: "daily", Filters: []runtimeext.CrossTenantAggregateFilter{{Field: "tenant_id", Operator: "eq", Value: "tenant-a"}}}, code: "backend.action.cross_tenant_aggregate_filter_invalid"},
		{name: "date bucket non-temporal field", prepare: func(execution *businessActionExecution, _ *tenantAggregateCatalogStub, _ *tenantAggregateRepositoryStub) {
			execution.aggregateGrants[0].Dimensions = []runtimeext.CrossTenantAggregateDimension{{Key: "hour", Field: "status", Transform: &runtimeext.CrossTenantAggregateDimensionTransform{DateBucket: &runtimeext.CrossTenantAggregateDateBucketTransform{Grain: "hour", TimeZone: "Asia/Tokyo"}}}}
		}, request: runtimeext.CrossTenantAggregateRequest{CapabilityKey: "daily"}, code: "backend.action.cross_tenant_aggregate_field_denied"},
		{name: "phase", prepare: func(execution *businessActionExecution, _ *tenantAggregateCatalogStub, _ *tenantAggregateRepositoryStub) {
			_ = execution.unitOfWork.phases.beginWriting()
		}, request: runtimeext.CrossTenantAggregateRequest{CapabilityKey: "daily"}, code: "backend.action.cross_tenant_aggregate_phase_forbidden"},
		{name: "tenant limit", prepare: func(_ *businessActionExecution, catalog *tenantAggregateCatalogStub, _ *tenantAggregateRepositoryStub) {
			catalog.tenants = append(catalog.tenants, aggregatecontract.Tenant{ID: "tenant-c", CanonicalCode: "c"})
		}, request: runtimeext.CrossTenantAggregateRequest{CapabilityKey: "daily"}, code: "backend.action.cross_tenant_aggregate_tenant_limit_exceeded"},
		{name: "source limit", prepare: func(_ *businessActionExecution, _ *tenantAggregateCatalogStub, repository *tenantAggregateRepositoryStub) {
			repository.err = &aggregatecontract.LimitExceededError{Kind: aggregatecontract.LimitSourceRows}
		}, request: runtimeext.CrossTenantAggregateRequest{CapabilityKey: "daily"}, code: "backend.action.cross_tenant_aggregate_source_limit_exceeded"},
		{name: "result limit", prepare: func(_ *businessActionExecution, _ *tenantAggregateCatalogStub, repository *tenantAggregateRepositoryStub) {
			repository.err = &aggregatecontract.LimitExceededError{Kind: aggregatecontract.LimitResultRows}
		}, request: runtimeext.CrossTenantAggregateRequest{CapabilityKey: "daily"}, code: "backend.action.cross_tenant_aggregate_result_limit_exceeded"},
		{name: "timeout", prepare: func(_ *businessActionExecution, catalog *tenantAggregateCatalogStub, _ *tenantAggregateRepositoryStub) {
			catalog.err = context.DeadlineExceeded
		}, request: runtimeext.CrossTenantAggregateRequest{CapabilityKey: "daily"}, code: "backend.action.cross_tenant_aggregate_timeout"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			catalog := &tenantAggregateCatalogStub{tenants: []aggregatecontract.Tenant{{ID: "tenant-a", CanonicalCode: "a"}, {ID: "tenant-b", CanonicalCode: "b"}}}
			repository := &tenantAggregateRepositoryStub{}
			audits := []TenantAggregateAudit{}
			execution := tenantAggregateTestExecution(tenantAggregatePrincipal("sale.aggregate"), catalog, repository, &audits)
			if test.prepare != nil {
				test.prepare(execution, catalog, repository)
			}
			_, err := execution.CrossTenantAggregate(t.Context(), test.request)
			if apperror.CodeOf(err) != test.code {
				t.Fatalf("code=%s want=%s error=%v", apperror.CodeOf(err), test.code, err)
			}
			if len(audits) != 1 {
				t.Fatalf("audits=%#v", audits)
			}
		})
	}
}

func TestCrossTenantAggregateTimeoutStopsRepository(t *testing.T) {
	catalog := &tenantAggregateCatalogStub{tenants: []aggregatecontract.Tenant{{ID: "tenant-a", CanonicalCode: "a"}}}
	repository := &tenantAggregateRepositoryStub{err: context.DeadlineExceeded}
	audits := []TenantAggregateAudit{}
	execution := tenantAggregateTestExecution(tenantAggregatePrincipal("sale.aggregate"), catalog, repository, &audits)
	execution.aggregateGrants[0].TimeoutMilliseconds = int((time.Millisecond).Milliseconds())
	_, err := execution.CrossTenantAggregate(t.Context(), runtimeext.CrossTenantAggregateRequest{CapabilityKey: "daily"})
	if !errors.Is(err, context.DeadlineExceeded) || apperror.CodeOf(err) != "backend.action.cross_tenant_aggregate_timeout" {
		t.Fatalf("error=%v", err)
	}
}

func TestCrossTenantAggregateReturnsNoRowsWhenRequiredAuditFails(t *testing.T) {
	catalog := &tenantAggregateCatalogStub{tenants: []aggregatecontract.Tenant{{ID: "tenant-a", CanonicalCode: "a"}}}
	repository := &tenantAggregateRepositoryStub{result: aggregatecontract.Result{Rows: []map[string]string{{"tenant": "a", "total": "3.00"}}, SourceRowCount: 1}}
	audits := []TenantAggregateAudit{}
	execution := tenantAggregateTestExecution(tenantAggregatePrincipal("sale.aggregate"), catalog, repository, &audits)
	execution.dependencies.AuditTenantAggregate = func(context.Context, TenantAggregateAudit) error { return errors.New("audit unavailable") }
	result, err := execution.CrossTenantAggregate(t.Context(), runtimeext.CrossTenantAggregateRequest{CapabilityKey: "daily"})
	if apperror.CodeOf(err) != "backend.action.cross_tenant_aggregate_audit_failed" || len(result.Rows) != 0 || repository.calls != 1 {
		t.Fatalf("result=%#v calls=%d error=%v", result, repository.calls, err)
	}
}
