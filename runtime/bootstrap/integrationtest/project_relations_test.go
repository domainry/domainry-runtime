package integrationtest

import (
	"fmt"
	"strings"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	accessfixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"
)

const associationProject = `{
 "schema_version":"1","project":{"key":"support","name":"Support","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{
 "case_note":{"name":"Note","fields":{"note":"text","supplier":"relation->supplier","customer":"relation->customer"}},
 "supplier":{"name":"Supplier","lifecycle_policy":{"mode":"soft_delete_only"},"fields":{"name":"text!","status":"select![active|deleted]=active","deleted_at":"datetime","deleted_by":"text"}},
 "customer":{"name":"Customer","fields":{"name":"text!"}}},
 "roles":{"admin":{"name":"Admin","permissions":[]}}}`

func contextPolicy() runtimeext.RecordPolicySet {
	return runtimeext.RecordPolicySet{ObjectKey: "case_note", AtLeastOneOf: []runtimeext.AtLeastOneOf{{Key: "context", Fields: []string{"customer", "supplier"}}}}
}

func TestProjectAtLeastOneOfChecksEveryReferenceAndRetainedAccess(t *testing.T) {
	ctx := t.Context()
	policy := contextPolicy()
	records, obj, _ := projectFieldFixture(t, associationProject, policy)
	user := func(tenant string, readSupplier bool) principalmodel.Principal {
		permissions := []string{"case_note.create", "case_note.update", "case_note.read", "case_note.import", "supplier.create", "supplier.delete", "supplier.update", "customer.create", "customer.read"}
		if readSupplier {
			permissions = append(permissions, "supplier.read")
		}
		bundle := accessfixture.Bundle{Key: "worker", Permissions: permissions, DataPolicies: accessfixture.DataPoliciesForPermissions(permissions, "all")}
		for key, fields := range map[string][]string{"case_note": {"note", "supplier", "customer"}, "supplier": {"name", "status", "deleted_at", "deleted_by"}, "customer": {"name"}} {
			for _, field := range fields {
				bundle.FieldPolicies = append(bundle.FieldPolicies, accessfixture.FieldPolicyFixture{ObjectKey: key, FieldKey: field, Read: true, Write: true})
			}
		}
		return accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, TenantID: tenant, UserID: "operator", OrgID: "sales", RoleKey: "worker"}}, bundle)
	}
	full := user("tenant-primary", true)
	restricted := user("tenant-primary", false)
	target := func(key string, actor principalmodel.Principal) string {
		t.Helper()
		r, err := records.CreateRecord(ctx, key, map[string]any{"name": "Primary"}, actor)
		if err != nil {
			t.Fatal(err)
		}
		return r.RecordID
	}
	customer, supplier := target("customer", full), target("supplier", full)
	foreign := target("customer", user("tenant-foreign", true))
	for _, tc := range []struct {
		name  string
		actor principalmodel.Principal
		data  map[string]any
		code  string
	}{
		{"empty", full, map[string]any{"note": "unattached"}, "backend.policy.relation_context_required"},
		{"wrong_id", full, map[string]any{"customer": "missing"}, "backend.relation.record_missing"},
		{"wrong_tenant", full, map[string]any{"customer": foreign}, "backend.relation.record_missing"},
		{"second_invalid", full, map[string]any{"customer": customer, "supplier": "missing"}, "backend.relation.record_missing"},
		{"no_grant", restricted, map[string]any{"supplier": supplier}, "backend.record.outside_scope"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := records.CreateRecord(ctx, obj.Key, tc.data, tc.actor); apperror.CodeOf(err) != tc.code {
				t.Fatalf("got %q, %v", apperror.CodeOf(err), err)
			}
		})
	}
	both, err := records.CreateRecord(ctx, obj.Key, map[string]any{"customer": customer, "supplier": supplier}, full)
	if err != nil {
		t.Fatalf("two references are allowed: %v", err)
	}
	update := func(p principalmodel.Principal, patch map[string]any) error {
		_, err := records.UpdateRecord(ctx, obj.Key, both.RecordID, patch, p)
		return err
	}
	for _, patch := range []map[string]any{{"note": "access revoked"}, {"customer": nil}} {
		if err := update(restricted, patch); apperror.CodeOf(err) != "backend.record.outside_scope" || strings.Contains(fmt.Sprint(apperror.ParamsOf(err), err), supplier) {
			t.Fatalf("retained hidden relation: %v %v", err, apperror.ParamsOf(err))
		}
	}
	if err := update(restricted, map[string]any{"supplier": nil}); err != nil {
		t.Fatalf("clear revoked reference, retain readable one: %v", err)
	}
	if err := update(full, map[string]any{"customer": nil}); apperror.CodeOf(err) != "backend.policy.relation_context_required" {
		t.Fatalf("clear last: %v", err)
	}
	if err := update(full, map[string]any{"customer": nil, "supplier": supplier}); err != nil {
		t.Fatal(err)
	}
	csv := []byte("note,customer,supplier\nvalid," + customer + ",\nmissing,,\nforeign," + foreign + ",\ndenied,," + supplier + "\n")
	preview, err := records.PreviewImport(ctx, obj.Key, csv, restricted)
	if err != nil || preview.CanApply || preview.InvalidRows != 3 || len(preview.Rows) != 4 || !preview.Rows[0].Valid {
		t.Fatalf("relation preview: %+v err=%v", preview, err)
	}
	if _, err := records.ApplyImport(ctx, obj.Key, csv, restricted); apperror.CodeOf(err) != "backend.import.invalid_rows" {
		t.Fatalf("invalid batch: %v", err)
	}
	page, err := records.ListRecords(ctx, obj.Key, recordmodel.RecordListQuery{}, full)
	if err != nil || len(page.Items) != 1 || page.Items[0].Data["supplier"] != supplier {
		t.Fatalf("unexpected rows: %v %v", page.Items, err)
	}
	if err := records.DeleteRecord(ctx, "supplier", supplier, full); apperror.CodeOf(err) != "backend.relation.delete_restricted" {
		t.Fatalf("referenced supplier: %v", err)
	}
	if err := update(restricted, map[string]any{"supplier": nil, "customer": customer}); err != nil {
		t.Fatalf("replace revoked reference: %v", err)
	}
	if err := records.DeleteRecord(ctx, "supplier", supplier, full); err != nil {
		t.Fatal(err)
	}
	if _, err := records.CreateRecord(ctx, obj.Key, map[string]any{"supplier": supplier}, full); apperror.CodeOf(err) != "backend.relation.record_missing" {
		t.Fatalf("deleted supplier accepted: %v", err)
	}
	if err := update(full, map[string]any{"supplier": supplier}); apperror.CodeOf(err) != "backend.relation.record_missing" {
		t.Fatalf("deleted supplier reassigned: %v", err)
	}
}
