package transport_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	schema "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	schedulersdk "github.com/domainry/domainry-scheduler-sdk"
)

const collectionsProject = `{
 "schema_version":"1",
 "project":{"key":"collections","name":"Collections","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{
  "invoice":{"name":"Invoice","fields":{
    "queue":"select![local|export]", "priority":"integer!", "sequence":"integer!",
    "status":"select![waiting|assigned]=waiting","collector":"text"}},
  "payments":{"name":"Payments","fields":{"amount":"currency!"},"capabilities":{},
    "lifecycle_policy":{"mode":"append_only"},
    "ledger_policy":{"account_object":"invoice","integrity":"sha256_chain","signature":"none"},
    "field_policies":{"amount":{"numeric":{"precision":21,"scale":2,"currency_code":"CNY"}}}}
 },
 "roles":{"admin":{"name":"Admin","permissions":[]},
 "batch_job":{"name":"Collections job","audience":"service","assignment_mode":"system_managed","permissions":[
   "invoice.read;all","invoice.take;all","invoice.reconcile;all"]}}}`

type paymentInput struct {
	Source string `json:"source"`
}

type collectionAction struct {
	op       string
	onReplay func(string, runtimeext.LedgerReplayResult)
}

func (h collectionAction) Descriptor() runtimeext.HandlerDescriptor {
	d := runtimeext.HandlerDescriptor{
		ActionKey: "invoice." + h.op, ObjectKey: "invoice", HandlerRevision: "1", Kind: runtimeext.HandlerKindObjectOperation,
		InputType: "example.com/collections.Empty", OutputType: "example.com/collections.Receipt",
	}
	switch h.op {
	case "take":
		d.OrderedClaim = &runtimeext.OrderedClaimCapability{
			QueueField: "queue", QueueValue: "local", StatusField: "status", EligibleStatuses: []string{"waiting"},
			PriorityField: "priority", SequenceField: "sequence", ClaimedStatus: "assigned", ClaimedByField: "collector",
		}
	case "collect":
		d.Kind = runtimeext.HandlerKindRecordOperation
		d.InputType = runtimeext.TypeIdentity[paymentInput]()
		d.PayloadFields = runtimeext.TypedPayloadFields[paymentInput]()
		d.ObjectCapabilities = []runtimeext.ActionObjectCapability{{ObjectKey: "payments", Operations: []string{runtimeext.ObjectCapabilityLedgerPost}}}
	case "reconcile":
		d.ObjectCapabilities = []runtimeext.ActionObjectCapability{{ObjectKey: "payments", Operations: []string{runtimeext.ObjectCapabilityLedgerReplay}}}
	}
	return d
}

func (h collectionAction) Invoke(ctx context.Context, exec runtimeext.ActionExecution, input json.RawMessage) (json.RawMessage, error) {
	switch h.op {
	case "take":
		claim, err := runtimeext.ClaimNext(ctx, exec)
		if err != nil {
			return nil, err
		}
		return json.Marshal(claim)
	case "collect":
		var in paymentInput
		if err := json.Unmarshal(input, &in); err != nil {
			return nil, err
		}
		got, err := runtimeext.StageLedgerEntry(ctx, exec, runtimeext.LedgerEntryRequest{
			LedgerKey: "payments", SourceReference: in.Source, BusinessKey: "principal", EntryKind: "payment",
			Direction: "increase", BalanceBucket: "cash", Currency: "CNY", Amount: "17.20",
			BusinessAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), RuleVersion: "1",
		})
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]string{"entry_id": got.EntryID})
	case "reconcile":
		got, err := runtimeext.ReplayLedger(ctx, exec, runtimeext.LedgerReadRequest{LedgerKey: "payments"})
		if err != nil {
			return nil, err
		}
		if h.onReplay != nil {
			h.onReplay(exec.Principal().UserID, got)
		}
		return json.Marshal(got)
	}
	return nil, &runtimeext.BusinessError{Class: runtimeext.BusinessErrorBadRequest, Code: "invoice.invalid_operation"}
}

func collections(t *testing.T, onReplay func(string, runtimeext.LedgerReplayResult)) transactionProject {
	t.Helper()
	ext := runtimeext.ProjectExtensions{
		BusinessHandlers: []runtimeext.BusinessHandler{
			collectionAction{op: "take"}, collectionAction{op: "collect"}, collectionAction{op: "reconcile", onReplay: onReplay},
		},
		Definitions: runtimeext.ProjectDefinitions{Workflows: []schema.WorkflowSchema{
			transactionWorkflow("assign", "invoice", "take", false),
			transactionWorkflow("receive", "invoice", "collect", true, "source"),
			transactionWorkflow("check_payments", "invoice", "reconcile", false),
		}},
	}
	for _, op := range []string{"take", "reconcile"} {
		ext.Definitions.Schedules = append(ext.Definitions.Schedules, schedulersdk.Definition{
			Key: op, Revision: "1", Schedule: schedulersdk.Schedule{Type: "interval", IntervalSeconds: 300},
			Target: schedulersdk.TargetRef{Type: "runtime_operation", Owner: "business_action", Operation: "invoice." + op, ObjectKey: "invoice", RunAsRole: "batch_job"},
		})
	}
	return newTransactionProject(t, collectionsProject, "invoice", ext, "take", "collect", "reconcile")
}

func (p transactionProject) invoice(t *testing.T, number, priority int) string {
	t.Helper()
	return p.create(t, map[string]any{"queue": "local", "priority": priority, "sequence": number})
}

func TestOrderedClaimEntryPoints(t *testing.T) {
	for _, entry := range []string{"http", "agent", "workflow", "scheduler"} {
		t.Run(entry, func(t *testing.T) {
			p := collections(t, nil)
			first, second := p.invoice(t, 1, 10), p.invoice(t, 2, 20)
			wantActor := p.operator.UserID
			var receipt string
			for i := range 2 {
				var current string
				switch entry {
				case "scheduler":
					wantActor = string(identitysdk.WorkflowWorkloadSubjectID("scheduler:take"))
					r, err := p.schedule(t, "take", "assign", map[string]any{})
					if err != nil || r.Owner != "business_action" {
						t.Fatalf("assignment: %s %v %+v", apperror.CodeOf(err), err, r)
					}
					current = r.ID
				case "workflow":
					current = p.workflow(t, p.operator, "assign", "assign", map[string]any{"initiating_user_id": "other"}, "")
				default:
					// The empty request contract rejects a caller-selected target
					// before the queue is touched, even on a previously used key.
					if _, err := p.invoke(t, p.operator, entry, "take", "", "assign", map[string]any{"record_id": first}); apperror.CodeOf(err) != "backend.validation.unknown_field" {
						t.Fatalf("unexpected queue input: %v", err)
					}
					out, err := p.invoke(t, p.operator, entry, "take", "", "assign", map[string]any{})
					if err != nil || out["claimed"] != true || out["record_id"] != second {
						t.Fatalf("claim: %s %v %+v", apperror.CodeOf(err), err, out)
					}
					current = second
				}
				if current == "" || (i == 1 && current != receipt) {
					t.Fatalf("claim replay: %q -> %q", receipt, current)
				}
				receipt = current
			}
			if entry == "scheduler" {
				p.revokeSchedules(t)
				if r, err := p.schedule(t, "take", "assign", map[string]any{}); apperror.CodeOf(err) != "backend.workload.release_not_active" || r.ID != "" {
					t.Fatalf("revoked assignment: %s %v %+v", apperror.CodeOf(err), err, r)
				}
			} else if entry == "workflow" {
				p.workflow(t, p.incomplete, "assign", "invalid", nil, "auth.permission_denied")
				// An empty authorized queue is a successful no-op.
				p.workflow(t, p.restricted, "assign", "limited", nil, "")
			} else {
				if out, err := p.invoke(t, p.restricted, entry, "take", "", "empty", nil); err != nil || out["claimed"] != false || out["record_id"] != nil {
					t.Fatalf("empty authorized queue: %v %v", out, err)
				}
				if _, err := p.invoke(t, p.restricted, entry, "take", "", "assign", map[string]any{}); apperror.KindOf(err) != apperror.KindForbidden {
					t.Fatalf("restricted claim receipt: %s %v", apperror.CodeOf(err), err)
				}
				if _, err := p.invoke(t, p.operator, entry, "take", first, "chosen", nil); apperror.CodeOf(err) != "backend.action.record_action_required" {
					t.Fatalf("caller selected an invoice: %s %v", apperror.CodeOf(err), err)
				}
			}
			if row := p.read(t, second); row.Data["collector"] != wantActor || row.Data["status"] != "assigned" {
				t.Fatalf("assignment: %+v", row.Data)
			}
			if row := p.read(t, first); row.Data["status"] != "waiting" || row.Data["collector"] != nil {
				t.Fatalf("second assignment: %+v", row.Data)
			}
		})
	}
}
