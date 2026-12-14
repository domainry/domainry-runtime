package transport

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-foundation/httpresponse"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	operationsapplication "github.com/domainry/domainry-runtime/runtime/application/operations"
	recordtimer "github.com/domainry/domainry-runtime/runtime/application/recordtimer"
	appschemamodel "github.com/domainry/domainry-runtime/runtime/domain/appschema/model"
	operationscontract "github.com/domainry/domainry-runtime/runtime/domain/operations/contract"
	operationsmodel "github.com/domainry/domainry-runtime/runtime/domain/operations/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordtimerprojection "github.com/domainry/domainry-runtime/runtime/domain/recordtimer/projection"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	appschemapersistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/appschema"
	operationspersistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/operations"
	recordpersistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/record"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
	operationshttp "github.com/domainry/domainry-runtime/runtime/transport/http/operations"
	"github.com/domainry/domainry-runtime/testsupport/auditmodulefixture"
	accessfixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"
	"github.com/domainry/domainry-runtime/testsupport/metadatamodulefixture"
)

type deadLetterTimerSchema struct {
	snapshot appschemamodel.ApplicationSchemaSnapshot
}

func (s deadLetterTimerSchema) SchemaForPrincipal(context.Context, principalmodel.Principal) appschemamodel.ApplicationSchemaSnapshot {
	return s.snapshot
}

type deadLetterTimerExecutor struct{ calls int }

func (e *deadLetterTimerExecutor) ExecuteRecordTimer(context.Context, recordtimer.RecordTimerExecution, principalmodel.Principal) error {
	e.calls++
	if e.calls == 1 {
		return apperror.New(apperror.KindUnavailable, "test.cleanup_storage_unavailable", nil, nil)
	}
	return nil
}

func TestRecordTimerDeadLetterHTTPRetryReplaysCurrentState(t *testing.T) {
	ctx := t.Context()
	store, err := database.OpenContext(ctx, config.Config{DatabaseDriver: "sqlite", DBPath: filepath.Join(t.TempDir(), "runtime.db")})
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
	installation := principalmodel.NewSystemScope(principalmodel.SystemScopeInstallation, "install test timer schema")
	if err := appschemapersistence.NewApplicationSchemaStore(store).InitializeProjectModel(ctx, installation, projectmodel.RuntimeModel{
		SchemaVersion: "1", ProjectKey: "timer-test", ProjectName: "Timer test", ContentHash: "timer-test", TimeZone: "UTC", Objects: objects,
	}); err != nil {
		t.Fatal(err)
	}
	const tenant = "timer-test-tenant"
	executor := &deadLetterTimerExecutor{}
	timers := recordtimer.NewRecordTimerApplicationService(deadLetterTimerSchema{appschemamodel.ApplicationSchemaSnapshot{Objects: objects}}, executor, recordpersistence.NewRecordStore(store))
	scope := principalmodel.NewSystemScope(principalmodel.SystemScopeRuntimeGlobal, "execute test timer")
	now := time.Now().UTC()
	timer, err := timers.Schedule(ctx, tenant, recordtimer.RecordTimerSchedule{
		TimerKey: "cleanup-test", ObjectKey: "cleanup", RecordID: "receipt", Purpose: "cleanup", ScheduleMode: "absolute", DueAt: now,
		Timezone: "UTC", TargetType: "action", TargetKey: "cleanup.advance", PayloadJSON: "{}", MaxAttempts: 1,
	}, recordmodel.Record{}, nil, now, scope)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := timers.ProcessDueRecordTimers(ctx, tenant, now, 1, scope); apperror.CodeOf(err) != "test.cleanup_storage_unavailable" {
		t.Fatalf("expected a terminal failure before operator retry: %v", err)
	}

	service := operationsapplication.NewOperationsApplicationService(operationspersistence.NewOperationsStore(store), nil, nil, nil)
	registerOperationsDeadLetterOwners(service, nil, nil, timers)
	permissions := []string{operationscontract.ActionInspectDeadLetter, operationscontract.ActionRetryDeadLetter}
	operator := accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, TenantID: tenant, UserID: "operator"}},
		accessfixture.Bundle{Permissions: permissions, DataPolicies: accessfixture.DataPoliciesForPermissions(permissions, "all")})
	handler := operationshttp.NewOperationsHandler(operationshttp.OperationsDependencies{
		Service: service, Principal: func(*http.Request) principalmodel.Principal { return operator },
		Authenticated: func(next http.HandlerFunc) http.HandlerFunc { return next },
		WriteJSON:     httpresponse.WriteJSON,
		DecodeJSON: func(w http.ResponseWriter, r *http.Request, value any) bool {
			if err := json.NewDecoder(r.Body).Decode(value); err != nil {
				http.Error(w, "invalid JSON", http.StatusBadRequest)
				return false
			}
			return true
		},
		WriteServiceError: func(w http.ResponseWriter, _ *http.Request, err error) {
			status := http.StatusInternalServerError
			if apperror.KindOf(err) == apperror.KindConflict {
				status = http.StatusConflict
			}
			http.Error(w, apperror.CodeOf(err), status)
		},
	})
	mux := http.NewServeMux()
	handler.RegisterRoutes(mux)
	retry := func() operationsapplication.OperationsDeadLetterActionResult {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, "/operations/dead-letters/record_timer/"+timer.RecordID+"/retry", strings.NewReader(`{"reason":"Storage restored"}`))
		request.Header.Set("Idempotency-Key", "retry-cleanup-once")
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("retry status=%d body=%s", response.Code, response.Body)
		}
		var result operationsapplication.OperationsDeadLetterActionResult
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	first, replay := retry(), retry()
	if first.Item.Status != "scheduled" || replay.Item.Status != "scheduled" || len(replay.Item.AllowedActions) != 0 ||
		first.Receipt.Command.Status != operationsmodel.OperationsStatusSucceeded || replay.Receipt.Command.OperationID != first.Receipt.Command.OperationID || executor.calls != 1 {
		t.Fatalf("retry should be accepted once: first=%+v replay=%+v calls=%d", first, replay, executor.calls)
	}
	if processed, err := timers.ProcessDueRecordTimers(ctx, tenant, time.Now().Add(time.Second), 1, scope); processed != 1 || err != nil {
		t.Fatalf("run requeued timer: count=%d, error=%v", processed, err)
	}
	completed := retry()
	if completed.Item.Status != "fired" || completed.Item.ID != timer.RecordID || len(completed.Item.AllowedActions) != 0 ||
		completed.Receipt.Command.OperationID != first.Receipt.Command.OperationID || executor.calls != 2 {
		t.Fatalf("completed retry did not preserve the original receipt: %+v calls=%d", completed, executor.calls)
	}
	t.Log("HTTP first submission and both replays returned 200 with one operation receipt; the timer ran only before recovery and once after requeue")
}
