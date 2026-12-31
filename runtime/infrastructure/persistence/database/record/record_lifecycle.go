package record

import (
	"context"
	"time"

	lifecyclemodel "github.com/domainry/domainry-lifecycle-sdk/model"
	"github.com/domainry/domainry-lifecycle-sdk/modulehost"

	sharedoperation "github.com/domainry/domainry-foundation/operation"
	lifecyclecontract "github.com/domainry/domainry-lifecycle-sdk/contract"
	"github.com/domainry/domainry-orm/query"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordpolicy "github.com/domainry/domainry-runtime/runtime/domain/record/policy"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	lifecyclepersistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/lifecyclemodule"
)

func LifecycleExecutor(store *database.RuntimeStore, archives lifecyclecontract.ArchiveStore, objects ...definitionmodel.ObjectSchema) lifecyclecontract.OwnerLifecycleExecutor {
	specs := NewRecordStore(store).lifecycleSpecs(objects...)
	return lifecyclepersistence.NewRelationalOwnerExecutor(store, archives, "record", specs...)
}

func (records RecordStore) lifecycleSpecs(objects ...definitionmodel.ObjectSchema) []lifecyclepersistence.RelationalCleanupSpec {
	specs := []lifecyclepersistence.RelationalCleanupSpec{{
		PolicyKey: "execution.idempotency_receipt.v1", Table: sharedoperation.TableName, IDColumn: "id", TenantColumn: "tenant_id", TimeColumn: "expires_at", StatusColumn: "status", IneligibleStatuses: []string{"pending", "processing"},
		AdditionalPredicate: func(string) query.Predicate { return query.Equal("owner", "record") },
	}}
	available := make(map[string]bool, len(objects))
	for _, object := range objects {
		available[object.Key] = true
	}
	if available["record_timer"] && available["record_timer_event"] {
		specs = append(specs, lifecyclepersistence.RelationalCleanupSpec{
			PolicyKey: "record.object.default.v1", Table: "record_timer", IDColumn: "id", TenantColumn: "tenant_id", TimeColumn: "updated_at", StatusColumn: "status",
			EligibleStatuses: []string{"fired", "cancelled", "superseded", "failed"},
			ChildCollections: []lifecyclepersistence.RelationalChildCollection{{Table: "record_timer_event", IDColumn: "id", TenantColumn: "tenant_id", ParentColumn: "record_timer_id"}},
		})
	}
	for _, object := range objects {
		if !recordpolicy.RecordUsesSoftDelete(object) {
			continue
		}
		spec := lifecyclepersistence.RelationalCleanupSpec{
			PolicyKey: "record.object.default.v1", Table: object.Key, IDColumn: recordBusinessIDColumn(object.Key), TenantColumn: "tenant_id", TimeColumn: "deleted_at", StatusColumn: "status", EligibleStatuses: []string{"deleted"},
			ReferenceChecks: []lifecyclepersistence.RelationalReferenceCheck{{Table: "_workflow_process_instances", TenantColumn: "tenant_id", ReferenceColumn: "record_id", FixedColumn: "object_key", FixedValue: object.Key}},
		}
		if object.HasRecordRetention() {
			spec.PolicyKey = object.LifecyclePolicy.Retention.PolicyKey
			spec.AdditionalPredicate = func(string) query.Predicate { return query.Equal("deleted", true) }
			spec.PurgeGuard = records.purgeGuard(object.Key, spec.PolicyKey)
		}
		specs = append(specs, spec)
	}
	return specs
}

func (r RecordStore) purgeGuard(table, key string) lifecyclepersistence.PurgeGuard {
	return func(ctx context.Context, tx modulehost.DBTX, job lifecyclemodel.CleanupJob, id string, anchor time.Time) (bool, error) {
		if job.PolicyKey != key || anchor.IsZero() {
			return false, nil
		}
		if err := r.reserveInvariantWrite(ctx, tx, job.TenantID, table); err != nil {
			return false, err
		}
		actor := job.RequestedBy
		if actor == "" {
			actor = "lifecycle"
		}
		target := lifecyclemodel.ResourceTarget{TenantID: job.TenantID, Owner: "record", ResourceType: table, ResourceID: id}
		return r.store.CheckRecordRetention(ctx, tx, target, key, "purge", actor, anchor)
	}
}
