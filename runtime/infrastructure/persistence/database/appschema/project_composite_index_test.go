package appschema

import (
	"strings"
	"testing"

	"github.com/domainry/domainry-orm/query"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
)

func TestProjectOrdinaryCompositeIndexIsTenantScopedAndReconciled(t *testing.T) {
	ctx := t.Context()
	store := projectPolicyStore(t)
	scope := metadataTestInstallationScope()
	const source = `{"schema_version":"1","project":{"key":"purchases","name":"Orders","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"purchase":{"name":"Purchase","fields":{"organization":"text!","status":"select![open|closed]","business_day":"date!","note":"text"},
 "indexes":{"organization_status_day":{"fields":["organization","status","business_day"]}}}},
 "roles":{"admin":{"name":"Admin","permissions":[]}}}`
	model := compilePolicyModel(t, source)
	if err := store.InitializeProjectModel(ctx, scope, model); err != nil {
		t.Fatal(err)
	}
	indexName := store.ordinaryIndexName("purchase", []string{"organization", "status", "business_day"})
	indexes, err := store.tableIndexes(ctx, "purchase")
	if err != nil || !indexes[indexName] {
		t.Fatalf("ordinary composite index missing: indexes=%v err=%v", indexes, err)
	}
	var definition string
	if err := store.database().QueryRowContext(ctx, `SELECT sql FROM sqlite_master WHERE type='index' AND name=?`, indexName).Scan(&definition); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(definition, `"tenant_id"`) || !strings.Contains(definition, `"organization"`) || !strings.Contains(definition, `"status"`) || !strings.Contains(definition, `"business_day"`) {
		t.Fatalf("index is not tenant-scoped with the declared fields: %s", definition)
	}
	insert := func(id, organization, status, day string) {
		t.Helper()
		statement, args, err := query.NewInsertBuilder(store.store.SQLRenderer, "purchase").
			Columns("tenant_id", "purchase_id", "organization", "status", "business_day", "note").
			Values(principalmodel.InstallationTenantID, id, organization, status, day, "x").Build()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.database().ExecContext(ctx, statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	insert("1", "sales", "open", "2027-01-01")
	insert("2", "sales", "closed", "2027-01-02")
	selectSQL, args, err := query.NewSelectBuilder(store.store.SQLRenderer, "purchase").Columns("purchase_id").
		Where(query.And(query.Equal("tenant_id", principalmodel.InstallationTenantID), query.Equal("organization", "sales"), query.Equal("status", "open"), query.Equal("business_day", "2027-01-01"))).Build()
	if err != nil {
		t.Fatal(err)
	}
	rows, err := store.database().QueryContext(ctx, "EXPLAIN QUERY PLAN "+selectSQL, args...)
	if err != nil {
		t.Fatal(err)
	}
	var plan string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		plan += detail
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan, indexName) {
		t.Fatalf("query planner did not use %s: %s", indexName, plan)
	}
	if err := store.InitializeProjectModel(ctx, scope, model); err != nil {
		t.Fatal(err)
	}
	indexes, err = store.tableIndexes(ctx, "purchase")
	if err != nil || !indexes[indexName] {
		t.Fatalf("repeated model install removed ordinary composite index: indexes=%v err=%v", indexes, err)
	}
	withoutIndex := strings.Replace(source, `,
 "indexes":{"organization_status_day":{"fields":["organization","status","business_day"]}}`, "", 1)
	if withoutIndex == source {
		t.Fatal("test fixture did not remove the ordinary composite index declaration")
	}
	removed := compilePolicyModel(t, withoutIndex)
	if err := store.InitializeProjectModel(ctx, scope, removed); err != nil {
		t.Fatal(err)
	}
	indexes, err = store.tableIndexes(ctx, "purchase")
	if err != nil {
		t.Fatal(err)
	}
	if indexes[indexName] {
		t.Fatalf("removed ordinary composite index still exists: %v", indexes)
	}
	if matched, err := store.ProjectModelMatches(ctx, scope, removed); err != nil || !matched {
		t.Fatalf("removed model did not become current: matched=%v err=%v", matched, err)
	}
}

func TestProjectOrdinaryCompositeIndexRejectsInvalidDeclarations(t *testing.T) {
	base := `{"schema_version":"1","project":{"key":"purchases","name":"Orders","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"purchase":{"name":"Purchase","fields":{"organization":"text!","status":"select![open|closed]","amount":"currency!","relation":"relation->supplier"},"indexes":{"candidate":{"fields":["organization","status"]}}},"supplier":{"name":"Supplier","fields":{"name":"text!"}}},
 "roles":{"admin":{"name":"Admin","permissions":[]}}}`
	for _, tc := range []struct {
		name, replacement, code string
	}{
		{"one_field", `"fields":["organization","status"]`, "project_model.index_fields_invalid"},
		{"unknown_field", `"fields":["organization","missing"]`, "project_model.index_field_invalid"},
		{"relation", `"fields":["organization","relation"]`, "project_model.index_field_invalid"},
		{"unique_duplicate", `"fields":["organization","status"]`, "project_model.index_redundant"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := base
			if tc.name == "one_field" {
				source = strings.Replace(source, `"fields":["organization","status"]`, `"fields":["organization"]`, 1)
			}
			if tc.name == "unknown_field" {
				source = strings.Replace(source, `"fields":["organization","status"]`, tc.replacement, 1)
			}
			if tc.name == "relation" {
				source = strings.Replace(source, `"fields":["organization","status"]`, tc.replacement, 1)
			}
			if tc.name == "unique_duplicate" {
				source = strings.Replace(source, `"indexes":{"candidate":{"fields":["organization","status"]}}`, `"unique_constraints":{"same":{"fields":["organization","status"]}},"indexes":{"candidate":{"fields":["organization","status"]}}`, 1)
			}
			if _, err := compilePolicyModelRaw(source); err == nil || !strings.Contains(err.Error(), tc.code) {
				t.Fatalf("invalid index accepted or wrong error: %v", err)
			}
		})
	}
}

func compilePolicyModelRaw(source string) (any, error) {
	model, err := projectmodel.Decode([]byte(source))
	if err != nil {
		return nil, err
	}
	return projectmodel.Compile(model)
}
