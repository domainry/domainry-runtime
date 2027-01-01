package transport_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	schema "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

const supplierLifecycleProject = `{
 "schema_version":"1",
 "project":{"key":"registry","name":"Registry","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"supplier":{"name":"Supplier","fields":{
   "code":"text!","status":"select![active|pending|deleted]=active","deleted_at":"datetime","deleted_by":"text"},
   "lifecycle_policy":{"mode":"soft_delete_only","restore_status":"pending"},
   "constraints":{"live_code":{"conditional_unique":{"fields":["code"],"condition_field":"status","condition_values":["active","pending"]}}}
 },
 "purchase":{"name":"Purchase","fields":{"supplier":"relation!->supplier"}},
 "contact":{"name":"Contact","fields":{"supplier":"relation->supplier","name":"text!"},
    "field_policies":{"supplier":{"on_delete":"set_null"}}}},
 "roles":{"admin":{"name":"Admin","permissions":[]},
 "batch_job":{"name":"Batch","audience":"service","assignment_mode":"system_managed",
   "permissions":["supplier.read;all","supplier.retire;all","supplier.reopen;all"]}}}`

type supplierOperation struct {
	name string
	op   runtimeext.MutationOperation
}

func (h supplierOperation) Descriptor() runtimeext.HandlerDescriptor {
	d := runtimeext.HandlerDescriptor{
		ActionKey: "supplier." + h.name, ObjectKey: "supplier", Kind: runtimeext.HandlerKindRecordOperation, HandlerRevision: "1",
		InputType: "example.com/registry.Input", OutputType: "example.com/registry.Output",
		ObjectCapabilities: []runtimeext.ActionObjectCapability{{ObjectKey: "supplier", Operations: []string{string(h.op)}}},
	}
	if h.op == runtimeext.MutationDelete {
		d.ObjectCapabilities = append(d.ObjectCapabilities, runtimeext.ActionObjectCapability{
			ObjectKey: "contact", Operations: []string{runtimeext.ObjectCapabilityUpdate},
		})
	}
	return d
}

func (h supplierOperation) Invoke(ctx context.Context, exec runtimeext.ActionExecution, _ json.RawMessage) (json.RawMessage, error) {
	_, err := exec.ApplyRecordMutation(ctx, runtimeext.RecordMutation{
		Operation: h.op, ObjectKey: "supplier", RecordID: exec.Identity().RecordID,
	})
	return json.RawMessage(`{}`), err
}

func supplierRegistry(t *testing.T) transactionProject {
	t.Helper()
	return newTransactionProject(t, supplierLifecycleProject, "supplier", supplierExtensions(), "retire", "reopen")
}

func supplierExtensions() runtimeext.ProjectExtensions {
	return runtimeext.ProjectExtensions{
		BusinessHandlers: []runtimeext.BusinessHandler{
			supplierOperation{"retire", runtimeext.MutationDelete}, supplierOperation{"reopen", runtimeext.MutationRestore},
		},
		Definitions: runtimeext.ProjectDefinitions{Workflows: []schema.WorkflowSchema{
			transactionWorkflow("retire", "supplier", "retire", true),
			transactionWorkflow("reopen", "supplier", "reopen", true),
		}},
	}
}

func TestSupplierRestoreEntryPoints(t *testing.T) {
	t.Run("scheduler", func(t *testing.T) {
		p := supplierRegistry(t)
		id := p.create(t, map[string]any{"code": "S01"})
		for _, op := range []string{"retire", "reopen"} {
			r, err := p.schedule(t, op, op, map[string]any{"record_id": id})
			if apperror.CodeOf(err) != "backend.action.object_action_required" || r.ID != "" || p.read(t, id).Deleted {
				t.Fatalf("scheduled %s: %s %v %+v", op, apperror.CodeOf(err), err, r)
			}
		}
	})
	t.Run("scope", func(t *testing.T) {
		p := newTransactionProject(t, supplierLifecycleProject, "supplier", supplierExtensions(), "retire", "reopen", "create")
		id := p.create(t, map[string]any{"code": "S01"})
		if _, err := p.invoke(t, p.operator, "http", "retire", id, "retire", nil); err != nil {
			t.Fatal(err)
		}
		// Retain unrestricted read and narrow only the reopen permission.
		scoped := p.restricted
		restricted := false
		for i, policy := range p.operator.AccessBundle.DataPolicies {
			if policy.Resource == "supplier" && policy.Action == "reopen" {
				restricted = true
				continue
			}
			scoped.AccessBundle.DataPolicies[i] = policy
		}
		if _, err := p.app.Records.GetRecord(transactionContext(t), p.object, id, scoped); !restricted || err != nil {
			t.Fatalf("expected readable supplier and owner-only reopen policy: %v", err)
		}
		if _, err := p.invoke(t, scoped, "agent", "reopen", id, "outside", nil); apperror.KindOf(err) != apperror.KindForbidden || !p.read(t, id).Deleted {
			t.Fatalf("reopen escaped its data scope: %v", err)
		}
		owned := p
		owned.creator = scoped
		ownID := owned.create(t, map[string]any{"code": "S02"})
		if _, err := p.invoke(t, scoped, "http", "retire", ownID, "retire-own", nil); err != nil {
			t.Fatal(err)
		}
		if _, err := p.invoke(t, scoped, "agent", "reopen", ownID, "own", nil); err != nil || p.read(t, ownID).Deleted || !p.read(t, id).Deleted {
			t.Fatalf("owner-only reopen failed: %v", err)
		}
	})
	for _, entry := range []string{"http", "agent", "workflow"} {
		t.Run(entry, func(t *testing.T) {
			p := supplierRegistry(t)
			ctx := transactionContext(t)
			fields := map[string]any{"code": "S01"}
			id := p.create(t, fields)
			call := func(op, target, key, want string) {
				t.Helper()
				if entry == "workflow" {
					p.workflow(t, p.operator, op, key, map[string]any{"target": target}, want)
					return
				}
				_, err := p.invoke(t, p.operator, entry, op, target, key, nil)
				if (err == nil && want != "") || (err != nil && apperror.CodeOf(err) != want) {
					t.Fatalf("%s expected %q, got %s %v", key, want, apperror.CodeOf(err), err)
				}
			}
			call("retire", id, "retire-first", "")
			if _, err := p.app.Records.RestoreRecord(ctx, p.object, id, p.operator); apperror.KindOf(err) != apperror.KindForbidden {
				t.Fatalf("operator must not have direct update permission: %v", err)
			}
			other := p.create(t, fields)
			call("reopen", id, "blocked", "backend.unique.conditional")
			call("retire", other, "retire-other", "")
			call("reopen", id, "blocked", "backend.unique.conditional")
			if row := p.read(t, id); !row.Deleted || row.Data["status"] != "deleted" {
				t.Fatalf("rejected restore changed the supplier: %+v", row)
			}
			call("reopen", id, "fresh", "")
			row := p.read(t, id)
			if row.Deleted || row.Data["status"] != "pending" || row.Data["deleted_at"] != "" || row.Data["deleted_by"] != "" || row.UpdateBy != p.operator.UserID {
				t.Fatalf("invalid restore: %+v", row)
			}
			call("reopen", id, "fresh", "")
			if p.read(t, id).UpdatedAt != row.UpdatedAt || !p.read(t, other).Deleted {
				t.Fatal("restore replay changed a supplier")
			}
			if _, err := p.app.Records.UpdateRecord(ctx, p.object, id, map[string]any{"code": "changed"}, p.operator); apperror.KindOf(err) != apperror.KindForbidden {
				t.Fatalf("restore granted a generic update: %v", err)
			}
		})
	}
}
