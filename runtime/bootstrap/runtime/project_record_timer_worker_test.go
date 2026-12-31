package runtime

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	workerplatform "github.com/domainry/domainry-foundation/worker"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/runtime/bootstrap/testkit"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	operationsmodel "github.com/domainry/domainry-runtime/runtime/domain/operations/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
	projectvalidation "github.com/domainry/domainry-runtime/runtime/domain/project/validation"
	recordtimerprojection "github.com/domainry/domainry-runtime/runtime/domain/recordtimer/projection"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	recordstore "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/record"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
	accessfixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"
	"github.com/domainry/domainry-runtime/testsupport/quoteproject"
)

// Keep the producer and worker on separate opens of the same database. No
// wakeup or in-memory job survives the close. Use the production loop, the
// real clock and the same Handlers validated by CheckProject.
func TestProjectRecordTimerWorkerRecoversQuote(t *testing.T) {
	ctx := t.Context()
	cfg := config.Config{DatabaseDriver: "sqlite", DBPath: filepath.Join(t.TempDir(), "quotes.db")}
	open := func() *Runtime {
		t.Helper()
		model, err := projectmodel.Decode([]byte(quoteproject.Model))
		if err != nil {
			t.Fatal(err)
		}
		registry := runtimeext.NewProjectExtensionRegistry()
		if err := registry.RegisterProjectExtensions(quoteproject.Extensions()); err != nil {
			t.Fatal(err)
		}
		registry.Freeze()
		if err := projectvalidation.ValidateComposition(model, registry, nil); err != nil {
			t.Fatal(err)
		}
		compiled, err := projectmodel.Compile(model)
		if err != nil {
			t.Fatal(err)
		}
		store, err := database.OpenContext(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err = store.EnsureRuntimeSchema(ctx); err != nil {
			_ = store.Close()
			t.Fatal(err)
		}
		services := testkit.NewRuntimeServices(ctx, testkit.RuntimeServicesConfig{Store: store, ProjectKey: compiled.ProjectKey, Name: compiled.ProjectName, ProjectExtensions: registry,
			Objects: append(compiled.Objects, recordtimerprojection.RecordTimerSystemObjects()...)})
		return &Runtime{
			store: store, records: services,
			worker:                  workerplatform.NewDependencies("quote-worker", workerplatform.DefaultConcurrencyLimit),
			operationsControlLoader: func(context.Context) ([]operationsmodel.OperationsControl, error) { return nil, nil },
		}
	}
	perms := []string{"quote.create", "quote.read", "quote.schedule"}
	b := accessfixture.Bundle{Key: "operator", Permissions: perms, DataPolicies: accessfixture.DataPoliciesForPermissions(perms, "all")}
	for _, key := range []string{"status", "expires", "revision", "timer_ref"} {
		b.FieldPolicies = append(b.FieldPolicies, accessfixture.FieldPolicyFixture{ObjectKey: "quote", FieldKey: key, Read: true, Write: true})
	}
	actor := accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, TenantID: "tenant-quote", UserID: "operator", RoleKey: b.Key, OrgID: "sales"}}, b)
	var id, timerID string
	var due time.Time
	func() {
		producer := open()
		defer producer.store.Close()
		app := producer.records.Applications()
		row, err := app.Records.CreateRecord(ctx, "quote", map[string]any{"status": "draft"}, actor)
		if err != nil {
			t.Fatal(err)
		}
		id = row.RecordID
		due = time.Now().UTC().Add(2 * time.Second).Truncate(time.Millisecond)
		result, err := app.Actions.Invoke(ctx, actionmodel.ActionSourceHTTP, actionmodel.ActionInvocation{
			ObjectKey: "quote", RecordID: id, Principal: actor, ActionKey: "quote.schedule", IdempotencyKey: "schedule",
			Input: map[string]any{"due": due.Format(time.RFC3339Nano)},
		})
		if err != nil {
			t.Fatal(err)
		}
		timerID, _ = result.Record.Record.Data["timer_ref"].(string)
		if timerID == "" || result.Record.Record.Data["status"] != "open" {
			t.Fatalf("quote not scheduled: %+v", result.Record)
		}
	}()
	host := open()
	defer host.store.Close()
	app := host.records.Applications()
	settings := app.RecordTimers.WorkerConfig()
	settings.Enabled, settings.PollInterval = true, 20*time.Millisecond
	app.RecordTimers.ConfigureWorker(settings)
	host.startRecordTimerWorker(ctx)
	defer func() {
		if err := host.stopWorkers(5 * time.Second); err != nil {
			t.Error(err)
		}
	}()

	timers := recordstore.NewRecordStore(host.store)
	obj := recordtimerprojection.RecordTimerSystemObjects()[0]
	poll := time.NewTicker(50 * time.Millisecond)
	defer poll.Stop()
	timeout := time.NewTimer(12 * time.Second)
	defer timeout.Stop()
	for {
		row, ok, err := timers.GetRecord(ctx, actor.TenantID, obj, timerID)
		if !ok || err != nil {
			t.Fatalf("timer missing: %v", err)
		}
		if row.Data["status"] == "fired" {
			firedAt, err := time.Parse(time.RFC3339Nano, fmt.Sprint(row.Data["fired_at"]))
			if err != nil || firedAt.Before(due) || fmt.Sprint(row.Data["attempt"]) != "1" {
				t.Fatalf("wrong completion: due=%s %+v", due, row)
			}
			quote, err := app.Records.GetRecord(ctx, "quote", id, actor)
			if err != nil || quote.Data["status"] != "expired" || quote.Data["timer_ref"] != timerID {
				t.Fatalf("quote: %+v %v", quote, err)
			}
			return
		}
		select {
		case <-timeout.C:
			t.Fatalf("worker failed to recover timer: %+v", row)
		case <-poll.C:
		}
	}
}
