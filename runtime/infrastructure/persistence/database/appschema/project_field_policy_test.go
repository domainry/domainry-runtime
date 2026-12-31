package appschema

import (
	"fmt"
	"maps"
	"path/filepath"
	"strings"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-orm/query"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	persistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
	"github.com/domainry/domainry-runtime/testsupport/metadatamodulefixture"
)

func projectPolicyStore(t *testing.T) ApplicationSchemaStore {
	t.Helper()
	ctx := t.Context()
	raw, err := persistence.OpenContext(ctx, config.Config{DatabaseDriver: "sqlite", DBPath: filepath.Join(t.TempDir(), "policies.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	metadatamodulefixture.EnsureBinding(ctx, raw)
	if err = raw.EnsureRuntimeSchema(ctx); err != nil {
		t.Fatal(err)
	}
	return NewApplicationSchemaStore(raw)
}

func TestProjectFieldPoliciesOnInstalledSQLiteModel(t *testing.T) {
	ctx := t.Context()
	store := projectPolicyStore(t)
	raw := store.store
	scope := metadataTestInstallationScope()
	const source = `{"schema_version":"1","project":{"key":"purchases","name":"Orders","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
   "objects":{"purchase":{"name":"Purchase","fields":{"batch":"text","amount":"currency"},
   "field_policies":{"batch":{"indexed":true},"amount":{"numeric":{"precision":22,"scale":3,"currency_code":"CNY"}}}}},
   "roles":{"admin":{"name":"Admin","permissions":[]}}}`
	model := compilePolicyModel(t, source)
	if err := store.InitializeProjectModel(ctx, scope, model); err != nil {
		t.Fatal(err)
	}
	amount, err := recordmodel.RecordEncodeSQLiteDecimal("9007199254740993.125", recordmodel.RecordDecimalConfig{Precision: 22, Scale: 3, RoundingMode: "half_even", CurrencyCode: "CNY"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		sql, args, err := query.NewInsertBuilder(raw.SQLRenderer, "purchase").Columns("tenant_id", "purchase_id", "batch", "amount").
			Values(principalmodel.InstallationTenantID, fmt.Sprint(i), "repeat", amount).Build()
		if err != nil {
			t.Fatal(err)
		}
		if _, err = raw.DB().ExecContext(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	index := store.metadataFieldIndexName("purchase", "batch", false)
	indexes, err := store.tableIndexes(ctx, "purchase")
	if err != nil || !indexes[index] || indexes[store.metadataFieldIndexName("purchase", "batch", true)] {
		t.Fatalf("indexes=%v err=%v", indexes, err)
	}
	if err := store.MaterializeProjectObjects(ctx, scope, model); err != nil {
		t.Fatal(err)
	}
	if err := store.InitializeProjectModel(ctx, scope, model); err != nil {
		t.Fatal(err)
	}
	after, err := store.tableIndexes(ctx, "purchase")
	if err != nil || len(after) != len(indexes) || !after[index] {
		t.Fatalf("after retry indexes=%v err=%v", after, err)
	}
	sql, args, err := query.NewSelectBuilder(raw.SQLRenderer, "purchase").Columns("purchase_id").Where(query.And(query.Equal("tenant_id", principalmodel.InstallationTenantID), query.Equal("batch", "repeat"))).Build()
	if err != nil {
		t.Fatal(err)
	}
	// SQLite's EXPLAIN QUERY PLAN diagnostic has no ORM equivalent. The query itself uses the ORM.
	rows, err := raw.DB().QueryContext(ctx, "EXPLAIN QUERY PLAN "+sql, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan += detail
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan, index) {
		t.Errorf("want %s, got %s", index, plan)
	}
	for _, replacement := range [][2]string{{`"scale":3`, `"scale":2`}, {`"precision":22`, `"precision":23`}, {"CNY", "USD"}, {`"amount":"currency"`, `"amount":"percent"`}} {
		changed := strings.Replace(source, replacement[0], replacement[1], 1)
		if replacement[1] == `"amount":"percent"` {
			changed = strings.Replace(changed, `,"currency_code":"CNY"`, "", 1)
		}
		if err := store.InitializeProjectModel(ctx, scope, compilePolicyModel(t, changed)); apperror.CodeOf(err) != "backend.metadata.decimal_storage_conflict" {
			t.Errorf("change %v: %v", replacement, err)
		}
		if matched, err := store.ProjectModelMatches(ctx, scope, model); err != nil || !matched {
			t.Fatalf("rejected model changed projection: %v", err)
		}
	}
	roundingOnly := compilePolicyModel(t, strings.Replace(source, `"scale":3`, `"scale":3,"rounding":"floor"`, 1))
	if err := store.InitializeProjectModel(ctx, scope, roundingOnly); err != nil {
		t.Fatalf("rounding should not invalidate stored values: %v", err)
	}
	removed := compilePolicyModel(t, strings.Replace(source, `"batch":{"indexed":true},`, "", 1))
	if err := store.InitializeProjectModel(ctx, scope, removed); err != nil {
		t.Fatal(err)
	}
	if indexes, err := store.tableIndexes(ctx, "purchase"); err != nil || indexes[index] {
		t.Fatalf("removed index still present: %v %v", indexes, err)
	}
}

func compilePolicyModel(t *testing.T, input string) projectmodel.RuntimeModel {
	t.Helper()
	model, err := projectmodel.Decode([]byte(input))
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := projectmodel.Compile(model)
	if err != nil {
		t.Fatal(err)
	}
	return prepared
}

func TestFailedConditionalIndexChangeKeepsPreviousConstraint(t *testing.T) {
	ctx := t.Context()
	store := projectPolicyStore(t)
	scope := metadataTestInstallationScope()
	const source = `{"schema_version":"1","project":{"key":"purchases","name":"Orders","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"purchase":{"name":"Purchase","fields":{"code":"text!","status":"select![active|pending]"},
 "constraints":{"live":{"conditional_unique":{"fields":["code"],"condition_field":"status","condition_values":["active"]}}}}},
 "roles":{"admin":{"name":"Admin","permissions":[]}}}`
	initial := compilePolicyModel(t, source)
	if err := store.InitializeProjectModel(ctx, scope, initial); err != nil {
		t.Fatal(err)
	}
	insert := func(id, status, tenant string) error {
		t.Helper()
		stmt, args, err := query.NewInsertBuilder(store.store.SQLRenderer, "purchase").Columns("tenant_id", "purchase_id", "code", "status").Values(tenant, id, "A", status).Build()
		if err != nil {
			t.Fatal(err)
		}
		_, err = store.database().ExecContext(ctx, stmt, args...)
		return err
	}
	for _, row := range [][3]string{{"1", "active", "tenant-a"}, {"2", "active", "tenant-b"}, {"3", "pending", "tenant-a"}} {
		if err := insert(row[0], row[1], row[2]); err != nil {
			t.Fatal(err)
		}
	}
	if err := insert("4", "active", "tenant-a"); err == nil {
		t.Fatal("database accepted duplicate active key")
	}
	previousIndexes, err := store.tableIndexes(ctx, "purchase")
	if err != nil {
		t.Fatal(err)
	}
	replacement := strings.Replace(source, `["active"]`, `["active","pending"]`, 1)
	// Install the first new index successfully, then fail on the second.
	replacement = strings.Replace(replacement, `"live":`, `"first":{"conditional_unique":{"fields":["code"],"condition_field":"status","condition_values":["pending"]}},"live":`, 1)
	changed := compilePolicyModel(t, replacement)
	if err := store.InitializeProjectModel(ctx, scope, changed); err == nil {
		t.Fatal("invalid replacement index installed")
	}
	if match, err := store.ProjectModelMatches(ctx, scope, initial); err != nil || !match {
		t.Fatalf("old projection lost: %v", err)
	}
	if indexes, err := store.tableIndexes(ctx, "purchase"); err != nil || !maps.Equal(indexes, previousIndexes) {
		t.Fatalf("changed indexes after failure: %v -> %v err=%v", previousIndexes, indexes, err)
	}
	if err := insert("5", "active", "tenant-a"); err == nil {
		t.Fatal("failed replacement removed the previous unique constraint")
	}
}
