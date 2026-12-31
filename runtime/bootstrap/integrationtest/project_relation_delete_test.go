package integrationtest

import (
	"strings"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
)

func noteDeleteModel() string {
	return strings.Replace(associationProject, `"note":"text"`, `"note":"text","reviewer":"relation->customer"`, 1)
}

func nullableNoteModel() string {
	return strings.Replace(noteDeleteModel(), `"name":"Note"`, `"name":"Note","field_policies":{"customer":{"on_delete":"set_null"},"reviewer":{"on_delete":"set_null"},"supplier":{"on_delete":"set_null"}}`, 1)
}

func TestProjectRelationDeleteRestrictsHardAndSoftByDefault(t *testing.T) {
	f := newProjectWriteFixture(t, noteDeleteModel())
	a := f.create("customer", map[string]any{"name": "A"})
	b := f.create("supplier", map[string]any{"name": "B"})
	note := f.create("case_note", map[string]any{"customer": a, "supplier": b})
	for key, id := range map[string]string{"customer": a, "supplier": b} {
		if err := f.app.Records.DeleteRecord(t.Context(), key, id, f.user); apperror.CodeOf(err) != "backend.relation.delete_restricted" {
			t.Fatalf("delete %s want restrict, got %v", key, err)
		}
		f.expect("case_note", note, key, id)
	}
	f.expect("supplier", b, "status", "active")
	f.expect("customer", a, "name", "A")
}

func TestProjectRelationDeleteClearsBothFieldsInOneUpdate(t *testing.T) {
	f := newProjectWriteFixture(t, nullableNoteModel())
	a := f.create("customer", map[string]any{"name": "A"})
	b := f.create("supplier", map[string]any{"name": "B"})
	note := f.create("case_note", map[string]any{"note": "retain", "customer": a, "reviewer": a, "supplier": b})
	if err := f.app.Records.DeleteRecord(t.Context(), "customer", a, f.user); err != nil {
		t.Fatal(err)
	}
	f.expect("case_note", note, "customer", nil)
	f.expect("case_note", note, "reviewer", nil)
	f.expect("case_note", note, "supplier", b)
	f.expect("case_note", note, "note", "retain")
	if err := f.app.Records.DeleteRecord(t.Context(), "supplier", b, f.user); err != nil {
		t.Fatal(err)
	}
	f.expect("case_note", note, "supplier", nil)
}

func TestProjectRelationDeleteChecksFinalNoteContext(t *testing.T) {
	policy := runtimeext.RecordPolicySet{ObjectKey: "case_note", AtLeastOneOf: []runtimeext.AtLeastOneOf{{Key: "context", Fields: []string{"supplier", "customer"}}}}
	f := projectWithExtensions(t, nullableNoteModel(), runtimeext.ProjectExtensions{Definitions: runtimeext.ProjectDefinitions{RecordPolicies: []runtimeext.RecordPolicySet{policy}}})
	a := f.create("customer", map[string]any{"name": "A"})
	b := f.create("supplier", map[string]any{"name": "B"})
	one := f.create("case_note", map[string]any{"customer": a, "supplier": b})
	two := f.create("case_note", map[string]any{"customer": a})
	if err := f.app.Records.DeleteRecord(t.Context(), "customer", a, f.user); err == nil {
		t.Fatal("last context was removed")
	}
	f.expect("customer", a, "name", "A")
	f.expect("case_note", one, "customer", a)
	f.expect("case_note", two, "customer", a)
	if err := f.update("case_note", two, map[string]any{"supplier": b}); err != nil {
		t.Fatal(err)
	}
	if err := f.app.Records.DeleteRecord(t.Context(), "customer", a, f.user); err != nil {
		t.Fatal(err)
	}
	f.expect("case_note", one, "customer", nil)
	f.expect("case_note", two, "customer", nil)
}

func TestProjectRelationDeleteChildLocks(t *testing.T) {
	source := strings.Replace(nullableNoteModel(), `"note":"text"`, `"note":"text","status":"select![open|closed]=open"`, 1)
	for _, tc := range []struct{ name, code string }{
		{"lock", "backend.policy.immutable_after_status"},
		{"immutable", "backend.record.lifecycle_state_immutable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := source
			var ext runtimeext.ProjectExtensions
			if tc.name == "lock" {
				ext.Definitions.RecordPolicies = []runtimeext.RecordPolicySet{{ObjectKey: "case_note", FieldLocks: []runtimeext.FieldLock{{Key: "terms", StateField: "status", States: []string{"closed"}, Fields: []string{"customer"}}}}}
			} else {
				model = strings.Replace(model, `"name":"Note"`, `"name":"Note","lifecycle_policy":{"mode":"immutable_after_state","state_field":"status","immutable_states":["closed"]}`, 1)
			}
			f := projectWithExtensions(t, model, ext)
			a := f.create("customer", map[string]any{"name": "A"})
			open := f.create("case_note", map[string]any{"customer": a})
			locked := f.create("case_note", map[string]any{"customer": a, "status": "closed"})
			if err := f.app.Records.DeleteRecord(t.Context(), "customer", a, f.user); apperror.CodeOf(err) != tc.code {
				t.Fatalf("want %s got %s %v", tc.code, apperror.CodeOf(err), err)
			}
			f.expect("customer", a, "name", "A")
			f.expect("case_note", open, "customer", a)
			f.expect("case_note", locked, "customer", a)
		})
	}
}

func TestProjectRelationDeleteOneAuditAndReplay(t *testing.T) {
	f := newProjectWriteFixture(t, nullableNoteModel())
	a := f.create("customer", map[string]any{"name": "A"})
	note := f.create("case_note", map[string]any{"customer": a, "reviewer": a})
	plans, err := f.app.Records.PlanDeleteMutation(t.Context(), "customer", a, "", f.user)
	if err != nil || len(plans) != 2 {
		t.Fatalf("plans=%d err=%v", len(plans), err)
	}
	clear := plans[0].CanonicalCommit()
	if clear.Record.RecordID != note || clear.Audit == nil || clear.Audit.Event != "record_updated" || len(clear.Predicates) != 2 || clear.Optimistic.ExpectedUpdatedAt == "" {
		t.Fatalf("missing audit, version or link predicates %+v", clear)
	}
	for _, check := range clear.Predicates {
		if check.Operator != "eq" || check.Value != a || clear.Audit.Before[check.Field] != a || clear.Audit.After[check.Field] != nil {
			t.Fatalf("invalid condition or audit %+v", check)
		}
	}
	for _, want := range []bool{false, true} {
		got, err := f.app.Records.DeleteRecordExpectedIdempotent(t.Context(), "customer", a, "", "delete-customer", f.user)
		if err != nil || got != want {
			t.Fatalf("replayed=%t want %t err=%v", got, want, err)
		}
	}
	f.expect("case_note", note, "customer", nil)
	f.expect("case_note", note, "reviewer", nil)
}

func TestProjectRelationDeleteConcurrentCreate(t *testing.T) {
	f := newProjectWriteFixture(t, noteDeleteModel())
	ctx := t.Context()
	a := f.create("customer", map[string]any{"name": "A"})
	start := make(chan struct{})
	added, removed := make(chan error, 1), make(chan error, 1)
	go func() {
		<-start
		_, err := f.app.Records.CreateRecord(ctx, "case_note", map[string]any{"customer": a}, f.user)
		added <- err
	}()
	go func() { <-start; removed <- f.app.Records.DeleteRecord(ctx, "customer", a, f.user) }()
	close(start)
	addErr, delErr := <-added, <-removed
	if (addErr == nil) == (delErr == nil) {
		t.Fatalf("expected one success: create=%v delete=%v", addErr, delErr)
	}
	if delErr != nil && apperror.CodeOf(delErr) != "backend.relation.delete_restricted" {
		t.Fatalf("delete %s %v", apperror.CodeOf(delErr), delErr)
	}
	if addErr != nil && apperror.CodeOf(addErr) != "backend.relation.record_missing" {
		t.Fatalf("create %s %v", apperror.CodeOf(addErr), addErr)
	}
	parents, children := f.rows("customer"), f.rows("case_note")
	if len(parents) != len(children) || (addErr == nil) != (len(children) == 1) {
		t.Fatalf("parents=%d children=%d", len(parents), len(children))
	}
}
