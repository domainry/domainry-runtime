package service

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"time"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordrepository "github.com/domainry/domainry-runtime/runtime/domain/record/repository"
)

type RecordOrderedClaimRequest struct {
	TenantID         string
	Object           definitionmodel.ObjectSchema
	Query            recordmodel.RecordListQuery
	StatusField      string
	EligibleStatuses []string
	ClaimedStatus    string
	PriorityField    string
	SequenceField    string
	ClaimPatch       map[string]any
	Now              time.Time
}

// RecordClaimFirstEligible atomically claims the first eligible row using a
// deterministic priority/sequence/created_at/id order. A compare-and-set on
// the observed status closes concurrent selection races; losers retry from the
// head instead of claiming an out-of-order row from a stale page.
func RecordClaimFirstEligible(ctx context.Context, repository recordrepository.RecordRepository, request RecordOrderedClaimRequest) (recordmodel.Record, bool, error) {
	request.StatusField = strings.TrimSpace(request.StatusField)
	request.ClaimedStatus = strings.TrimSpace(request.ClaimedStatus)
	request.PriorityField = valueOrDefaultString(strings.TrimSpace(request.PriorityField), "priority")
	request.SequenceField = valueOrDefaultString(strings.TrimSpace(request.SequenceField), "sequence")
	if repository == nil || strings.TrimSpace(request.TenantID) == "" || strings.TrimSpace(request.Object.Key) == "" || request.StatusField == "" || request.ClaimedStatus == "" || len(request.EligibleStatuses) == 0 {
		return recordmodel.Record{}, false, fmt.Errorf("ordered claim contract is incomplete")
	}
	if request.Now.IsZero() {
		request.Now = time.Now().UTC()
	}
	// This direct repository primitive is reserved for explicitly unrestricted
	// owners. Project Actions use the same ordering with a scoped, locked
	// selection and hand the write to the canonical Mutation Planner.
	if request.Query.AuthorizationMode != recordmodel.RecordQueryAuthorizationUnrestricted || request.Query.ScopeExpression != nil || request.Query.AuthorizationDiagnostic != nil {
		return recordmodel.Record{}, false, fmt.Errorf("direct claim requires explicit unrestricted owner authorization")
	}
	query, err := orderedClaimQuery(request.Query, request.StatusField, request.EligibleStatuses, request.PriorityField, request.SequenceField)
	if err != nil {
		return recordmodel.Record{}, false, err
	}
	for attempt := 0; attempt < 32; attempt++ {
		page, err := repository.ListRecords(ctx, request.TenantID, request.Object, query)
		if err != nil {
			return recordmodel.Record{}, false, err
		}
		if len(page.Items) == 0 {
			return recordmodel.Record{}, false, nil
		}
		candidate := page.Items[0]
		observedStatus := strings.TrimSpace(fmt.Sprint(candidate.Data[request.StatusField]))
		data := make(map[string]any, len(candidate.Data)+len(request.ClaimPatch)+1)
		for key, value := range candidate.Data {
			data[key] = value
		}
		for key, value := range request.ClaimPatch {
			if key = strings.TrimSpace(key); key != "" {
				data[key] = value
			}
		}
		data[request.StatusField] = request.ClaimedStatus
		candidate.Data = data
		candidate.UpdatedAt = request.Now.UTC().Format(time.RFC3339Nano)
		claimed, err := repository.UpdateRecordWhere(ctx, request.TenantID, request.Object, candidate, map[string]any{request.StatusField: observedStatus})
		if err != nil {
			return recordmodel.Record{}, false, err
		}
		if claimed {
			return candidate, true, nil
		}
	}
	return recordmodel.Record{}, false, fmt.Errorf("ordered claim contention exceeded retry budget")
}

func orderedClaimQuery(base recordmodel.RecordListQuery, statusField string, statuses []string, priority, sequence string) (recordmodel.RecordListQuery, error) {
	eligible := make([]any, 0, len(statuses))
	for _, status := range statuses {
		if value := strings.TrimSpace(status); value != "" {
			eligible = append(eligible, value)
		}
	}
	if len(eligible) == 0 {
		return recordmodel.RecordListQuery{}, fmt.Errorf("ordered claim eligible statuses are empty")
	}
	base.Pagination = recordmodel.CursorPage("", 1, false)
	base.Filters = maps.Clone(base.Filters)
	if base.Filters == nil {
		base.Filters = map[string]any{}
	}
	base.Filters[statusField+"__in"] = eligible
	base.Sort = []recordmodel.RecordSortRule{
		{Field: priority, Direction: "desc"}, {Field: sequence, Direction: "asc"},
		{Field: "created_at", Direction: "asc"}, {Field: recordmodel.IDField, Direction: "asc"},
	}
	return base, nil
}

func valueOrDefaultString(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}
