package record_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/mutation"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordpolicy "github.com/domainry/domainry-runtime/runtime/domain/record/policy"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/appschema"
)

func TestProjectGeneratedCodeCollisionAndPersistenceGuard(t *testing.T) {
	ctx := t.Context()
	store := openStoreForGeneratedListTest(t)
	defer store.Close()
	if err := store.EnsureRuntimeSchema(ctx); err != nil {
		t.Fatal(err)
	}
	input, err := projectmodel.Decode([]byte(`{"schema_version":"1","project":{"key":"orders","name":"Orders","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"purchase":{"name":"Purchase","fields":{"reference":"text!;unique"},
 "field_policies":{"reference":{"generated_code":{"prefix":"PO"}}}}},
 "roles":{"admin":{"name":"Admin","permissions":[]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	model, err := projectmodel.Compile(input)
	if err != nil {
		t.Fatal(err)
	}
	scope := principalmodel.NewSystemScope(principalmodel.SystemScopeInstallation, "test generated codes")
	if err := appschema.NewApplicationSchemaStore(store).MaterializeProjectObjects(ctx, scope, model); err != nil {
		t.Fatal(err)
	}
	records := recordStore(store)
	obj := model.Objects[0]
	const tenant = "tenant-primary"
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	now := at.Format(time.RFC3339Nano)
	create := func(id string) transactionmodel.RecordMutationCommit {
		r := recordmodel.Record{RecordID: id, Data: map[string]any{}, CreatedAt: now, UpdatedAt: now}
		if _, err := recordpolicy.RecordGenerateCodes(obj, r.Data, id, at); err != nil {
			t.Fatal(err)
		}
		return transactionmodel.RecordMutationCommit{Operation: "create", Object: obj, Record: r}
	}
	// Seed an occupied number to force the real tenant unique index to arbitrate.
	next := create("next")
	occupied := next.Record
	occupied.RecordID = "occupied"
	if err := records.InsertRecord(ctx, tenant, obj, occupied); err == nil {
		t.Fatal("direct insert accepted an unrelated generated code")
	}
	// Populate the occupied business key via a plain-text fixture schema.
	seed := obj
	seed.Fields = slices.Clone(obj.Fields)
	seed.Fields[0].GeneratedCode = definitionmodel.GeneratedCode{}
	if err := records.InsertRecord(ctx, tenant, seed, occupied); err != nil {
		t.Fatal(err)
	}
	if err := records.CommitRecordMutationBatch(ctx, tenant, []transactionmodel.RecordMutationCommit{create("first"), next}); !mutation.IsMutationConflict(err, mutation.MutationConflictUnique) {
		t.Fatalf("collision: %v", err)
	}
	for _, id := range []string{"first", "next"} {
		if _, found, err := records.GetRecord(ctx, tenant, obj, id); err != nil || found {
			t.Fatalf("leaked %s: %v %v", id, found, err)
		}
	}
	if err := records.CommitRecordMutation(ctx, "tenant-secondary", next); err != nil {
		t.Fatalf("tenant isolation: %v", err)
	}
	for _, operation := range []string{"create", "update", "restore", "conditional_update_many"} {
		c := create("occupied")
		c.Operation = operation
		if operation == "create" {
			c.Record.RecordID = "forged"
		}
		c.Record.Data["reference"] = "manual"
		err := records.CommitRecordMutation(ctx, tenant, c)
		var conflict *mutation.PolicyConflictError
		if operation == "update" || operation == "restore" {
			if !mutation.IsMutationConflict(err, mutation.MutationConflictOptimistic) {
				t.Fatalf("%s: %v", operation, err)
			}
		} else if !errors.As(err, &conflict) || conflict.Code != "backend.validation.generated_code_read_only" {
			t.Fatalf("%s: %v", operation, err)
		}
	}
	if err := records.UpdateRecord(ctx, tenant, obj, occupied); err == nil {
		t.Fatal("generated field allowed on direct update")
	}
	if _, err := records.UpdateRecordWhere(ctx, tenant, obj, occupied, nil); err == nil {
		t.Fatal("generated field allowed on conditional update")
	}
	current, ok, err := records.GetRecord(ctx, tenant, obj, "occupied")
	if err != nil || !ok || current.Data["reference"] != occupied.Data["reference"] {
		t.Fatalf("number overwritten: %+v %v", current, err)
	}
}
