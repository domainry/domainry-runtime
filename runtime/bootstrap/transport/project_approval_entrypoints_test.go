package transport_test

import (
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	schema "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

const quotationProject = `{
 "schema_version":"1",
 "project":{"key":"quotations","name":"Quotations","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"quote":{"name":"Quote","fields":{"status":"select![draft|approved]=draft","amount":"currency!","note":"text"}}},
 "roles":{"admin":{"name":"Admin","permissions":[]},
 "batch_job":{"name":"Batch","audience":"service","assignment_mode":"system_managed",
   "permissions":["quote.read;all","quote.approve;all","quote.revise;all"]}}}`

type quoteTerms struct {
	Amount string `json:"amount"`
	Note   string `json:"note"`
}

func quoteApprovals(t *testing.T) transactionProject {
	t.Helper()
	terms := func(op string) runtimeext.BusinessHandler {
		return transactionMutationAction(t, runtimeext.HandlerDescriptor{
			ObjectKey: "quote", ActionKey: "quote." + op, Kind: runtimeext.HandlerKindRecordOperation,
			ObjectCapabilities: []runtimeext.ActionObjectCapability{{ObjectKey: "quote", Operations: []string{runtimeext.ObjectCapabilityUpdate}}},
		}, func(id runtimeext.ExecutionIdentity, in quoteTerms) runtimeext.RecordMutation {
			fields := map[string]any{"amount": in.Amount, "note": in.Note}
			if op == "approve" {
				fields["status"] = "approved"
			}
			return runtimeext.RecordMutation{Operation: runtimeext.MutationUpdate, ObjectKey: "quote", RecordID: id.RecordID, Fields: fields}
		})
	}
	ext := runtimeext.ProjectExtensions{
		BusinessHandlers: []runtimeext.BusinessHandler{terms("approve"), terms("revise")},
		Definitions: runtimeext.ProjectDefinitions{
			Workflows: []schema.WorkflowSchema{
				transactionWorkflow("approve", "quote", "approve", true, "amount", "note"),
				transactionWorkflow("revise", "quote", "revise", true, "amount", "note"),
			},
			RecordPolicies: []runtimeext.RecordPolicySet{{
				ObjectKey: "quote",
				StateMachine: &runtimeext.StateMachine{Key: "approval", Field: "status", Initial: "draft", Transitions: []runtimeext.Transition{
					{From: "draft", To: "approved", ActionKey: "quote.approve", UnchangedFields: []string{"amount"}},
				}},
				FieldLocks: []runtimeext.FieldLock{{Key: "terms", StateField: "status", States: []string{"approved"}, Fields: []string{"amount"}}},
			}},
		},
	}
	return newTransactionProject(t, quotationProject, "quote", ext, "approve", "revise")
}

func TestApprovalTermsEntryPoints(t *testing.T) {
	for _, entry := range []string{"http", "agent", "workflow", "scheduler"} {
		t.Run(entry, func(t *testing.T) {
			p := quoteApprovals(t)
			id := p.create(t, map[string]any{"amount": "10.00", "note": "draft"})
			check := func(status, note string) {
				t.Helper()
				row := p.read(t, id)
				if row.Data["status"] != status || row.Data["amount"] != "10.00" || row.Data["note"] != note {
					t.Fatalf("unexpected quote: %v", row.Data)
				}
			}
			if entry == "scheduler" {
				for _, op := range []string{"approve", "revise"} {
					got, err := p.schedule(t, op, op, map[string]any{"record_id": id, "amount": "12.00", "note": "batch"})
					if apperror.CodeOf(err) != "backend.action.object_action_required" || got.ID != "" {
						t.Fatalf("scheduled record action %s: %v %v", op, got, err)
					}
					check("draft", "draft")
				}
				return
			}
			run := func(op, key, amount, want string) {
				t.Helper()
				input := map[string]any{"amount": amount, "note": key}
				if entry == "workflow" {
					input["target"] = id
					p.workflow(t, p.operator, op, key, input, want)
					return
				}
				out, err := p.invoke(t, p.operator, entry, op, id, key, input)
				if want != "" {
					if apperror.CodeOf(err) != want || len(out) != 0 {
						t.Fatalf("%s expected %s, got %v %v", key, want, err, out)
					}
				} else if err != nil || out["id"] != id {
					t.Fatalf("missing receipt for %s: %v %v", key, err, out)
				}
			}
			run("approve", "changed", "12.00", "backend.transition.field_changed")
			check("draft", "draft")
			run("approve", "accepted", "10.00", "")
			check("approved", "accepted")
			run("approve", "again", "10.00", "backend.transition.invalid_transition")
			run("revise", "locked", "11.00", "backend.policy.immutable_after_status")
			check("approved", "accepted")
			run("revise", "comment", "10.00", "")
			run("approve", "accepted", "10.00", "")
			run("approve", "changed", "12.00", "backend.transition.field_changed")
			check("approved", "comment")
		})
	}
}
