package integrationtest

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	accessfixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"
)

func restorableBookingProject() string {
	source := strings.NewReplacer(`"name":"Booking"`, `"name":"Booking","lifecycle_policy":{"mode":"soft_delete_only","restore_status":"confirmed"}`,
		`"building":"text!"`, `"building":"text!","deleted_at":"datetime","deleted_by":"text"`).Replace(bookingProject)
	return source
}

func TestProjectRestoreStatusRechecksReservationOnSQLite(t *testing.T) {
	ctx := t.Context()
	source := restorableBookingProject()
	records, obj, actor := projectFieldFixture(t, source)
	slot := func() map[string]any { return bookingSlot("east", "101", "09:00:00Z", "10:00:00Z") }
	for _, field := range []string{"status", "deleted_by", "deleted_at"} {
		in := slot()
		in[field] = map[string]string{"status": "deleted", "deleted_by": "staff", "deleted_at": "2026-01-01T00:00:00Z"}[field]
		if _, err := records.CreateRecord(ctx, obj.Key, in, actor); apperror.CodeOf(err) != "backend.policy.lifecycle_operation_required" {
			t.Fatalf("creation accepted marker %s: %v", field, err)
		}
	}
	old, err := records.CreateRecord(ctx, obj.Key, slot(), actor)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := records.UpdateRecord(ctx, obj.Key, old.RecordID, map[string]any{"status": "deleted"}, actor); apperror.CodeOf(err) != "backend.policy.lifecycle_operation_required" {
		t.Fatalf("status patch bypassed delete: %v", err)
	}
	if err := records.DeleteRecord(ctx, obj.Key, old.RecordID, actor); err != nil {
		t.Fatal(err)
	}
	if _, err := records.UpdateRecord(ctx, obj.Key, old.RecordID, map[string]any{"status": "confirmed", "deleted_by": nil, "deleted_at": nil}, actor); err == nil {
		t.Fatal("status patch bypassed restore")
	}
	replacement, err := records.CreateRecord(ctx, obj.Key, slot(), actor)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := records.RestoreRecord(ctx, obj.Key, old.RecordID, actor); apperror.CodeOf(err) != "backend.policy.temporal_exclusion" {
		t.Fatalf("reservation conflict: %v", err)
	}
	if err := records.DeleteRecord(ctx, obj.Key, replacement.RecordID, actor); err != nil {
		t.Fatal(err)
	}
	restored, err := records.RestoreRecord(ctx, obj.Key, old.RecordID, actor)
	if err != nil || restored.Deleted || restored.Data["status"] != "confirmed" {
		t.Fatalf("failed restore consumed deleted row: %+v %v", restored, err)
	}
	got, err := records.GetRecord(ctx, obj.Key, old.RecordID, actor)
	if err != nil || got.Deleted || got.Data["status"] != "confirmed" || got.Data["deleted_at"] != "" || got.Data["deleted_by"] != "" {
		t.Fatalf("persisted markers: %+v %v", got, err)
	}
}

type lifecycleOperation struct {
	key       string
	operation runtimeext.MutationOperation
}

func (h lifecycleOperation) Descriptor() runtimeext.HandlerDescriptor {
	d := purchaseTransition{key: h.key}.Descriptor()
	d.ObjectCapabilities = []runtimeext.ActionObjectCapability{{ObjectKey: "purchase", Operations: []string{string(h.operation)}}}
	return d
}
func (h lifecycleOperation) Invoke(ctx context.Context, exec runtimeext.ActionExecution, _ json.RawMessage) (json.RawMessage, error) {
	_, err := exec.ApplyRecordMutation(ctx, runtimeext.RecordMutation{Operation: h.operation, ObjectKey: "purchase", RecordID: exec.Identity().RecordID})
	return json.RawMessage(`{}`), err
}

func TestProjectRestoreRequiresBoundActionAndLiveUniqueKey(t *testing.T) {
	ctx := t.Context()
	source := strings.Replace(conditionalUniqueProject, `"mode":"soft_delete_only"`, `"mode":"soft_delete_only","restore_status":"pending"`, 1)
	extensions := runtimeext.ProjectExtensions{BusinessHandlers: []runtimeext.BusinessHandler{
		lifecycleOperation{"retire", runtimeext.MutationDelete}, lifecycleOperation{"reopen", runtimeext.MutationRestore},
	}, Definitions: runtimeext.ProjectDefinitions{RecordPolicies: []runtimeext.RecordPolicySet{{
		ObjectKey: "purchase", StateMachine: &runtimeext.StateMachine{Key: "life", Field: "status", Initial: "active", Transitions: []runtimeext.Transition{
			{From: "active", To: "deleted", ActionKey: "purchase.retire"}, {From: "deleted", To: "pending", ActionKey: "purchase.reopen"},
		}},
	}}}}
	app, objects := projectApplicationFixture(t, source, extensions)
	permissions := []string{"purchase.read", "purchase.create", "purchase.update", "purchase.delete", "purchase.retire", "purchase.reopen"}
	b := accessfixture.Bundle{Key: "staff", Permissions: permissions, DataPolicies: accessfixture.DataPoliciesForPermissions(permissions, "all")}
	for _, f := range objects[0].Fields {
		b.FieldPolicies = append(b.FieldPolicies, accessfixture.FieldPolicyFixture{ObjectKey: "purchase", FieldKey: f.Key, Read: true, Write: true})
	}
	actor := accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, TenantID: "tenant-primary", UserID: "user", RoleKey: "staff", OrgID: "sales"}}, b)
	create := func() string {
		t.Helper()
		r, err := app.Records.CreateRecord(ctx, "purchase", map[string]any{"region": "east", "code": "A"}, actor)
		if err != nil {
			t.Fatal(err)
		}
		return r.RecordID
	}
	action := func(id, key, request string) error {
		_, err := app.Actions.Invoke(ctx, actionmodel.ActionSourceHTTP, actionmodel.ActionInvocation{ObjectKey: "purchase", RecordID: id, ActionKey: "purchase." + key, Principal: actor, IdempotencyKey: request})
		return err
	}
	first := create()
	if err := app.Records.DeleteRecord(ctx, "purchase", first, actor); apperror.CodeOf(err) != "backend.transition.action_required" {
		t.Fatalf("ordinary delete: %v", err)
	}
	if err := action(first, "retire", "first"); err != nil {
		t.Fatalf("retire: %v", err)
	}
	if _, err := app.Records.RestoreRecord(ctx, "purchase", first, actor); apperror.CodeOf(err) != "backend.transition.action_required" {
		t.Fatalf("ordinary restore: %v", err)
	}
	second := create()
	if err := action(first, "reopen", "occupied"); apperror.CodeOf(err) != "backend.unique.conditional" {
		t.Fatalf("reopen with conflicting code: %v", err)
	}
	if err := action(second, "retire", "second"); err != nil {
		t.Fatal(err)
	}
	if err := action(first, "reopen", "released"); err != nil {
		t.Fatalf("reopen: %v", err)
	}
	got, err := app.Records.GetRecord(ctx, "purchase", first, actor)
	if err != nil || got.Data["status"] != "pending" || got.Deleted {
		t.Fatalf("restored state: %+v %v", got, err)
	}
}
