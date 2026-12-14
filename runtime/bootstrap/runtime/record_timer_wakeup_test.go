package runtime

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-foundation/idempotency"
	workerplatform "github.com/domainry/domainry-foundation/worker"
	recordtimerapplication "github.com/domainry/domainry-runtime/runtime/application/recordtimer"
	composition "github.com/domainry/domainry-runtime/runtime/bootstrap/composition"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	appschemamodel "github.com/domainry/domainry-runtime/runtime/domain/appschema/model"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	operationsmodel "github.com/domainry/domainry-runtime/runtime/domain/operations/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
	recordtimermodel "github.com/domainry/domainry-runtime/runtime/domain/recordtimer/model"
	recordtimerprojection "github.com/domainry/domainry-runtime/runtime/domain/recordtimer/projection"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	actionpersistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/action"
	appschemapersistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/appschema"
	recordpersistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/record"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
	"github.com/domainry/domainry-runtime/testsupport/auditmodulefixture"
	"github.com/domainry/domainry-runtime/testsupport/metadatamodulefixture"
)

type wakeupTimerSchema struct {
	objects []definitionmodel.ObjectSchema
}

func (s wakeupTimerSchema) SchemaForPrincipal(context.Context, principalmodel.Principal) appschemamodel.ApplicationSchemaSnapshot {
	return appschemamodel.ApplicationSchemaSnapshot{Objects: s.objects}
}

type wakeupTimerRepository struct {
	recordpersistence.RecordStore
	scans chan struct{}
}

func (r wakeupTimerRepository) ListDueRecordTimerTenants(ctx context.Context, object definitionmodel.ObjectSchema, now time.Time) ([]string, error) {
	tenants, err := r.RecordStore.ListDueRecordTimerTenants(ctx, object, now)
	select {
	case r.scans <- struct{}{}:
	default:
	}
	return tenants, err
}

type timerDispatchProbe chan string

func (p timerDispatchProbe) ExecuteRecordTimer(ctx context.Context, execution recordtimerapplication.RecordTimerExecution, _ principalmodel.Principal) error {
	select {
	case p <- execution.RecordID:
	case <-ctx.Done():
		return ctx.Err()
	}
	if execution.RecordID == "earlier" {
		return apperror.New(apperror.KindUnavailable, "test.timer_unavailable", nil, nil)
	}
	return nil
}

func TestRecordTimerWorkerWakesOnActionCommitAndDrainsAfterFailure(t *testing.T) {
	const tenant = "tenant-timer-wakeup"
	ctx := t.Context()
	store, err := database.OpenContext(ctx, config.Config{DatabaseDriver: "sqlite", DBPath: filepath.Join(t.TempDir(), "runtime.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.EnsureRuntimeSchema(ctx); err != nil {
		t.Fatal(err)
	}
	auditmodulefixture.EnsureBinding(ctx, store)
	metadatamodulefixture.EnsureBinding(ctx, store)
	objects := recordtimerprojection.RecordTimerSystemObjects()
	installation := principalmodel.NewSystemScope(principalmodel.SystemScopeInstallation, "install timer test schema")
	model := projectmodel.RuntimeModel{SchemaVersion: "1", ProjectKey: "timer-wakeup-test", ProjectName: "Timer wakeup test", ContentHash: "timer-wakeup-test", TimeZone: "UTC", Objects: objects}
	if err := appschemapersistence.NewApplicationSchemaStore(store).InitializeProjectModel(ctx, installation, model); err != nil {
		t.Fatal(err)
	}
	const interval = 200 * time.Millisecond
	records := wakeupTimerRepository{recordpersistence.NewRecordStore(store), make(chan struct{}, 16)}
	dispatches := make(timerDispatchProbe, 2)
	service := recordtimerapplication.NewRecordTimerApplicationService(wakeupTimerSchema{objects: objects}, dispatches, records)
	service.ConfigureWorker(recordtimerapplication.WorkerConfig{Enabled: true, PollInterval: interval, BatchSize: 1})

	previousApplications := runtimeWorkerApplications
	runtimeWorkerApplications = func(*composition.RuntimeServices) composition.RuntimeApplications {
		return composition.RuntimeApplications{RecordTimers: service}
	}
	t.Cleanup(func() { runtimeWorkerApplications = previousApplications })
	runtime := &Runtime{
		store: store, records: new(composition.RuntimeServices),
		worker:                  workerplatform.NewDependencies("timer-wakeup-test", workerplatform.DefaultConcurrencyLimit),
		operationsControlLoader: func(context.Context) ([]operationsmodel.OperationsControl, error) { return nil, nil },
	}
	t.Cleanup(func() {
		if err := runtime.stopWorkers(time.Second); err != nil {
			t.Error(err)
		}
	})
	hints := store.WorkerWakeups().Subscribe(recordtimermodel.ObjectKey, 8)
	runtime.startRecordTimerWorker(ctx)
	for range 4 {
		select {
		case <-records.scans:
		case <-time.After(4 * time.Second):
			t.Fatal("worker did not poll its durable store")
		}
	}

	timer := func(id string, due time.Time, sequence int64) transactionmodel.RecordMutationCommit {
		t.Helper()
		commit, err := service.BuildRecordTimerMutation(ctx, tenant, recordtimerapplication.RecordTimerSchedule{
			TimerKey: id, ObjectKey: "record", RecordID: id, Purpose: "test", TargetType: "action", TargetKey: "record.process",
			ScheduleMode: "absolute", DueAt: due, Timezone: "UTC", Sequence: sequence, RetryDelaySeconds: 30,
		}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return commit
	}
	executions := actionpersistence.NewActionBusinessExecutionStore(store)
	commitAction := func(key string, commits []transactionmodel.RecordMutationCommit) error {
		t.Helper()
		claim, err := executions.TryBeginExecution(ctx, actionmodel.ActionExecutionClaimRequest{
			Execution:          actionmodel.ActionBusinessExecution{TenantID: tenant, ObjectKey: "record", RecordID: "source", ActionKey: "record.schedule", IdempotencyKey: key},
			RequestFingerprint: key, LeaseOwner: "test",
		})
		if err != nil || claim.Decision != idempotency.DecisionAcquired {
			t.Fatalf("claim Action: %v, %v", claim.Decision, err)
		}
		transaction, err := executions.BeginExecutionTransaction(ctx)
		if err != nil {
			t.Fatal(err)
		}
		execution := claim.Execution
		_, err = transaction.Commit(ctx, commits, actionmodel.ActionExecutionCompletion{
			Execution: execution, OperationID: execution.OperationID, LeaseOwner: execution.LeaseOwner, FencingToken: execution.FencingToken,
		})
		return err
	}
	rolledBack := timer("rolled-back", time.Now(), 0)
	if err := commitAction("rolled-back", []transactionmodel.RecordMutationCommit{rolledBack, {Operation: "invalid"}}); err == nil {
		t.Fatal("expected Action transaction to fail after the timer insert")
	}
	if _, found, err := records.GetRecord(ctx, tenant, rolledBack.Object, rolledBack.Record.RecordID); err != nil || found {
		t.Fatalf("rolled back timer found=%v, error=%v", found, err)
	}
	future := timer("future", time.Now().Add(time.Hour), 0)
	if err := records.CommitRecordMutationBatch(ctx, tenant, []transactionmodel.RecordMutationCommit{future}); err != nil {
		t.Fatal(err)
	}
	select {
	case hint := <-hints:
		t.Fatalf("uncommitted or future timer woke the worker: %+v", hint)
	default:
	}

	earlier, next := timer("earlier", time.Now(), 1), timer("next", time.Now(), 2)
	started := time.Now()
	if err := commitAction("ready", []transactionmodel.RecordMutationCommit{earlier, next}); err != nil {
		t.Fatal(err)
	}
	select {
	case hint := <-hints:
		if hint.TenantID != tenant || hint.TaskID != earlier.Record.RecordID {
			t.Fatalf("wake signal does not match the committed batch: %+v", hint)
		}
	default:
		t.Fatal("committed Action emitted no wake signal")
	}
	for _, want := range []string{"earlier", "next"} {
		select {
		case actual := <-dispatches:
			if actual != want {
				t.Fatalf("dispatched %q, want %q", actual, want)
			}
		case <-time.After(1800 * time.Millisecond):
			t.Fatalf("worker waited for its idle poll before %q", want)
		}
	}
	t.Logf("queued failure and following timer dispatched in %s", time.Since(started).Round(time.Millisecond))
	failed, found, err := records.GetRecord(ctx, tenant, earlier.Object, earlier.Record.RecordID)
	if err != nil || !found || failed.Data["status"] != "scheduled" || failed.Data["last_error"] != "test.timer_unavailable" {
		t.Fatalf("failure did not preserve durable retry: found=%v status=%v error=%v", found, failed.Data["status"], err)
	}

	delayed := timer("delayed", time.Now().Add(750*time.Millisecond), 3)
	if err := records.CommitRecordMutationBatch(ctx, tenant, []transactionmodel.RecordMutationCommit{delayed}); err != nil {
		t.Fatal(err)
	}
	select {
	case hint := <-hints:
		t.Fatalf("future work generated an immediate signal: %+v", hint)
	default:
	}
	select {
	case actual := <-dispatches:
		if actual != "delayed" {
			t.Fatalf("durable scan dispatched %q, want delayed", actual)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("durable scan did not recover a timer without a wake signal")
	}
}
