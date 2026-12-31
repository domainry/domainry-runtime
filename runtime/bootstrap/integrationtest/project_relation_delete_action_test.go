package integrationtest

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	accessfixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"
)

type closeCustomer struct {
	grant   string
	addNote bool
}

func (h closeCustomer) Descriptor() runtimeext.HandlerDescriptor {
	d := runtimeext.HandlerDescriptor{
		ActionKey: "customer.close", ObjectKey: "customer", Kind: runtimeext.HandlerKindRecordOperation, HandlerRevision: "1",
		InputType: "example.com/support.Input", OutputType: "example.com/support.Output",
		ObjectCapabilities: []runtimeext.ActionObjectCapability{
			{ObjectKey: "customer", Operations: []string{runtimeext.ObjectCapabilityDelete}},
		},
	}
	if h.grant != "" {
		d.ObjectCapabilities = append(d.ObjectCapabilities, runtimeext.ActionObjectCapability{ObjectKey: "case_note", Operations: []string{h.grant}})
	}
	return d
}
func (h closeCustomer) Invoke(ctx context.Context, exec runtimeext.ActionExecution, _ json.RawMessage) (json.RawMessage, error) {
	id := exec.Identity().RecordID
	if h.addNote {
		if _, err := exec.ApplyRecordMutation(ctx, runtimeext.RecordMutation{Operation: runtimeext.MutationCreate, ObjectKey: "case_note", Fields: map[string]any{"customer": id}}); err != nil {
			return nil, err
		}
	}
	_, err := exec.ApplyRecordMutation(ctx, runtimeext.RecordMutation{Operation: runtimeext.MutationDelete, ObjectKey: "customer", RecordID: id})
	return json.RawMessage(`{}`), err
}

func relationDeleteActor(tenant string, update bool, scope identitysdk.DataScope) principalmodel.Principal {
	perms := []string{"customer.close", "customer.read", "customer.delete", "case_note.read"}
	b := accessfixture.Bundle{Key: "operator", DataPolicies: accessfixture.DataPoliciesForPermissions(perms, "all")}
	if update {
		perms = append(perms, "case_note.update")
		b.DataPolicies = append(b.DataPolicies, accessfixture.DataPoliciesForPermissions([]string{"case_note.update"}, scope)...)
	}
	b.Permissions = perms
	for _, field := range []string{"customer", "supplier", "reviewer", "note"} {
		b.FieldPolicies = append(b.FieldPolicies, accessfixture.FieldPolicyFixture{ObjectKey: "case_note", FieldKey: field, Read: true, Write: true})
	}
	b.FieldPolicies = append(b.FieldPolicies, accessfixture.FieldPolicyFixture{ObjectKey: "customer", FieldKey: "name", Read: true, Write: true})
	return accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, TenantID: tenant, UserID: "other", OrgID: "ops", RoleKey: b.Key}}, b)
}

func TestProjectRelationDeleteRequiresChildAuthority(t *testing.T) {
	for _, tc := range []struct {
		name   string
		update bool
		scope  identitysdk.DataScope
	}{
		{"no_update", false, "all"}, {"outside_scope", true, "owner"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newProjectWriteFixture(t, nullableNoteModel(), closeCustomer{grant: runtimeext.ObjectCapabilityUpdate})
			a := f.create("customer", map[string]any{"name": "A"})
			note := f.create("case_note", map[string]any{"customer": a})
			actor := relationDeleteActor(f.user.TenantID, tc.update, tc.scope)
			for _, viaAction := range []bool{false, true} {
				var err error
				if viaAction {
					_, err = f.app.Actions.Invoke(t.Context(), actionmodel.ActionSourceHTTP, actionmodel.ActionInvocation{ObjectKey: "customer", ActionKey: "customer.close", RecordID: a, Principal: actor, IdempotencyKey: "no-grant"})
				} else {
					err = f.app.Records.DeleteRecord(t.Context(), "customer", a, actor)
				}
				if err == nil || strings.Contains(fmt.Sprint(err, apperror.ParamsOf(err)), note) {
					t.Fatalf("permission or disclosure failure action=%t: %v %v", viaAction, err, apperror.ParamsOf(err))
				}
				if tc.update && apperror.CodeOf(err) != "backend.record.outside_scope" {
					t.Fatalf("unexpected scope error: %s %v", apperror.CodeOf(err), err)
				}
				f.expect("customer", a, "name", "A")
				f.expect("case_note", note, "customer", a)
			}
		})
	}
}

func TestProjectRelationDeleteAction(t *testing.T) {
	for _, tc := range []struct {
		name    string
		handler closeCustomer
		code    string
	}{
		{"parent_only", closeCustomer{}, "backend.action.effect_authority_denied"},
		{"wrong_child_operation", closeCustomer{grant: runtimeext.ObjectCapabilityCreate}, "backend.action.effect_authority_denied"},
		{"new_reference", closeCustomer{grant: runtimeext.ObjectCapabilityCreate, addNote: true}, "backend.relation.delete_restricted"},
		{"rollback_then_retry", closeCustomer{grant: runtimeext.ObjectCapabilityUpdate}, actionmodel.AcceptanceFailureInjectedCode},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newProjectWriteFixture(t, nullableNoteModel(), tc.handler)
			a := f.create("customer", map[string]any{"name": "A"})
			var note string
			if !tc.handler.addNote {
				note = f.create("case_note", map[string]any{"customer": a, "reviewer": a})
			}
			invoke := func(ctx context.Context) (actionmodel.ActionInvocationResult, error) {
				return f.app.Actions.Invoke(ctx, actionmodel.ActionSourceHTTP, actionmodel.ActionInvocation{ObjectKey: "customer", RecordID: a, ActionKey: "customer.close", Principal: f.user, IdempotencyKey: "close"})
			}
			ctx := t.Context()
			if tc.code == actionmodel.AcceptanceFailureInjectedCode {
				ctx = actionmodel.WithAcceptanceFailurePoint(ctx, actionmodel.AcceptanceFailureBeforeCommit)
			}
			if _, err := invoke(ctx); apperror.CodeOf(err) != tc.code {
				t.Fatalf("want %s got %s %v %v", tc.code, apperror.CodeOf(err), err, apperror.ParamsOf(err))
			}
			f.expect("customer", a, "name", "A")
			if tc.handler.addNote {
				if len(f.rows("case_note")) != 0 {
					t.Fatal("orphan created")
				}
				return
			}
			f.expect("case_note", note, "customer", a)
			f.expect("case_note", note, "reviewer", a)
			if tc.code != actionmodel.AcceptanceFailureInjectedCode {
				return
			}
			if _, err := invoke(t.Context()); err != nil {
				t.Fatalf("retry %s %v", apperror.CodeOf(err), err)
			}
			f.expect("case_note", note, "customer", nil)
			f.expect("case_note", note, "reviewer", nil)
			if len(f.rows("customer")) != 0 {
				t.Fatal("customer retained")
			}
		})
	}
}
