package action

import (
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

func TestRecordOperationGrantsAreIndependent(t *testing.T) {
	const object = "budget"
	effect := []definitionmodel.ActionObjectEffect{{ObjectKey: object}}
	execution := &businessActionExecution{action: definitionmodel.ActionSchema{
		EffectSet: &definitionmodel.ActionEffectSet{Read: effect, Write: effect},
	}}
	queries := []runtimeext.RecordQuery{
		{Operation: runtimeext.QueryGet, ObjectKey: object, RecordID: "one"},
		{Operation: runtimeext.QueryGetForUpdate, ObjectKey: object, RecordID: "one"},
		{Operation: runtimeext.QueryList, ObjectKey: object},
		{Operation: runtimeext.QueryExists, ObjectKey: object},
		{Operation: runtimeext.QueryCount, ObjectKey: object},
	}
	mutations := []runtimeext.RecordMutation{
		{Operation: runtimeext.MutationCreate, ObjectKey: object},
		{Operation: runtimeext.MutationUpdate, ObjectKey: object, RecordID: "one"},
		{Operation: runtimeext.MutationConditionalUpdate, ObjectKey: object, RecordID: "one", ExpectedUpdatedAt: "revision"},
		{Operation: runtimeext.MutationDelete, ObjectKey: object, RecordID: "one"},
		{Operation: runtimeext.MutationRestore, ObjectKey: object, RecordID: "one"},
	}
	grants := []string{"", runtimeext.ObjectCapabilityOptional, runtimeext.ObjectCapabilityConditionalUpdateMany, runtimeext.ObjectCapabilityLedgerBalance}
	for _, q := range queries {
		grants = append(grants, string(q.Operation))
	}
	for _, m := range mutations {
		grants = append(grants, string(m.Operation))
	}
	for _, grant := range grants {
		execution.objectGrants = nil
		if grant != "" {
			execution.objectGrants = []runtimeext.ActionObjectCapability{{ObjectKey: object, Operations: []string{grant}}}
		}
		for _, q := range queries {
			want := grant == string(q.Operation) || grant == runtimeext.ObjectCapabilityOptional && q.Operation == runtimeext.QueryGet
			if execution.allowsQuery(q) != want {
				t.Errorf("grant %q, query %q: want allowed=%t", grant, q.Operation, want)
			}
			if !want {
				if _, err := execution.QueryRecords(t.Context(), q); apperror.CodeOf(err) != "backend.action.effect_authority_denied" {
					t.Errorf("grant %q, query %q: %v", grant, q.Operation, err)
				}
			}
		}
		for _, m := range mutations {
			if grant == string(m.Operation) {
				continue
			}
			if _, err := execution.ApplyRecordMutation(t.Context(), m); apperror.CodeOf(err) != "backend.action.effect_authority_denied" {
				t.Errorf("grant %q, mutation %q: %v", grant, m.Operation, err)
			}
		}
	}
}
