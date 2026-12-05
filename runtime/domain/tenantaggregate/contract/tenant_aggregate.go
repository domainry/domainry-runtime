package contract

import (
	"context"
	"errors"

	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

var (
	ErrUsageTenantNotFound         = errors.New("Tenant usage scope not found")
	ErrUsageTenantInactive         = errors.New("Tenant usage scope is not active")
	ErrUsageTenantRevisionConflict = errors.New("Tenant usage revision conflict")
)

type Tenant struct {
	ID            string
	CanonicalCode string
	DisplayName   string
	Status        string
	Revision      int64
}

type Catalog interface {
	ListActive(context.Context, principalmodel.SystemScope, int) ([]Tenant, error)
}

type ActiveResolver interface {
	ResolveActive(context.Context, principalmodel.SystemScope, []string) (map[string]Tenant, error)
}

// UsageResolver locks and resolves exactly one active installation Tenant
// from its public canonical reference inside the caller-owned Action
// transaction. The physical Tenant ID remains internal to Runtime and the
// embedded Identity aggregate.
type UsageResolver interface {
	ResolveUsageTenant(context.Context, principalmodel.SystemScope, string, int64) (Tenant, error)
}

type Query struct {
	Tenants       []Tenant
	Object        definitionmodel.ObjectSchema
	Dimensions    []runtimeext.CrossTenantAggregateDimension
	Measures      []runtimeext.CrossTenantAggregateMeasure
	RecordQuery   recordmodel.RecordListQuery
	MaxSourceRows int
	MaxResultRows int
}

type Result struct {
	Rows           []map[string]string
	SourceRowCount int64
}

type Repository interface {
	Aggregate(context.Context, Query) (Result, error)
}

type LimitKind string

const (
	LimitTenants    LimitKind = "tenants"
	LimitSourceRows LimitKind = "source_rows"
	LimitResultRows LimitKind = "result_rows"
)

type LimitExceededError struct {
	Kind           LimitKind
	Observed       int64
	SourceRowCount int64
}

func (e *LimitExceededError) Error() string {
	return "cross-Tenant aggregate limit exceeded: " + string(e.Kind)
}
