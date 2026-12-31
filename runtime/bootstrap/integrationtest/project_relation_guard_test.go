package integrationtest

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-foundation/mutation"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
	recordstore "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/record"
	accessfixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"
)

const supplierProject = `{
 "schema_version":"1",
 "project":{"key":"buying","name":"Buying","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{
  "supplier":{"name":"Supplier","fields":{"name":"text!","status":"select![approved|trial|disabled]=approved","ceiling":"currency!;min=0"},
    "field_policies":{"ceiling":{"numeric":{"precision":22,"scale":2,"currency_code":"CNY"}}}},
  "purchase":{"name":"Purchase","fields":{"supplier":"relation!->supplier","amount":"currency!;min=0","status":"select![open|closed|deleted]=open","note":"text","deleted_at":"datetime","deleted_by":"text"},
    "lifecycle_policy":{"mode":"soft_delete_only","restore_status":"open"},
    "field_policies":{"amount":{"numeric":{"precision":23,"scale":3,"currency_code":"CNY"}}},
    "constraints":{
     "approved_supplier":{"related_state":{"relation_field":"supplier","target_field":"status","allowed_values":["approved","trial"],"status_field":"status","included_statuses":["open"]}},
     "per_purchase":{"related_limit":{"relation_field":"supplier","value_field":"amount","limit_field":"ceiling","status_field":"status","included_statuses":["open"]}}
    }}
 },
 "roles":{"admin":{"name":"Admin","permissions":[]}}}`

func purchaseRow(id, amount string) map[string]any {
	return map[string]any{"supplier": id, "amount": amount}
}

func supplierFields(ceiling string) map[string]any {
	return map[string]any{"name": "A", "ceiling": ceiling}
}

func guardActor(tenant, mode string) principalmodel.Principal {
	permissions := []string{"supplier.update", "supplier.create", "supplier.place"}
	if mode != "parent_only" {
		permissions = append(permissions, "purchase.create", "purchase.read", "purchase.update", "purchase.import")
	}
	b := accessfixture.Bundle{Key: "buyer", DataPolicies: accessfixture.DataPoliciesForPermissions(permissions, "all")}
	if mode != "no_grant" {
		var scope identitysdk.DataScope = "all"
		if mode == "owner" {
			scope = "owner"
		}
		permissions = append(permissions, "supplier.read")
		b.DataPolicies = append(b.DataPolicies, accessfixture.DataPoliciesForPermissions([]string{"supplier.read"}, scope)...)
	}
	b.Permissions = permissions
	for key, fields := range map[string][]string{"supplier": {"name", "status", "ceiling"}, "purchase": {"supplier", "status", "amount", "note"}} {
		for _, field := range fields {
			b.FieldPolicies = append(b.FieldPolicies, accessfixture.FieldPolicyFixture{ObjectKey: key, FieldKey: field, Read: key != "supplier" || mode != field, Write: true, Masked: field == "ceiling" && mode == "masked" || key == "purchase" && mode == field+"_hidden"})
		}
	}
	return accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, TenantID: tenant, UserID: "other", RoleKey: b.Key, OrgID: "sales"}}, b)
}

func requireGuardConflict(t *testing.T, err error, private ...string) {
	t.Helper()
	if apperror.CodeOf(err) != recordmodel.RelatedConflictCode {
		t.Fatalf("expected relation conflict: %q %v %v", apperror.CodeOf(err), err, apperror.ParamsOf(err))
	}
	for _, value := range private {
		if strings.Contains(fmt.Sprint(err, apperror.ParamsOf(err)), value) {
			t.Fatalf("disclosed %q", value)
		}
	}
}

func TestProjectRelationGuardExactLimitAndLifecycle(t *testing.T) {
	f := newProjectWriteFixture(t, supplierProject)
	ctx := t.Context()
	s := f.create("supplier", supplierFields("9007199254740993.12"))
	p := f.create("purchase", purchaseRow(s, "9007199254740993.120"))
	// Both fit individually. There is deliberately no cumulative limit.
	other := f.create("purchase", purchaseRow(s, "9007199254740993.119"))
	requireGuardConflict(t, f.update("purchase", p, map[string]any{"amount": "9007199254740993.121"}), s, "9007199254740993")
	requireGuardConflict(t, f.update("supplier", s, map[string]any{"ceiling": "9007199254740993.11"}), p, other)
	low := f.create("supplier", supplierFields("10"))
	requireGuardConflict(t, f.update("purchase", p, map[string]any{"supplier": low}))
	f.expect("purchase", p, "supplier", s)
	if err := f.update("purchase", other, map[string]any{"status": "closed"}); err != nil {
		t.Fatal(err)
	}
	if err := f.app.Records.DeleteRecord(ctx, "purchase", p, f.user); err != nil {
		t.Fatal(err)
	}
	if err := f.update("supplier", s, map[string]any{"status": "disabled", "ceiling": "10"}); err != nil {
		t.Fatal(err)
	}
	_, err := f.app.Records.CreateRecord(ctx, "purchase", purchaseRow(s, "1"), f.user)
	requireGuardConflict(t, err, s, "disabled")
	requireGuardConflict(t, f.update("purchase", other, map[string]any{"status": "open"}))
	_, err = f.app.Records.RestoreRecord(ctx, "purchase", p, f.user)
	requireGuardConflict(t, err)
	if err := f.update("supplier", s, map[string]any{"status": "trial", "ceiling": "9007199254740993.12"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.Records.RestoreRecord(ctx, "purchase", p, f.user); err != nil {
		t.Fatal(err)
	}
}

func TestProjectRelationGuardVisibilityAndHiddenBlocker(t *testing.T) {
	f := newProjectWriteFixture(t, supplierProject)
	ctx := t.Context()
	s := f.create("supplier", supplierFields("123.45"))
	p := f.create("purchase", purchaseRow(s, "100"))
	missing := "absent-supplier"
	foreign, err := f.app.Records.CreateRecord(ctx, "supplier", supplierFields("111"), guardActor("another", "full"))
	if err != nil {
		t.Fatal(err)
	}
	var baseline string
	for _, tc := range []struct{ mode, id string }{{"full", missing}, {"full", foreign.RecordID}, {"no_grant", s}, {"owner", s}, {"status", s}, {"ceiling", s}, {"masked", s}, {"supplier_hidden", s}, {"amount_hidden", s}, {"status_hidden", s}} {
		actor := guardActor(f.user.TenantID, tc.mode)
		_, err := f.app.Records.CreateRecord(ctx, "purchase", purchaseRow(tc.id, "150"), actor)
		message := fmt.Sprint(apperror.KindOf(err), apperror.ParamsOf(err), err)
		if baseline == "" {
			baseline = message
		}
		if apperror.CodeOf(err) != recordmodel.RelatedUnavailableCode || message != baseline || strings.Contains(message, tc.id) {
			t.Fatalf("%s disclosed a protected relation: %q %s", tc.mode, apperror.CodeOf(err), message)
		}
		if tc.id == s {
			_, err = f.app.Records.UpdateRecord(ctx, "purchase", p, map[string]any{"note": "retained"}, actor)
			if apperror.CodeOf(err) != recordmodel.RelatedUnavailableCode {
				t.Fatalf("%s retained reference: %v", tc.mode, err)
			}
		}
	}
	actor := guardActor(f.user.TenantID, "parent_only")
	if _, err := f.app.Records.GetRecord(ctx, "purchase", p, actor); err == nil {
		t.Fatal("child must be hidden")
	}
	for _, patch := range []map[string]any{{"status": "disabled"}, {"ceiling": "99.99"}} {
		_, err := f.app.Records.UpdateRecord(ctx, "supplier", s, patch, actor)
		requireGuardConflict(t, err, p, "100.000", "purchase", "approved_supplier", "per_purchase")
	}
	f.expect("supplier", s, "status", "approved")
	f.expect("supplier", s, "ceiling", "123.45")
}

func TestProjectRelationGuardImport(t *testing.T) {
	f := newProjectWriteFixture(t, supplierProject)
	ctx := t.Context()
	s := f.create("supplier", supplierFields("10"))
	raw := []byte("supplier,amount\n" + s + ",6\n" + s + ",10.001\n")
	preview, err := f.app.Records.PreviewImport(ctx, "purchase", raw, f.user)
	if err != nil || preview.CanApply || preview.InvalidRows != 1 || !preview.Rows[0].Valid {
		t.Fatalf("preview %+v %v", preview, err)
	}
	if _, err := f.app.Records.ApplyImport(ctx, "purchase", raw, f.user); apperror.CodeOf(err) != "backend.import.invalid_rows" || len(f.rows("purchase")) != 0 {
		t.Fatalf("invalid import: %v", err)
	}
	raw = []byte(strings.Replace(string(raw), "10.001", "10.000", 1))
	for i := range 2 {
		result, replay, err := f.app.Records.ApplyImportIdempotent(ctx, "purchase", raw, "same", f.user)
		if err != nil || replay != (i == 1) || result.Created != 2 || len(f.rows("purchase")) != 2 {
			t.Fatalf("import %+v replay %t: %v", result, replay, err)
		}
	}
}

func TestProjectRelationGuardProofAndFinalBatch(t *testing.T) {
	ctx := t.Context()
	app, _, store := projectApplicationWithStore(t, supplierProject, runtimeext.ProjectExtensions{})
	f := projectWriteFixture{t, app, guardActor("tenant-primary", "full")}
	writer := recordstore.NewRecordStore(store)
	s := f.create("supplier", supplierFields("10"))
	other := f.create("supplier", supplierFields("10"))
	plan := func(id string) transactionmodel.MutationPlan {
		t.Helper()
		plan, _, err := app.Records.PlanCreateMutation(ctx, "purchase", purchaseRow(id, "8"), "", f.user)
		if err != nil {
			t.Fatal(err)
		}
		return plan
	}
	commit := func(batch ...transactionmodel.RecordMutationCommit) error {
		return writer.CommitRecordMutationBatch(ctx, f.user.TenantID, batch)
	}
	reject := func(batch ...transactionmodel.RecordMutationCommit) {
		t.Helper()
		var conflict *mutation.PolicyConflictError
		err := commit(batch...)
		if !errors.As(err, &conflict) || conflict.Code != recordmodel.RelatedConflictCode || conflict.Identifier != "" || conflict.Field != "" {
			t.Fatalf("unprotected commit: %v", err)
		}
	}
	stale := plan(s)
	if err := f.update("supplier", s, map[string]any{"name": "rename only"}); err != nil {
		t.Fatal(err)
	}
	reject(plan(other).CanonicalCommit(), stale.CanonicalCommit())
	current := plan(s)
	for _, tamper := range []func(*transactionmodel.RecordMutationCommit){
		func(c *transactionmodel.RecordMutationCommit) { c.RelatedVersions = nil },
		func(c *transactionmodel.RecordMutationCommit) { c.Record.Data["supplier"] = other },
		func(c *transactionmodel.RecordMutationCommit) { c.RelatedVersions[0].TenantID = "foreign" },
		func(c *transactionmodel.RecordMutationCommit) { c.RelatedVersions[0].Staged = true },
		func(c *transactionmodel.RecordMutationCommit) { c.Record.Data["amount"] = "10.001" },
	} {
		c := current.CanonicalCommit()
		tamper(&c)
		reject(c)
	}
	valid := current.CanonicalCommit()
	if err := writer.InsertRecord(ctx, f.user.TenantID, valid.Object, valid.Record); err == nil {
		t.Fatal("direct write bypassed guard")
	}
	disable, _, err := app.Records.PlanUpdateMutation(ctx, "supplier", s, map[string]any{"status": "disabled"}, f.user)
	if err != nil {
		t.Fatal(err)
	}
	reject(disable.CanonicalCommit(), valid)
	reject(valid, disable.CanonicalCommit())
	if len(f.rows("purchase")) != 0 {
		t.Fatal("failed batch leaked purchases")
	}
	f.expect("supplier", s, "status", "approved")
	if err := commit(valid); err != nil {
		t.Fatal(err)
	}
	closePlan, _, err := app.Records.PlanUpdateMutation(ctx, "purchase", valid.Record.RecordID, map[string]any{"status": "closed"}, f.user)
	if err != nil {
		t.Fatal(err)
	}
	if err := commit(disable.CanonicalCommit(), closePlan.CanonicalCommit()); err != nil {
		t.Fatal(err)
	}
	f.expect("supplier", s, "status", "disabled")
	f.expect("purchase", valid.Record.RecordID, "status", "closed")
}

func TestProjectRelationGuardConcurrentInsertAndDisable(t *testing.T) {
	f := newProjectWriteFixture(t, supplierProject)
	ctx := t.Context()
	s := f.create("supplier", supplierFields("10"))
	start := make(chan struct{})
	insert, disable := make(chan error, 1), make(chan error, 1)
	go func() {
		<-start
		_, err := f.app.Records.CreateRecord(ctx, "purchase", purchaseRow(s, "4"), f.user)
		insert <- err
	}()
	go func() { <-start; disable <- f.update("supplier", s, map[string]any{"status": "disabled"}) }()
	close(start)
	a, b := <-insert, <-disable
	if (a == nil) == (b == nil) {
		t.Fatalf("want exactly one success: insert=%v disable=%v", a, b)
	}
	if a == nil {
		requireGuardConflict(t, b)
		f.expect("supplier", s, "status", "approved")
		if len(f.rows("purchase")) != 1 {
			t.Fatal("missing winner")
		}
	} else {
		requireGuardConflict(t, a)
		f.expect("supplier", s, "status", "disabled")
		if len(f.rows("purchase")) != 0 {
			t.Fatal("disabled supplier has open purchase")
		}
	}
}

func TestProjectRelationGuardIntegerLimit(t *testing.T) {
	const model = `{"schema_version":"1","project":{"key":"supply","name":"Supply","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
	"objects":{"crate":{"name":"Crate","fields":{"capacity":"integer!;unit=piece"}},
	"pack":{"name":"Pack","fields":{"crate":"relation!->crate","count":"integer!;unit=piece"},
	"constraints":{"size":{"related_limit":{"relation_field":"crate","value_field":"count","limit_field":"capacity"}}}}},
	"roles":{"admin":{"name":"Admin","permissions":[]}}}`
	f := newProjectWriteFixture(t, model)
	id := f.create("crate", map[string]any{"capacity": 11})
	for _, n := range []int{11, 2} {
		f.create("pack", map[string]any{"crate": id, "count": n})
	}
	requireGuardConflict(t, f.update("crate", id, map[string]any{"capacity": 9}))
	_, err := f.app.Records.CreateRecord(t.Context(), "pack", map[string]any{"crate": id, "count": 12}, f.user)
	requireGuardConflict(t, err)
}
