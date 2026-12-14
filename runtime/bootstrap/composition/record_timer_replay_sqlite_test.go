package composition

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-foundation/idempotency"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	actionapplication "github.com/domainry/domainry-runtime/runtime/application/action"
	recordtimerapplication "github.com/domainry/domainry-runtime/runtime/application/recordtimer"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	actionruntime "github.com/domainry/domainry-runtime/runtime/domain/action/runtime"
	appschemamodel "github.com/domainry/domainry-runtime/runtime/domain/appschema/model"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	operationscontract "github.com/domainry/domainry-runtime/runtime/domain/operations/contract"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordtimerprojection "github.com/domainry/domainry-runtime/runtime/domain/recordtimer/projection"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	actionpersistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/action"
	appschemapersistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/appschema"
	recordpersistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/record"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
	"github.com/domainry/domainry-runtime/testsupport/auditmodulefixture"
	accessfixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"
	"github.com/domainry/domainry-runtime/testsupport/metadatamodulefixture"
)

type recordTimerReplaySchema struct {
	snapshot appschemamodel.ApplicationSchemaSnapshot
}

func (s recordTimerReplaySchema) SchemaForPrincipal(context.Context, principalmodel.Principal) appschemamodel.ApplicationSchemaSnapshot {
	return s.snapshot
}

type recordTimerReplayInput struct{}
type recordTimerReplayOutput struct{}

func TestRecordTimerRetriesReplaySafeActionInSQLite(t *testing.T) {
	testRecordTimerRetriesReplaySafeAction(t, func(_ *testing.T, dir string) config.Config {
		return config.Config{DatabaseDriver: "sqlite", DBPath: filepath.Join(dir, "runtime.db")}
	})
}

func testRecordTimerRetriesReplaySafeAction(t *testing.T, databaseConfig func(*testing.T, string) config.Config) {
	t.Helper()
	const tenant = "tenant-retry"
	const unavailable = "test.cleanup_storage_unavailable"
	for _, tt := range []struct {
		name          string
		replaySafe    bool
		operatorRetry bool
	}{
		{name: "replay-safe", replaySafe: true},
		{name: "operator-retry-after-exhaustion", replaySafe: true, operatorRetry: true},
		{name: "default"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			dir := t.TempDir()
			store, err := database.OpenContext(ctx, databaseConfig(t, dir))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			if err := store.EnsureRuntimeSchema(ctx); err != nil {
				t.Fatal(err)
			}
			auditmodulefixture.EnsureBinding(ctx, store)
			metadatamodulefixture.EnsureBinding(ctx, store)
			objects := recordtimerprojection.RecordTimerSystemObjects()
			model := projectmodel.RuntimeModel{SchemaVersion: "1", ProjectKey: "timer-test", ProjectName: "Timer Test", ContentHash: "timer-test", TimeZone: "UTC", Objects: objects}
			installation := principalmodel.NewSystemScope(principalmodel.SystemScopeInstallation, "prepare timer test")
			if err := appschemapersistence.NewApplicationSchemaStore(store).InitializeProjectModel(ctx, installation, model); err != nil {
				t.Fatal(err)
			}
			file, fence := filepath.Join(dir, "audio.wav"), filepath.Join(dir, "deleted")
			for _, path := range []string{file, fence} {
				if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			descriptor := runtimeext.HandlerDescriptor{
				ActionKey: "cleanup.advance", ObjectKey: "cleanup", Kind: runtimeext.HandlerKindRecordOperation,
				PermissionGrantMode: runtimeext.PermissionGrantInternal, HandlerRevision: "1", RecordTimerReplaySafe: tt.replaySafe,
				InputType: runtimeext.TypeIdentity[recordTimerReplayInput](), OutputType: runtimeext.TypeIdentity[recordTimerReplayOutput](),
			}
			var dispatches []runtimeext.ExecutionIdentity
			handler, err := runtimeext.NewTypedBusinessHandler(descriptor, func(exec runtimeext.ActionExecution) (runtimeext.ExecutionIdentity, error) {
				return exec.Identity(), nil
			}, func(_ context.Context, identity runtimeext.ExecutionIdentity, _ recordTimerReplayInput) (recordTimerReplayOutput, error) {
				dispatches = append(dispatches, identity)
				if err := os.MkdirAll(fence, 0700); err != nil {
					return recordTimerReplayOutput{}, &runtimeext.BusinessError{Class: runtimeext.BusinessErrorUnavailable, Code: unavailable, Message: "Audio storage temporarily unavailable"}
				}
				if err := os.Remove(file); err != nil && !os.IsNotExist(err) {
					return recordTimerReplayOutput{}, err
				}
				return recordTimerReplayOutput{}, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			registry := runtimeext.NewProjectExtensionRegistry()
			if err := registry.RegisterBusinessHandler(handler); err != nil {
				t.Fatal(err)
			}
			registry.Freeze()
			action := definitionmodel.ActionSchema{
				Key: descriptor.ActionKey, ObjectKey: descriptor.ObjectKey, Kind: descriptor.Kind,
				PermissionGrantMode: descriptor.PermissionGrantMode, InputType: descriptor.InputType, OutputType: descriptor.OutputType,
			}
			executions := actionpersistence.NewActionBusinessExecutionStore(store)
			system := actionapplication.NewSystemOperationCatalog()
			actions := actionapplication.NewActionApplication(actionapplication.ActionApplicationDependencies{
				Catalog:          actionapplication.NewActionCatalog([]definitionmodel.ActionSchema{action}, system, registry),
				SystemOperations: actionapplication.NewSystemOperationExecutor(system),
				UnitOfWork:       actionapplication.NewActionUnitOfWorkManager(actionruntime.NewActionExecutionRuntime(executions)),
				BusinessHandlers: actionapplication.NewBusinessHandlerExecutor(actionapplication.BusinessHandlerExecutionDependencies{
					RuntimeRevision: "runtime-test", ProjectRevision: "timer-test", ApplicationSchemaRevision: "schema-test",
					GetRecord: func(_ context.Context, _, id string, _ principalmodel.Principal) (recordmodel.Record, error) {
						return recordmodel.Record{RecordID: id}, nil
					},
				}),
			})
			if errs := actions.CatalogValidationErrors(); len(errs) != 0 {
				t.Fatal(errs)
			}
			adapter := recordTimerTargetRuntimeAdapter{execute: func(ctx context.Context, execution recordtimerapplication.RecordTimerExecution, principal principalmodel.Principal) error {
				return executeRecordTimer(ctx, execution, principal, nil, actions)
			}}
			records := recordpersistence.NewRecordStore(store)
			timers := recordtimerapplication.NewRecordTimerApplicationService(recordTimerReplaySchema{appschemamodel.ApplicationSchemaSnapshot{Objects: objects}}, adapter, records)
			now := time.Now().UTC().Truncate(time.Second)
			scope := principalmodel.NewSystemScope(principalmodel.SystemScopeRuntimeGlobal, "process timer test")
			timer, err := timers.Schedule(ctx, tenant, recordtimerapplication.RecordTimerSchedule{
				TimerKey: "erase-audio", ObjectKey: action.ObjectKey, RecordID: "receipt-1", Purpose: "cleanup",
				ScheduleMode: "absolute", DueAt: now, Timezone: "UTC", TargetType: "action", TargetKey: action.Key,
				PayloadJSON: "{}", MaxAttempts: 2, RetryDelaySeconds: 2,
			}, recordmodel.Record{}, nil, now, scope)
			if err != nil {
				t.Fatal(err)
			}
			if processed, err := timers.ProcessDueRecordTimers(ctx, tenant, now, 1, scope); processed != 0 || apperror.CodeOf(err) != unavailable || len(dispatches) != 1 {
				t.Fatalf("initial attempt: processed=%d calls=%d error=%v", processed, len(dispatches), err)
			}
			permissionKeys := []string{operationscontract.ActionInspectDeadLetter, operationscontract.ActionRetryDeadLetter}
			operator := accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, UserID: "operator", TenantID: tenant}},
				accessfixture.Bundle{Permissions: permissionKeys, DataPolicies: accessfixture.DataPoliciesForPermissions(permissionKeys, "all")})
			if _, err := timers.InspectFailure(ctx, timer.RecordID, operator); apperror.CodeOf(err) != "backend.record_timer.not_failed" {
				t.Fatalf("non-terminal timer appeared in dead-letter inspection: %v", err)
			}
			if processed, err := timers.ProcessDueRecordTimers(ctx, tenant, now.Add(time.Second), 1, scope); processed != 0 || err != nil || len(dispatches) != 1 {
				t.Fatalf("before retry deadline: processed=%d calls=%d error=%v", processed, len(dispatches), err)
			}
			readyAt, attempts := now.Add(2*time.Second), 2
			if tt.operatorRetry {
				if processed, err := timers.ProcessDueRecordTimers(ctx, tenant, readyAt, 1, scope); processed != 0 || apperror.CodeOf(err) != unavailable || len(dispatches) != 2 {
					t.Fatalf("exhausted retry: processed=%d calls=%d error=%v", processed, len(dispatches), err)
				}
				failed, err := timers.InspectFailure(ctx, timer.RecordID, operator)
				if err != nil || failed.Data["status"] != "failed" || failed.Data["last_error"] != unavailable {
					t.Fatalf("operator could not inspect the failure: %+v, %v", failed.Data, err)
				}
			}
			if err := os.Remove(fence); err != nil {
				t.Fatal(err)
			}
			if tt.operatorRetry {
				requeued, err := timers.RetryFailure(ctx, timer.RecordID, "Storage restored", operator)
				if err != nil || requeued.RecordID != timer.RecordID || requeued.Data["status"] != "scheduled" {
					t.Fatalf("retry did not schedule the original timer: %+v, %v", requeued, err)
				}
				current, err := timers.InspectFailure(ctx, timer.RecordID, operator)
				if err != nil || current.Data["status"] != "scheduled" {
					t.Fatalf("accepted retry was no longer inspectable: %+v, %v", current, err)
				}
				if _, err := timers.RetryFailure(ctx, timer.RecordID, "Storage restored", operator); apperror.CodeOf(err) != "backend.record_timer.not_failed" {
					t.Fatalf("a second mutation on the requeued timer returned: %v", err)
				}
				readyAt = time.Now().Add(time.Second)
				attempts++
			}
			processed, err := timers.ProcessDueRecordTimers(ctx, tenant, readyAt, 1, scope)
			if !tt.replaySafe {
				if processed != 0 || apperror.CodeOf(err) != idempotency.ErrorCodeInProgress || len(dispatches) != 1 {
					t.Fatalf("default retry: processed=%d calls=%d error=%v", processed, len(dispatches), err)
				}
				return
			}
			if processed != 1 || err != nil || len(dispatches) != attempts || dispatches[0].IdempotencyKey != timer.RecordID {
				t.Fatalf("safe retry: processed=%d dispatches=%+v error=%v", processed, dispatches, err)
			}
			for _, dispatch := range dispatches[1:] {
				if dispatch != dispatches[0] {
					t.Fatalf("retry changed execution identity: before=%+v after=%+v", dispatches[0], dispatch)
				}
			}
			receipt, found, err := executions.FindExecution(ctx, actionmodel.ActionBusinessExecution{
				TenantID: tenant, ObjectKey: action.ObjectKey, RecordID: "receipt-1", ActionKey: action.Key, IdempotencyKey: timer.RecordID,
			})
			if err != nil || !found || receipt.Status != string(idempotency.StatusSucceeded) || receipt.FencingToken != int64(attempts) || receipt.OperationID != dispatches[0].ExecutionID {
				t.Fatalf("reclaimed receipt=%+v found=%t error=%v", receipt, found, err)
			}
			if _, err := os.Stat(file); !os.IsNotExist(err) {
				t.Fatalf("audio artifact remains: %v", err)
			}
			if info, err := os.Stat(fence); err != nil || !info.IsDir() {
				t.Fatalf("missing deletion fence: %v", err)
			}
			if tt.operatorRetry {
				finished, err := timers.InspectFailure(ctx, timer.RecordID, operator)
				if err != nil || finished.Data["status"] != "fired" {
					t.Fatalf("completed cleanup lost its dead-letter record: %+v, %v", finished, err)
				}
				foreignOperator := operator
				foreignOperator.TenantID = "another-tenant"
				if _, err := timers.InspectFailure(ctx, timer.RecordID, foreignOperator); apperror.CodeOf(err) != "backend.record_timer.not_found" {
					t.Fatalf("dead-letter evidence crossed tenants: %v", err)
				}
			}
			worker := principalmodel.NewSystemPrincipal("record-timer:worker", scope)
			worker.TenantID = tenant
			if err := adapter.ExecuteRecordTimer(ctx, recordtimerapplication.RecordTimerExecution{
				TimerID: timer.RecordID, TenantID: tenant, ObjectKey: action.ObjectKey, RecordID: "receipt-1",
				TargetType: "action", TargetKey: action.Key, IdempotencyKey: timer.RecordID,
			}, worker); err != nil || len(dispatches) != attempts {
				t.Fatalf("successful receipt replay: calls=%d error=%v", len(dispatches), err)
			}
			if err := os.Remove(fence); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(fence, []byte("fixture"), 0600); err != nil {
				t.Fatal(err)
			}
			invocation := actionmodel.ActionInvocation{
				ActionKey: action.Key, ObjectKey: action.ObjectKey, RecordID: "receipt-1", IdempotencyKey: "scheduler-execution",
				Principal: worker.WithExactSystemCapabilities(action.Key), PreventExecutionReclaim: true,
			}
			if _, err := actions.Invoke(ctx, actionmodel.ActionSourceScheduler, invocation); apperror.CodeOf(err) != unavailable {
				t.Fatalf("initial scheduler call: %v", err)
			}
			if _, err := actions.Invoke(ctx, actionmodel.ActionSourceScheduler, invocation); apperror.CodeOf(err) != idempotency.ErrorCodeInProgress || len(dispatches) != attempts+1 {
				t.Fatalf("scheduler reclaim: calls=%d error=%v", len(dispatches), err)
			}
		})
	}
}
