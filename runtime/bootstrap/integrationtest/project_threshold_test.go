package integrationtest

import (
	"strings"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	accessfixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"
)

func thresholdProject() (string, runtimeext.ProjectExtensions) {
	extensions := purchaseExtensions(false)
	extensions.Definitions.RecordPolicies = []runtimeext.RecordPolicySet{{
		ObjectKey: "purchase", ThresholdPermissions: []runtimeext.ThresholdPermission{{
			Key: "high_value", Field: "amount", Operator: runtimeext.CompareGT, Threshold: "5000.00", Permission: "purchase.approve",
		}},
	}}
	source := strings.NewReplacer(`"amount":"currency!"`, `"amount":"currency"`,
		`"status":"select![draft|submitted|approved]=draft"`, `"status":"select![draft|submitted|approved|active|deleted]=draft","deleted_at":"datetime","deleted_by":"text"`,
		`"name":"Purchase"`, `"name":"Purchase","lifecycle_policy":{"mode":"soft_delete_only"}`).Replace(purchasePolicyProject)
	return source, extensions
}

func TestProjectThresholdChecksOriginalActorAndScopedWriteOnSQLite(t *testing.T) {
	ctx := t.Context()
	source, extensions := thresholdProject()
	app, objects := projectApplicationFixture(t, source, extensions)
	actor := func(id string, approvalScope identitysdk.DataScope) principalmodel.Principal {
		perms := []string{"purchase.read", "purchase.create", "purchase.update", "purchase.submit", "purchase.import", "purchase.delete"}
		bundle := accessfixture.Bundle{Key: "staff", Permissions: perms, DataPolicies: accessfixture.DataPoliciesForPermissions(perms, "all")}
		if approvalScope != "" {
			bundle.Permissions = append(bundle.Permissions, "purchase.approve")
			bundle.DataPolicies = append(bundle.DataPolicies, accessfixture.DataPoliciesForPermissions([]string{"purchase.approve"}, approvalScope)...)
		}
		for _, object := range objects {
			for _, f := range object.Fields {
				bundle.FieldPolicies = append(bundle.FieldPolicies, accessfixture.FieldPolicyFixture{ObjectKey: object.Key, FieldKey: f.Key, Read: true, Write: true})
			}
		}
		return accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, TenantID: "tenant-primary", UserID: id, RoleKey: "staff", OrgID: "sales"}}, bundle)
	}
	employee, manager, restricted := actor("employee", ""), actor("manager", "all"), actor("restricted", "owner")
	const denied = "backend.policy.threshold_permission_required"
	expectDenied := func(err error) {
		t.Helper()
		if apperror.CodeOf(err) != denied {
			t.Fatalf("want %s, got %v (%s)", denied, err, apperror.CodeOf(err))
		}
	}
	create := func(p principalmodel.Principal, amount string) (recordmodel.Record, error) {
		return app.Records.CreateRecord(ctx, "purchase", map[string]any{"amount": amount}, p)
	}
	csv := []byte("amount,note\n5000.00,ordinary\n5000.01,high\n")
	preview, err := app.Records.PreviewImport(ctx, "purchase", csv, employee)
	if err != nil || preview.CanApply || preview.InvalidRows != 1 || len(preview.Rows) != 2 || !preview.Rows[0].Valid || len(preview.Rows[1].Issues) != 1 || preview.Rows[1].Issues[0].Code != denied {
		t.Fatalf("threshold preview: %+v err=%v", preview, err)
	}
	if _, err := app.Records.ApplyImport(ctx, "purchase", csv, employee); apperror.CodeOf(err) != "backend.import.invalid_rows" {
		t.Fatalf("apply import: %v", err)
	}
	_, err = create(employee, "5000.01")
	expectDenied(err)
	list, err := app.Records.ListRecords(ctx, "purchase", recordmodel.RecordListQuery{}, employee)
	if err != nil || len(list.Items) != 0 {
		t.Fatalf("forbidden writes persisted: %+v %v", list, err)
	}
	low, err := create(employee, "5000.00")
	if err != nil {
		t.Fatal(err)
	}
	_, err = app.Records.UpdateRecord(ctx, "purchase", low.RecordID, map[string]any{"amount": "5000.01"}, employee)
	expectDenied(err)
	high, err := create(restricted, "5000.01")
	if err != nil {
		t.Fatalf("owner grant on create: %v", err)
	}
	if _, err := app.Records.UpdateRecord(ctx, "purchase", high.RecordID, map[string]any{"note": "own"}, restricted); err != nil {
		t.Fatalf("owner grant: %v", err)
	}
	order, err := create(manager, "5000.01")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []principalmodel.Principal{employee, restricted} {
		for _, patch := range []map[string]any{{"amount": "0.00"}, {"amount": nil}, {"note": "attempt"}} {
			_, err := app.Records.UpdateRecord(ctx, "purchase", order.RecordID, patch, p)
			expectDenied(err)
		}
		expectDenied(app.Records.DeleteRecord(ctx, "purchase", order.RecordID, p))
		for _, source := range []actionmodel.ActionSource{actionmodel.ActionSourceHTTP, actionmodel.ActionSourceAgent, actionmodel.ActionSourceWorkflow} {
			_, err := app.Actions.Invoke(ctx, source, actionmodel.ActionInvocation{
				ObjectKey: "purchase", RecordID: order.RecordID, ActionKey: "purchase.submit", Principal: p, IdempotencyKey: "attempt-" + p.UserID + "-" + string(source),
			})
			expectDenied(err)
		}
	}
	original, err := app.Records.GetRecord(ctx, "purchase", order.RecordID, manager)
	if err != nil || original.Data["status"] != "draft" || original.Data["amount"] != "5000.01" || original.Data["note"] != nil {
		t.Fatalf("unauthorized modification: %+v %v", original, err)
	}
	if err := app.Records.DeleteRecord(ctx, "purchase", order.RecordID, manager); err != nil {
		t.Fatal(err)
	}
	_, err = app.Records.RestoreRecord(ctx, "purchase", order.RecordID, employee)
	expectDenied(err)
	if _, err := app.Records.RestoreRecord(ctx, "purchase", order.RecordID, manager); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Records.UpdateRecord(ctx, "purchase", order.RecordID, map[string]any{"amount": "5000.00"}, manager); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Records.UpdateRecord(ctx, "purchase", order.RecordID, map[string]any{"note": "ok"}, employee); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Records.ApplyImport(ctx, "purchase", csv, manager); err != nil {
		t.Fatal(err)
	}
}
