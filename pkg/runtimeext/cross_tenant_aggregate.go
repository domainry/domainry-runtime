package runtimeext

import (
	"context"
	"regexp"
	"strings"
	"time"
)

var crossTenantAggregateOutputKeyPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,63}$`)

const (
	CrossTenantDimensionTenant                     = "$tenant"
	CrossTenantAggregateMaximumTenants             = 256
	CrossTenantAggregateMaximumSourceRows          = 100000
	CrossTenantAggregateMaximumResultRows          = 1000
	CrossTenantAggregateMaximumTimeoutMilliseconds = 10000
)

type AggregateOperation string

const (
	AggregateCount AggregateOperation = "count"
	AggregateSum   AggregateOperation = "sum"
	AggregateMin   AggregateOperation = "min"
	AggregateMax   AggregateOperation = "max"
	AggregateAvg   AggregateOperation = "avg"
)

func (operation AggregateOperation) Valid() bool {
	switch operation {
	case AggregateCount, AggregateSum, AggregateMin, AggregateMax, AggregateAvg:
		return true
	default:
		return false
	}
}

// CrossTenantAggregateDimension is a fixed, source-declared grouping. The
// special $tenant field projects the public canonical Tenant code; the
// physical tenant_id never crosses the Runtime boundary.
type CrossTenantAggregateDimension struct {
	Key       string
	Field     string
	Transform *CrossTenantAggregateDimensionTransform
}

// CrossTenantAggregateDimensionTransform is deliberately closed: generated
// project code may select only the Runtime-owned date-bucket transform and can
// never provide SQL or a generic expression.
type CrossTenantAggregateDimensionTransform struct {
	DateBucket *CrossTenantAggregateDateBucketTransform
}

// CrossTenantAggregateDateBucketTransform fixes both grain and IANA zone in
// the source-owned Handler descriptor. Neither value is invocation input.
type CrossTenantAggregateDateBucketTransform struct {
	Grain    string
	TimeZone string
}

func (transform CrossTenantAggregateDimensionTransform) Valid() bool {
	return transform.DateBucket != nil && transform.DateBucket.Valid()
}

func (transform CrossTenantAggregateDateBucketTransform) Valid() bool {
	grain, zone := strings.TrimSpace(transform.Grain), strings.TrimSpace(transform.TimeZone)
	switch grain {
	case "hour", "day", "week", "month", "quarter", "year":
	default:
		return false
	}
	if zone == "" || zone == "Local" || zone != "UTC" && !strings.Contains(zone, "/") {
		return false
	}
	_, err := time.LoadLocation(zone)
	return err == nil
}

// CrossTenantAggregateMeasure is a fixed, source-declared aggregate. Count
// has no field; every other operation names one authored business field.
type CrossTenantAggregateMeasure struct {
	Key       string
	Operation AggregateOperation
	Field     string
}

// CrossTenantAggregateFilterCapability fixes both a field and its allowed
// operators. A Handler invocation may supply values but cannot select fields.
type CrossTenantAggregateFilterCapability struct {
	Field     string
	Operators []string
}

// CrossTenantAggregateCapability is an Action-scoped, immutable aggregate
// grant. Limits are required and additionally capped by Runtime constants.
type CrossTenantAggregateCapability struct {
	Key                 string
	ObjectKey           string
	Dimensions          []CrossTenantAggregateDimension
	Measures            []CrossTenantAggregateMeasure
	Filters             []CrossTenantAggregateFilterCapability
	MaxTenants          int
	MaxSourceRows       int
	MaxResultRows       int
	TimeoutMilliseconds int
}

func (capability CrossTenantAggregateCapability) Valid() bool {
	if strings.TrimSpace(capability.Key) == "" || strings.TrimSpace(capability.ObjectKey) == "" || len(capability.Dimensions) > 16 || len(capability.Measures) == 0 || len(capability.Measures) > 32 || len(capability.Filters) > 32 ||
		capability.MaxTenants <= 0 || capability.MaxTenants > CrossTenantAggregateMaximumTenants ||
		capability.MaxSourceRows <= 0 || capability.MaxSourceRows > CrossTenantAggregateMaximumSourceRows ||
		capability.MaxResultRows <= 0 || capability.MaxResultRows > CrossTenantAggregateMaximumResultRows ||
		capability.TimeoutMilliseconds <= 0 || capability.TimeoutMilliseconds > CrossTenantAggregateMaximumTimeoutMilliseconds {
		return false
	}
	aliases, fields := map[string]bool{}, map[string]bool{}
	for _, dimension := range capability.Dimensions {
		key, field := strings.TrimSpace(dimension.Key), strings.TrimSpace(dimension.Field)
		if !validAggregateOutputKey(key) || field == "" || aliases[key] || fields[field] || (field != CrossTenantDimensionTenant && !validAggregateBusinessField(field)) ||
			(dimension.Transform != nil && (field == CrossTenantDimensionTenant || !dimension.Transform.Valid())) {
			return false
		}
		aliases[key], fields[field] = true, true
	}
	for _, measure := range capability.Measures {
		key, field := strings.TrimSpace(measure.Key), strings.TrimSpace(measure.Field)
		if !validAggregateOutputKey(key) || aliases[key] || !measure.Operation.Valid() || (measure.Operation == AggregateCount) != (field == "") || (field != "" && !validAggregateBusinessField(field)) {
			return false
		}
		aliases[key] = true
	}
	filterFields := map[string]bool{}
	for _, filter := range capability.Filters {
		field := strings.TrimSpace(filter.Field)
		if !validAggregateBusinessField(field) || filterFields[field] || len(filter.Operators) == 0 {
			return false
		}
		filterFields[field] = true
		operators := map[string]bool{}
		for _, raw := range filter.Operators {
			operator := strings.TrimSpace(raw)
			if !validCrossTenantFilterOperator(operator) || operators[operator] {
				return false
			}
			operators[operator] = true
		}
	}
	return true
}

func validAggregateOutputKey(key string) bool {
	key = strings.TrimSpace(key)
	return crossTenantAggregateOutputKeyPattern.MatchString(key) && validAggregateBusinessField(key)
}

func validAggregateBusinessField(field string) bool {
	field = strings.TrimSpace(field)
	if field == "" || strings.HasPrefix(field, "_") {
		return false
	}
	switch field {
	case "tenant_id", "owner_org_id":
		return false
	default:
		return true
	}
}

func validCrossTenantFilterOperator(operator string) bool {
	switch strings.TrimSpace(operator) {
	case "eq", "ne", "gt", "gte", "lt", "lte", "in", "not_in", "is_null", "is_not_null":
		return true
	default:
		return false
	}
}

type CrossTenantAggregateFilter struct {
	Field    string
	Operator string
	Value    any
	Values   []any
}

type CrossTenantAggregateRequest struct {
	CapabilityKey string
	Filters       []CrossTenantAggregateFilter
	Limit         int
}

type CrossTenantAggregateRow struct {
	Values map[string]string
}

type CrossTenantAggregateResult struct {
	Rows           []CrossTenantAggregateRow
	TenantCount    int
	SourceRowCount int64
}

// CrossTenantAggregateExecution is optional so older test doubles and
// generated bindings remain source compatible. Generated capabilities call
// ExecuteCrossTenantAggregate instead of asserting this interface.
type CrossTenantAggregateExecution interface {
	CrossTenantAggregate(context.Context, CrossTenantAggregateRequest) (CrossTenantAggregateResult, error)
}

func ExecuteCrossTenantAggregate(ctx context.Context, execution ActionExecution, request CrossTenantAggregateRequest) (CrossTenantAggregateResult, error) {
	aggregator, ok := execution.(CrossTenantAggregateExecution)
	if !ok {
		return CrossTenantAggregateResult{}, &BusinessError{Class: BusinessErrorInternal, Code: "backend.action.cross_tenant_aggregate_unavailable", Message: "Runtime cross-Tenant aggregate execution is unavailable"}
	}
	return aggregator.CrossTenantAggregate(ctx, request)
}
