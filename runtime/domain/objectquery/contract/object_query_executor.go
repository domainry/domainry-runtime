package contract

import (
	"context"
	"errors"
	"time"

	querymodel "github.com/domainry/domainry-query-sdk/model"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	querypagemodel "github.com/domainry/domainry-runtime/runtime/domain/querypage/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

var ErrInvalidCursor = errors.New("object query cursor is invalid")

type ExecutionRequest struct {
	TenantID             string
	CrossTenantAggregate bool
	// PaginationOwnsLimit removes only the Object SQL compiler's implicit
	// total-row ceiling. Each execution remains bounded by Pagination.PageSize.
	// Callers must leave this false when the author wrote an explicit LIMIT.
	PaginationOwnsLimit bool
	Plan                querymodel.Plan
	Objects             map[string]definitionmodel.ObjectSchema
	Queries             map[string]recordmodel.RecordListQuery
	Parameters          map[string]any
	Timeout             time.Duration
	Pagination          querypagemodel.Request
}

type Row map[string]any

type ExecutionResult struct {
	Rows     []Row
	PageInfo querypagemodel.PageInfo
}

// Executor receives only an already parsed, metadata-bound and authorized
// plan. Author SQL text and physical database handles never cross this port.
type Executor interface {
	ExecuteObjectQuery(context.Context, ExecutionRequest) (ExecutionResult, error)
}
