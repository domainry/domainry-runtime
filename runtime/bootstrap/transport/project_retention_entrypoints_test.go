package transport_test

import (
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	recordapplication "github.com/domainry/domainry-runtime/runtime/application/record"
	"github.com/domainry/domainry-runtime/runtime/bootstrap/testkit"
	schema "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordstore "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/record"
	"github.com/domainry/domainry-runtime/testsupport/contractproject"
	"github.com/domainry/domainry-runtime/testsupport/retentionfixture"
	schedulersdk "github.com/domainry/domainry-scheduler-sdk"
)

type contractRetirement struct {
	transactionProject
	module *retentionfixture.Module
	clerk  principalmodel.Principal
}

func newContractRetirement(t *testing.T) contractRetirement {
	t.Helper()
	ext := contractproject.Extensions()
	ext.Definitions.Workflows = []schema.WorkflowSchema{transactionWorkflow("retire", "contract", "retire", true)}
	fields := []identitysdk.FieldPolicy{{Resource: "contract", Field: "*", Read: true, Write: true}}
	// Inject the invalid schedule below project validation. The dispatcher
	// cannot use a record ID from the payload as an authenticated target.
	schedules := []schedulersdk.Definition{{Key: "retire", Target: schedulersdk.TargetRef{
		Owner: "business_action", ObjectKey: "contract", Operation: "contract.retire", RunAsRole: "batch_job",
	}}}
	host := newAdapterHost(t, contractproject.Model, ext, []testkit.IdentityFixtureRole{
		{Key: "creator", FieldPolicies: fields, Permissions: []string{"contract.create", "contract.read"}},
		{Key: "clerk", FieldPolicies: fields, Permissions: []string{"contract.read", "contract.delete"}},
		{Key: "operator", FieldPolicies: fields, Permissions: []string{"contract.read", "contract.retire", "workflow.retire.run"}},
		{Key: "batch_job", FieldPolicies: fields, Audience: "service", AssignmentMode: "system_managed", Permissions: []string{"contract.read", "contract.retire"}},
	}, schedules)
	p := transactionProject{app: host.app, object: "contract", creator: transactionActor(t, host.identity, "creator"), operator: transactionActor(t, host.identity, "operator")}
	subject := recordapplication.NewRecordSubjectLifecycleApplicationService(recordstore.NewRecordStore(host.store), host.objects, nil)
	module := retentionfixture.Bind(t, transactionContext(t), host.store, host.objects, subject, p.creator.TenantID)
	return contractRetirement{transactionProject: p, module: module, clerk: transactionActor(t, host.identity, "clerk")}
}

func (p contractRetirement) verifyRetirement(t *testing.T, entry string) {
	t.Helper()
	ctx := transactionContext(t)
	id := p.create(t, map[string]any{"subject": entry, "contact": "private"})
	version := p.read(t, id).UpdatedAt
	const denied = "backend.policy.retention_guard"
	before := p.module.Decisions(t, ctx)
	hold := p.module.Hold(t, ctx, p.object, id)
	call := func(key, want string, replay bool) string {
		t.Helper()
		var err error
		switch entry {
		case "delete":
			err = p.deleteHTTP(t, p.clerk, id, version, key, replay)
		case "workflow":
			return p.workflow(t, p.operator, "retire", key, map[string]any{"target": id}, want)
		default:
			_, err = p.invoke(t, p.operator, entry, "retire", id, key, nil)
		}
		if (err == nil && want != "") || (err != nil && apperror.CodeOf(err) != want) {
			t.Fatalf("expected %q, got %s %v", want, apperror.CodeOf(err), err)
		}
		if err != nil {
			message := fmt.Sprint(err, apperror.ParamsOf(err))
			if strings.Contains(message, hold) || strings.Contains(message, "private") {
				t.Fatal("legal hold details escaped")
			}
		}
		return ""
	}
	blocked := entry + "-held"
	original := call(blocked, denied, false)
	if row := p.read(t, id); row.UpdatedAt != version || row.Data["contact"] != "private" {
		t.Fatal("held contract changed")
	}
	p.module.Release(t, ctx, hold)
	if call(blocked, denied, false) != original {
		t.Fatal("replay created another failed process")
	}
	if p.read(t, id).UpdatedAt != version || !maps.Equal(before, p.module.Decisions(t, ctx)) {
		t.Fatal("old request destroyed the contract after release")
	}
	approved := entry + "-released"
	receipt := call(approved, "", false)
	if call(approved, "", true) != receipt {
		t.Fatal("replay created another successful process")
	}
	if _, err := p.app.Records.GetRecord(ctx, p.object, id, p.creator); apperror.CodeOf(err) != "backend.record.not_found" {
		t.Fatalf("retired contract still readable: %s %v", apperror.CodeOf(err), err)
	}
	actor := p.operator.UserID
	if entry == "delete" {
		actor = p.clerk.UserID
	}
	before[id+"/"+actor]++
	if decisions := p.module.Decisions(t, ctx); !maps.Equal(decisions, before) {
		t.Fatalf("expected exactly one authorization for %s: %+v", actor, decisions)
	}
}

func TestRecordRetentionEntryPoints(t *testing.T) {
	p := newContractRetirement(t)
	t.Run("scheduler", func(t *testing.T) {
		id := p.create(t, map[string]any{"subject": "job", "contact": "private"})
		r, err := p.schedule(t, "retire", "invalid", map[string]any{"record_id": id})
		if apperror.CodeOf(err) != "backend.action.object_action_required" || r.ID != "" || p.read(t, id).Data["contact"] != "private" {
			t.Fatalf("scheduled retirement: %s %v %+v", apperror.CodeOf(err), err, r)
		}
	})
	if p.module == nil {
		t.Run("missing_port", func(t *testing.T) {
			id := p.create(t, map[string]any{"subject": "pinned", "contact": "private"})
			if err := p.deleteHTTP(t, p.clerk, id, p.read(t, id).UpdatedAt, "unbound", false); apperror.KindOf(err) != apperror.KindInternal {
				t.Fatalf("missing Lifecycle: %s %v", apperror.CodeOf(err), err)
			}
			if p.read(t, id).Data["contact"] != "private" {
				t.Fatal("unbound contract changed")
			}
		})
		return
	}
	p.module.Publish(t, transactionContext(t), "record.contract.v1", time.Nanosecond, 1)
	for _, entry := range []string{"delete", "http", "agent", "workflow"} {
		t.Run(entry, func(t *testing.T) { p.verifyRetirement(t, entry) })
	}
}
