package integrationtest

import (
	"fmt"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-runtime/examples/servicedesk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/pkg/runtimeext/recordop"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
)

type serviceDeskFixture struct {
	projectWriteFixture
	actor func(tenant, role, user string) principalmodel.Principal
	id    string
}

// The state machine accepts an ordinary update grant. Runtime must still
// reject the binding's conditional update without its exact operation grant.
type ordinaryUpdateClaim struct{ runtimeext.BusinessHandler }

func (h ordinaryUpdateClaim) Descriptor() runtimeext.HandlerDescriptor {
	d := h.BusinessHandler.Descriptor()
	d.ObjectCapabilities = []runtimeext.ActionObjectCapability{{ObjectKey: "work_order", Operations: []string{runtimeext.ObjectCapabilityGetForUpdate, runtimeext.ObjectCapabilityUpdate}}}
	return d
}

func serviceDesk(t *testing.T, denyWrite bool) serviceDeskFixture {
	t.Helper()
	ext, err := servicedesk.Extensions(nil)
	if err != nil {
		t.Fatal(err)
	}
	if denyWrite {
		for i, h := range ext.BusinessHandlers {
			if h.Descriptor().ActionKey == "work_order.claim" {
				ext.BusinessHandlers[i] = ordinaryUpdateClaim{h}
			}
		}
	}
	app, objects := projectApplicationFixture(t, servicedesk.Model(), ext)
	f := projectWriterFixture(t, app, objects, ext)
	actor := actorsFromModel(t, f, objects, servicedesk.Model(), "")
	open := actionmodel.ActionInvocation{
		ObjectKey: "work_order", ActionKey: "work_order.open", Principal: actor(f.user.TenantID, "dispatcher", "desk"), IdempotencyKey: "open",
		Input: map[string]any{"customer": "华东仓", "equipment": "扫码器"},
	}
	var id string
	for range 2 {
		r, err := app.Actions.Invoke(t.Context(), actionmodel.ActionSourceHTTP, open)
		data, _ := r.Output["data"].(map[string]any)
		got, _ := data["id"].(string)
		if err != nil || got == "" || id != "" && id != got {
			t.Fatalf("open: %v %v %+v", err, apperror.ParamsOf(err), r.Output)
		}
		id = got
	}
	if len(f.rows("work_order")) != 1 {
		t.Fatal("repeated open created another work order")
	}
	return serviceDeskFixture{projectWriteFixture: f, actor: actor, id: id}
}

func (f serviceDeskFixture) move(actor principalmodel.Principal, op, key string, revision int) error {
	_, err := f.app.Actions.Invoke(f.t.Context(), actionmodel.ActionSourceHTTP, actionmodel.ActionInvocation{
		ObjectKey: "work_order", ActionKey: "work_order." + op, Principal: actor, RecordID: f.id, IdempotencyKey: key,
		Input: map[string]any{"revision": revision},
	})
	return err
}
func (f serviceDeskFixture) check(status, tech string, revision int64) {
	f.t.Helper()
	r, err := f.app.Records.GetRecord(f.t.Context(), "work_order", f.id, f.user)
	if err != nil {
		f.t.Fatal(err)
	}
	current, _ := r.Data["technician"].(string)
	v, ok := recordop.Integer(r.Data["revision"])
	if !ok || v != revision || r.Data["status"] != status || current != tech || r.Data["customer"] != "华东仓" || r.Data["equipment"] != "扫码器" {
		f.t.Fatalf("wanted %s %q v%d, got %+v", status, tech, revision, r.Data)
	}
}

func TestServiceDeskAssignmentAndReassignment(t *testing.T) {
	f := serviceDesk(t, false)
	tenant := f.user.TenantID
	first, second := f.actor(tenant, "technician", "alice"), f.actor(tenant, "technician", "bob")
	f.check("pending", "", 1)
	if err := f.move(f.actor(tenant, "viewer", "guest"), "claim", "viewer", 1); apperror.CodeOf(err) != "backend.action.permission_denied" {
		t.Fatalf("viewer: %v", err)
	}
	if err := f.move(f.actor("another", "technician", "alice"), "claim", "foreign", 1); err == nil {
		t.Fatal("cross-tenant assignment")
	}
	if _, err := f.app.Records.UpdateRecord(t.Context(), "work_order", f.id, map[string]any{"technician": "alice"}, first); apperror.CodeOf(err) != "backend.permission.denied" {
		t.Fatalf("direct write: %v", err)
	}
	for range 2 {
		if err := f.move(first, "claim", "a", 1); err != nil {
			t.Fatal(err)
		}
	}
	f.check("assigned", "alice", 2)
	for _, op := range []string{"release", "finish"} {
		if err := f.move(second, op, "other-"+op, 2); apperror.CodeOf(err) != "work_order.not_assigned" {
			t.Fatalf("%s: %v", op, err)
		}
	}
	if err := f.move(first, "release", "release", 2); err != nil {
		t.Fatal(err)
	}
	f.check("pending", "", 3)
	if err := f.move(first, "claim", "stale", 1); apperror.CodeOf(err) != "work_order.revision_conflict" {
		t.Fatalf("stale claim: %v", err)
	}
	if err := f.move(second, "claim", "b", 3); err != nil {
		t.Fatal(err)
	}
	if err := f.move(first, "finish", "former", 4); apperror.CodeOf(err) != "work_order.not_assigned" {
		t.Fatalf("prior technician: %v", err)
	}
	f.check("assigned", "bob", 4)
	if err := f.move(second, "finish", "complete", 4); err != nil {
		t.Fatal(err)
	}
	if err := f.move(second, "release", "closed", 5); apperror.CodeOf(err) != "work_order.transition_denied" {
		t.Fatalf("reopened: %v", err)
	}
	f.check("finished", "bob", 5)
}

func TestServiceDeskDeniedDescriptor(t *testing.T) {
	f := serviceDesk(t, true)
	err := f.move(f.actor(f.user.TenantID, "technician", "alice"), "claim", "no-grant", 1)
	if err == nil || apperror.CodeOf(err) != "backend.action.effect_authority_denied" {
		t.Fatalf("grant denial: %s %v %+v", apperror.CodeOf(err), err, apperror.ParamsOf(err))
	}
	f.check("pending", "", 1)
}

func TestServiceDeskConcurrentClaim(t *testing.T) {
	f := serviceDesk(t, false)
	type result struct {
		user string
		err  error
	}
	const count = 8
	start := make(chan struct{})
	results := make(chan result, count)
	for i := range count {
		key := fmt.Sprintf("technician-%d", i)
		actor := f.actor(f.user.TenantID, "technician", key)
		go func() {
			<-start
			results <- result{key, f.move(actor, "claim", key, 1)}
		}()
	}
	close(start)
	var winners []string
	for range count {
		r := <-results
		if r.err == nil {
			winners = append(winners, r.user)
		} else if apperror.CodeOf(r.err) != "work_order.revision_conflict" {
			t.Errorf("unexpected rejection: %v", r.err)
		}
	}
	if len(winners) != 1 {
		t.Fatalf("claim winners: %v", winners)
	}
	f.check("assigned", winners[0], 2)
}
