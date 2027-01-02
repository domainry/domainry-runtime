package lifecyclemodule

import (
	"context"
	"fmt"
	"time"

	lifecyclecontract "github.com/domainry/domainry-lifecycle-sdk/contract"
	lifecyclemodel "github.com/domainry/domainry-lifecycle-sdk/model"
	"github.com/domainry/domainry-lifecycle-sdk/modulehost"
	"github.com/domainry/domainry-orm/query"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
)

// PurgeGuard runs under the same write transaction as the owner purge.
// An earlier preview or worker snapshot cannot authorize destruction.
type PurgeGuard func(context.Context, modulehost.DBTX, lifecyclemodel.CleanupJob, string, time.Time) (bool, error)

type cleanupSpec struct {
	purgeGuard          PurgeGuard
	policyKey           string
	table               string
	idColumn            string
	tenantColumn        string
	timeColumn          string
	statusColumn        string
	ineligibleStatuses  []string
	eligibleStatuses    []string
	retentionGroup      string
	referenceChecks     []cleanupReferenceCheck
	childCollections    []relationalChildCollection
	additionalPredicate func(string) query.Predicate
	unixNanoTime        bool
}

type cleanupReferenceCheck struct {
	table, tenantColumn, referenceColumn string
	fixedColumn, fixedValue              string
}

type relationalChildCollection struct {
	table, idColumn, tenantColumn, parentColumn string
}

type RelationalCleanupSpec struct {
	PurgeGuard          PurgeGuard
	PolicyKey           string
	Table               string
	IDColumn            string
	TenantColumn        string
	TimeColumn          string
	StatusColumn        string
	IneligibleStatuses  []string
	EligibleStatuses    []string
	RetentionGroup      string
	ReferenceChecks     []RelationalReferenceCheck
	ChildCollections    []RelationalChildCollection
	AdditionalPredicate func(string) query.Predicate
	UnixNanoTime        bool
}

type RelationalReferenceCheck struct {
	Table           string
	TenantColumn    string
	ReferenceColumn string
	FixedColumn     string
	FixedValue      string
}

type RelationalChildCollection struct {
	Table        string
	IDColumn     string
	TenantColumn string
	ParentColumn string
}

type OwnerExecutor struct {
	db       modulehost.Database
	renderer modulehost.Dialect
	archives lifecyclecontract.ArchiveStore
	owner    string
	specs    []cleanupSpec
}

func NewRelationalOwnerExecutor(store *database.RuntimeStore, archives lifecyclecontract.ArchiveStore, owner string, specs ...RelationalCleanupSpec) lifecyclecontract.OwnerLifecycleExecutor {
	internal := make([]cleanupSpec, 0, len(specs))
	for _, spec := range specs {
		references := make([]cleanupReferenceCheck, 0, len(spec.ReferenceChecks))
		for _, reference := range spec.ReferenceChecks {
			references = append(references, cleanupReferenceCheck{
				table: reference.Table, tenantColumn: reference.TenantColumn, referenceColumn: reference.ReferenceColumn,
				fixedColumn: reference.FixedColumn, fixedValue: reference.FixedValue,
			})
		}
		children := make([]relationalChildCollection, 0, len(spec.ChildCollections))
		for _, child := range spec.ChildCollections {
			children = append(children, relationalChildCollection{table: child.Table, idColumn: child.IDColumn, tenantColumn: child.TenantColumn, parentColumn: child.ParentColumn})
		}
		internal = append(internal, cleanupSpec{
			purgeGuard: spec.PurgeGuard, policyKey: spec.PolicyKey, table: spec.Table, idColumn: spec.IDColumn, tenantColumn: spec.TenantColumn,
			timeColumn: spec.TimeColumn, statusColumn: spec.StatusColumn, ineligibleStatuses: append([]string(nil), spec.IneligibleStatuses...),
			eligibleStatuses: append([]string(nil), spec.EligibleStatuses...), retentionGroup: spec.RetentionGroup,
			referenceChecks: references, childCollections: children,
			additionalPredicate: spec.AdditionalPredicate, unixNanoTime: spec.UnixNanoTime,
		})
	}
	if store == nil {
		return OwnerExecutor{archives: archives, owner: owner, specs: internal}
	}
	return OwnerExecutor{db: store.DB(), renderer: store.RuntimeRenderer(), archives: archives, owner: owner, specs: internal}
}

func (e OwnerExecutor) database(ctx context.Context) modulehost.DBTX {
	return modulehost.ExecutorFromContext(ctx, e.db)
}

func (e OwnerExecutor) Owner(context.Context) string { return e.owner }

func (e OwnerExecutor) Preview(ctx context.Context, tenantID string, policy lifecyclemodel.PolicyVersion, now time.Time) (lifecyclecontract.CleanupPreview, error) {
	specs := e.policySpecs(policy.Policy.Key)
	if len(specs) == 0 {
		return lifecyclecontract.CleanupPreview{}, fmt.Errorf("no cleanup specification for policy %s", policy.Policy.Key)
	}
	preview := lifecyclecontract.CleanupPreview{}
	for _, spec := range specs {
		if spec.tenantColumn == "" && tenantID != principalmodel.InstallationTenantID {
			return lifecyclecontract.CleanupPreview{}, fmt.Errorf("policy %s is installation scoped", policy.Policy.Key)
		}
		cutoff := now.Add(-lifecycleSpecRetention(policy.Policy, spec))
		count, oldest, err := e.previewSpec(ctx, tenantID, spec, policy.Policy.Key, cutoff)
		if err != nil {
			return lifecyclecontract.CleanupPreview{}, err
		}
		preview.Rows += count
		if !oldest.IsZero() && (preview.OldestEligible.IsZero() || oldest.Before(preview.OldestEligible)) {
			preview.OldestEligible = oldest
		}
	}
	preview.Bytes = preview.Rows * 1024
	return preview, nil
}

func (e OwnerExecutor) ProcessBatch(ctx context.Context, job lifecyclemodel.CleanupJob, policy lifecyclemodel.PolicyVersion, holds []lifecyclemodel.LegalHold, batchSize int) (lifecyclemodel.CleanupBatchResult, error) {
	if job.Operation != lifecyclemodel.OperationArchive && job.Operation != lifecyclemodel.OperationPurge {
		return lifecyclemodel.CleanupBatchResult{}, fmt.Errorf("invalid lifecycle cleanup operation")
	}
	specs := e.policySpecs(policy.Policy.Key)
	if len(specs) == 0 {
		return lifecyclemodel.CleanupBatchResult{}, fmt.Errorf("no cleanup specification for policy %s", policy.Policy.Key)
	}
	if batchSize <= 0 || batchSize > 1000 {
		return lifecyclemodel.CleanupBatchResult{}, fmt.Errorf("invalid lifecycle cleanup batch size")
	}
	for _, spec := range specs {
		if spec.tenantColumn == "" && job.TenantID != principalmodel.InstallationTenantID {
			return lifecyclemodel.CleanupBatchResult{}, fmt.Errorf("policy %s is installation scoped", policy.Policy.Key)
		}
	}
	checkpoint, err := parseCleanupCheckpoint(job.Checkpoint, len(specs))
	if err != nil {
		return lifecyclemodel.CleanupBatchResult{}, err
	}
	// Keep the eligibility window fixed across leases. A later job can pick
	// up rows that expire after this one was created.
	cutoffTime := job.CreatedAt
	if cutoffTime.IsZero() {
		cutoffTime = job.UpdatedAt
	}
	result := lifecyclemodel.CleanupBatchResult{Checkpoint: job.Checkpoint, Done: true}
	remaining := batchSize
	for index := checkpoint.spec; index < len(specs); index++ {
		spec := specs[index]
		if remaining <= 0 {
			result.Done = false
			break
		}
		position := cleanupPosition{spec: index}
		if index == checkpoint.spec {
			position = checkpoint
		}
		cutoff := cutoffTime.Add(-lifecycleSpecRetention(policy.Policy, spec))
		batch, err := e.processSpec(ctx, job, policy, spec, holds, cutoff, remaining, position)
		if err != nil {
			return result, err
		}
		result.Scanned += batch.Scanned
		result.Archived += batch.Archived
		result.Purged += batch.Purged
		result.Skipped += batch.Skipped
		result.Failed += batch.Failed
		if batch.Checkpoint != "" {
			result.Checkpoint = batch.Checkpoint
		}
		if !batch.OldestEligible.IsZero() && (result.OldestEligible.IsZero() || batch.OldestEligible.Before(result.OldestEligible)) {
			result.OldestEligible = batch.OldestEligible
		}
		remaining -= int(batch.Scanned)
		if !batch.Done {
			result.Done = false
			break
		}
	}
	return result, nil
}

func (e OwnerExecutor) policySpecs(policyKey string) []cleanupSpec {
	result := []cleanupSpec{}
	for _, spec := range e.specs {
		if spec.policyKey == policyKey {
			result = append(result, spec)
		}
	}
	return result
}

func cleanupPredicate(spec cleanupSpec, cutoff time.Time, outerAlias string) query.Predicate {
	predicates := []query.Predicate{}
	cutoffValue := any(lifecycleTime(cutoff))
	if spec.unixNanoTime {
		cutoffValue = cutoff.UTC().UnixNano()
	} else {
		predicates = append(predicates, query.NotEqual(spec.timeColumn, int64(0)))
	}
	predicates = append(predicates, query.LessThanOrEqual(spec.timeColumn, cutoffValue))
	if spec.statusColumn != "" && len(spec.ineligibleStatuses) > 0 {
		values := make([]any, 0, len(spec.ineligibleStatuses))
		for _, status := range spec.ineligibleStatuses {
			values = append(values, status)
		}
		predicates = append(predicates, query.NotIn(spec.statusColumn, values...))
	}
	if spec.statusColumn != "" && len(spec.eligibleStatuses) > 0 {
		values := make([]any, 0, len(spec.eligibleStatuses))
		for _, status := range spec.eligibleStatuses {
			values = append(values, status)
		}
		predicates = append(predicates, query.In(spec.statusColumn, values...))
	}
	if spec.additionalPredicate != nil {
		predicates = append(predicates, spec.additionalPredicate(outerAlias))
	}
	return query.And(predicates...)
}

func lifecycleTime(value time.Time) int64 {
	return value.UTC().UnixMilli()
}

func lifecycleSpecRetention(policy lifecyclemodel.RetentionPolicy, spec cleanupSpec) time.Duration {
	if retention := policy.StatusRetention[spec.retentionGroup]; spec.retentionGroup != "" && retention > 0 {
		return retention
	}
	return policy.DefaultRetention
}
