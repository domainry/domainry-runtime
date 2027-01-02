package integrationtest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-foundation/idempotency"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	accessfixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"
)

const supportQueue = `{
 "schema_version":"1",
 "project":{"key":"support","name":"Support","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"ticket":{"name":"Ticket","fields":{
    "queue":"select![returns|billing]","status":"select![waiting|reopened|claimed]=waiting",
    "priority":"integer!","sequence":"integer!","assignee":"text","private_note":"text"}}},
 "roles":{"admin":{"name":"Admin","permissions":[]}}
}`

type takeTicket struct{}

func (takeTicket) Descriptor() runtimeext.HandlerDescriptor {
	return runtimeext.HandlerDescriptor{
		ObjectKey: "ticket", ActionKey: "ticket.take", Kind: runtimeext.HandlerKindObjectOperation, HandlerRevision: "1",
		InputType: "example.com/support.Empty", OutputType: "example.com/support.Assignment",
		OrderedClaim: &runtimeext.OrderedClaimCapability{
			QueueField: "queue", QueueValue: "returns", PriorityField: "priority", SequenceField: "sequence",
			StatusField: "status", EligibleStatuses: []string{"waiting", "reopened"}, ClaimedStatus: "claimed", ClaimedByField: "assignee",
		},
	}
}
func (takeTicket) Invoke(ctx context.Context, exec runtimeext.ActionExecution, _ json.RawMessage) (json.RawMessage, error) {
	got, err := runtimeext.ClaimNext(ctx, exec)
	if err != nil {
		return nil, err
	}
	return json.Marshal(got)
}

func ticketExtensions() runtimeext.ProjectExtensions {
	return runtimeext.ProjectExtensions{BusinessHandlers: []runtimeext.BusinessHandler{takeTicket{}}}
}

func ticketActor(id string, read, take identitysdk.DataScope, masked string) principalmodel.Principal {
	b := accessfixture.Bundle{Key: "agent"}
	for _, p := range []struct {
		key   string
		scope identitysdk.DataScope
	}{{"ticket.read", read}, {"ticket.take", take}, {"action.receipt.ticket.take.read", "all"}} {
		if p.scope == "" {
			continue
		}
		b.Permissions = append(b.Permissions, p.key)
		b.DataPolicies = append(b.DataPolicies, accessfixture.DataPoliciesForPermissions([]string{p.key}, p.scope)...)
	}
	for _, key := range []string{"queue", "priority", "sequence", "status", "assignee", "private_note"} {
		b.FieldPolicies = append(b.FieldPolicies, accessfixture.FieldPolicyFixture{ObjectKey: "ticket", FieldKey: key, Read: key != "private_note", Masked: key == masked})
	}
	return accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, TenantID: "tenant-primary", UserID: id, RoleKey: b.Key, OrgID: "sales"}}, b)
}

func ticketInput(queue string, p, s int) map[string]any {
	return map[string]any{"queue": queue, "priority": p, "sequence": s, "private_note": "sensitive"}
}
func ticketClaim(user principalmodel.Principal, key string) actionmodel.ActionInvocation {
	return actionmodel.ActionInvocation{ActionKey: "ticket.take", ObjectKey: "ticket", Principal: user, IdempotencyKey: key, Source: actionmodel.ActionSourceHTTP}
}
func expectAssignment(t *testing.T, f projectWriteFixture, user principalmodel.Principal, key, want string) {
	t.Helper()
	result, err := f.app.Actions.Invoke(t.Context(), actionmodel.ActionSourceHTTP, ticketClaim(user, key))
	if err != nil {
		t.Fatalf("take %s: %s %v %v %v", key, apperror.CodeOf(err), err, apperror.ParamsOf(err), errors.Unwrap(err))
	}
	if result.Object == nil || result.Object.Output["claimed"] != (want != "") {
		t.Fatalf("wrong assignment: %+v", result.Object)
	}
	raw, _ := json.Marshal(result)
	if strings.Contains(string(raw), "sensitive") {
		t.Fatal("leaked queue payload")
	}
	if want == "" {
		if len(result.Object.UpdatedRecords) != 0 || result.Object.Output["record_id"] != nil {
			t.Fatal("empty queue mutated rows")
		}
		return
	}
	refs := result.Object.UpdatedRecords
	if len(refs) != 1 || refs[0].RecordID != want || refs[0].ObjectKey != "ticket" || result.Object.Output["record_id"] != want {
		t.Fatalf("want %s got %+v", want, result.Object)
	}
	f.expect("ticket", want, "assignee", user.UserID)
	f.expect("ticket", want, "status", "claimed")
}

func TestProjectOrderedClaimQueueAndReceipts(t *testing.T) {
	f := projectWithExtensions(t, supportQueue, ticketExtensions())
	agent := ticketActor("agent-1", "all", "all", "")
	other := f.create("ticket", ticketInput("billing", 100, 1))
	low := f.create("ticket", ticketInput("returns", 1, 1))
	second := f.create("ticket", ticketInput("returns", 5, 2))
	in := ticketInput("returns", 5, 1)
	in["status"] = "reopened"
	first := f.create("ticket", in)
	if _, err := f.app.Records.UpdateRecord(t.Context(), "ticket", first, map[string]any{"assignee": agent.UserID}, agent); err == nil {
		t.Fatal("claim granted direct update")
	}
	expectAssignment(t, f, agent, "one", first)
	expectAssignment(t, f, agent, "one", first)
	expectAssignment(t, f, agent, "two", second)
	expectAssignment(t, f, agent, "three", low)
	expectAssignment(t, f, agent, "empty", "")
	next := f.create("ticket", ticketInput("returns", 9, 1))
	expectAssignment(t, f, agent, "empty", "")
	f.expect("ticket", next, "status", "waiting")
	expectAssignment(t, f, agent, "next", next)
	f.expect("ticket", other, "status", "waiting")
}

func TestProjectOrderedClaimIntersectsScopeBeforeSorting(t *testing.T) {
	for _, tc := range []struct{ read, take identitysdk.DataScope }{{"owner", "all"}, {"all", "owner"}, {"owner", "owner"}} {
		t.Run(string(tc.read)+"_"+string(tc.take), func(t *testing.T) {
			f := projectWithExtensions(t, supportQueue, ticketExtensions())
			hidden := f.create("ticket", ticketInput("returns", 999, 1))
			mine := f
			mine.user = accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, TenantID: f.user.TenantID, UserID: "agent-2", OrgID: "sales"}}, accessfixture.Bundle{Key: "creator", Permissions: []string{"ticket.create"}, DataPolicies: accessfixture.DataPoliciesForPermissions([]string{"ticket.create"}, "all")})
			visible := mine.create("ticket", ticketInput("returns", 1, 1))
			agent := ticketActor("agent-2", tc.read, tc.take, "")
			expectAssignment(t, f, agent, "mine", visible)
			expectAssignment(t, f, agent, "empty", "")
			f.expect("ticket", hidden, "status", "waiting")
		})
	}
}

func TestProjectOrderedClaimRollbackAndRevocation(t *testing.T) {
	f := projectWithExtensions(t, supportQueue, ticketExtensions())
	id := f.create("ticket", ticketInput("returns", 10, 1))
	agent := ticketActor("agent-1", "all", "all", "")
	ctx := actionmodel.WithAcceptanceFailurePoint(t.Context(), actionmodel.AcceptanceFailureBeforeCommit)
	if _, err := f.app.Actions.Invoke(ctx, actionmodel.ActionSourceHTTP, ticketClaim(agent, "once")); apperror.CodeOf(err) != actionmodel.AcceptanceFailureInjectedCode {
		t.Fatalf("fault: %v %v", err, errors.Unwrap(err))
	}
	f.expect("ticket", id, "status", "waiting")
	f.expect("ticket", id, "assignee", nil)
	expectAssignment(t, f, agent, "once", id)
	if inspected, err := f.app.Actions.InspectInvocation(t.Context(), ticketClaim(agent, "once")); err != nil || !inspected.Found || inspected.Result.Object == nil || inspected.Result.Object.Output["record_id"] != id {
		t.Fatalf("inspect: %+v %v", inspected, err)
	}
	if read, err := f.app.Actions.ReadInvocationReceipt(t.Context(), ticketClaim(agent, "once")); err != nil || !read.Found || len(read.UpdatedRecords) != 1 || read.UpdatedRecords[0].RecordID != id {
		t.Fatalf("receipt: %+v %v", read, err)
	}
	next := f.create("ticket", ticketInput("returns", 10, 1))
	for i, reader := range []principalmodel.Principal{
		ticketActor("agent-1", "owner", "all", ""), ticketActor("agent-1", "all", "owner", ""),
		ticketActor("agent-1", "all", "all", "priority"), ticketActor("agent-1", "", "all", ""), ticketActor("agent-1", "all", "", ""),
	} {
		in := ticketClaim(reader, "once")
		if result, err := f.app.Actions.Invoke(t.Context(), actionmodel.ActionSourceHTTP, in); err == nil || result.Object != nil || strings.Contains(fmt.Sprint(err), id) {
			t.Fatalf("replay %d: %+v %v", i, result, err)
		}
		if result, err := f.app.Actions.InspectInvocation(t.Context(), in); err == nil || result.Result.Object != nil {
			t.Fatalf("inspection %d: %+v %v", i, result, err)
		}
		if read, err := f.app.Actions.ReadInvocationReceipt(t.Context(), in); err == nil || len(read.UpdatedRecords) != 0 {
			t.Fatalf("receipt denial %d: %+v %v", i, read, err)
		}
		if i >= 2 {
			if _, err := f.app.Actions.Invoke(t.Context(), actionmodel.ActionSourceHTTP, ticketClaim(reader, fmt.Sprint("new", i))); err == nil {
				t.Errorf("denied claim %d succeeded", i)
			}
		}
	}
	f.expect("ticket", next, "status", "waiting")
}

func TestProjectOrderedClaimConcurrentLastTicket(t *testing.T) {
	f := projectWithExtensions(t, supportQueue, ticketExtensions())
	id := f.create("ticket", ticketInput("returns", 1, 1))
	start := make(chan struct{})
	type outcome struct {
		user   principalmodel.Principal
		key    string
		result actionmodel.ActionInvocationResult
		err    error
	}
	done := make(chan outcome, 2)
	for _, user := range []string{"a", "b"} {
		go func() {
			actor := ticketActor(user, "all", "all", "")
			<-start
			result, err := f.app.Actions.Invoke(t.Context(), actionmodel.ActionSourceHTTP, ticketClaim(actor, "last-"+user))
			done <- outcome{actor, "last-" + user, result, err}
		}()
	}
	close(start)
	var winner string
	for range 2 {
		got := <-done
		if got.err != nil || got.result.Object == nil {
			t.Errorf("concurrent: %v %v", got.err, errors.Unwrap(got.err))
			continue
		}
		want := ""
		if got.result.Object.Output["claimed"] == true {
			if winner != "" {
				t.Fatal("double assignment")
			}
			winner = got.user.UserID
			want = id
		}
		expectAssignment(t, f, got.user, got.key, want)
	}
	if winner == "" {
		t.Fatal("no winner")
	}
	f.expect("ticket", id, "assignee", winner)
}

func TestProjectOrderedClaimReceiptCannotCrossActors(t *testing.T) {
	f := projectWithExtensions(t, supportQueue, ticketExtensions())
	a := f.create("ticket", ticketInput("returns", 2, 1))
	b := f.create("ticket", ticketInput("returns", 1, 2))
	expectAssignment(t, f, ticketActor("alice", "all", "all", ""), "shared", a)
	result, err := f.app.Actions.Invoke(t.Context(), actionmodel.ActionSourceHTTP, ticketClaim(ticketActor("bob", "all", "all", ""), "shared"))
	if apperror.CodeOf(err) != idempotency.ErrorCodeKeyReused || result.Object != nil || strings.Contains(fmt.Sprint(err), a) {
		t.Fatalf("other actor got result %v, %v", result.Object, err)
	}
	f.expect("ticket", b, "status", "waiting")
}

func TestProjectOrderedClaimStateMachine(t *testing.T) {
	extensions := ticketExtensions()
	extensions.Definitions.RecordPolicies = []runtimeext.RecordPolicySet{{
		ObjectKey: "ticket", StateMachine: &runtimeext.StateMachine{
			Key: "work", Field: "status", Initial: "waiting", Transitions: []runtimeext.Transition{
				{From: "waiting", To: "claimed", ActionKey: "ticket.take", RequiredFields: []string{"assignee"}},
				{From: "reopened", To: "claimed", ActionKey: "ticket.take", RequiredFields: []string{"assignee"}},
			},
		},
	}}
	f := projectWithExtensions(t, supportQueue, extensions)
	id := f.create("ticket", ticketInput("returns", 1, 1))
	if err := f.update("ticket", id, map[string]any{"status": "claimed", "assignee": "fake"}); err == nil {
		t.Fatal("ordinary update bypassed registered claim transition")
	}
	expectAssignment(t, f, ticketActor("worker", "all", "all", ""), "take", id)
}

type badClaim struct{ mode string }

func (h badClaim) Descriptor() runtimeext.HandlerDescriptor {
	d := takeTicket{}.Descriptor()
	if h.mode == "missing" {
		d.OrderedClaim = nil
	}
	return d
}
func (h badClaim) Invoke(ctx context.Context, exec runtimeext.ActionExecution, _ json.RawMessage) (json.RawMessage, error) {
	switch h.mode {
	case "parallel":
		var calls sync.WaitGroup
		for range 2 {
			calls.Go(func() { _, _ = runtimeext.ClaimNext(ctx, exec) })
		}
		calls.Wait()
	case "twice":
		if _, err := runtimeext.ClaimNext(ctx, exec); err != nil {
			return nil, err
		}
		_, _ = runtimeext.ClaimNext(ctx, exec)
	case "missing":
		_, _ = runtimeext.ClaimNext(ctx, exec)
	case "skip":
	}
	return json.RawMessage(`{}`), nil
}

func TestProjectOrderedClaimRejectsIgnoredErrorsAndMissingCalls(t *testing.T) {
	for _, mode := range []string{"missing", "twice", "parallel", "skip"} {
		t.Run(mode, func(t *testing.T) {
			f := newProjectWriteFixture(t, supportQueue, badClaim{mode})
			id := f.create("ticket", ticketInput("returns", 1, 1))
			_, err := f.app.Actions.Invoke(t.Context(), actionmodel.ActionSourceHTTP, ticketClaim(f.user, "receipt"))
			want := "backend.claim.denied"
			if mode == "skip" {
				want = "backend.claim.required"
			}
			if apperror.CodeOf(err) != want {
				t.Fatalf("want %q got %v", want, err)
			}
			f.expect("ticket", id, "status", "waiting")
		})
	}
}

func TestProjectOrderedClaimTenantIsolation(t *testing.T) {
	ext := ticketExtensions()
	app, objects, _ := projectApplicationWithStore(t, supportQueue, ext)
	f := projectWriterFixture(t, app, objects, ext)
	other := projectWriteFixture{t, app, projectFieldActor(objects[0], "tenant-b")}
	outside := other.create("ticket", ticketInput("returns", 999, 1))
	inside := f.create("ticket", ticketInput("returns", 1, 9))
	actor := ticketActor("operator", "all", "all", "")
	expectAssignment(t, f, actor, "inside", inside)
	expectAssignment(t, f, actor, "exhausted", "")
	other.expect("ticket", outside, "status", "waiting")
}

func TestProjectOrderedClaimConcurrentSameRequest(t *testing.T) {
	f := projectWithExtensions(t, supportQueue, ticketExtensions())
	id := f.create("ticket", ticketInput("returns", 3, 1))
	next := f.create("ticket", ticketInput("returns", 2, 1))
	actor := ticketActor("worker", "all", "all", "")
	start := make(chan struct{})
	done := make(chan error, 6)
	for range cap(done) {
		go func() {
			<-start
			out, err := f.app.Actions.Invoke(t.Context(), actionmodel.ActionSourceHTTP, ticketClaim(actor, "same"))
			if err == nil && (out.Object == nil || out.Object.Output["record_id"] != id) {
				err = fmt.Errorf("wrong receipt: %+v", out.Object)
			}
			done <- err
		}()
	}
	close(start)
	successes := 0
	for range cap(done) {
		err := <-done
		if err == nil {
			successes++
			continue
		}
		if apperror.CodeOf(err) != idempotency.ErrorCodeInProgress {
			t.Errorf("duplicate: %s %v %v", apperror.CodeOf(err), err, errors.Unwrap(err))
		}
	}
	if successes == 0 {
		t.Fatal("no successful request")
	}
	expectAssignment(t, f, actor, "same", id)
	f.expect("ticket", next, "status", "waiting")
}

func TestProjectOrderedClaimUserAndVersion(t *testing.T) {
	source := strings.Replace(supportQueue, `"assignee":"text"`, `"assignee":"user","version":"integer"`, 1)
	f := projectWithExtensions(t, source, ticketExtensions())
	row := ticketInput("returns", 3, 1)
	row["version"] = 23
	id := f.create("ticket", row)
	expectAssignment(t, f, ticketActor("clerk", "all", "all", ""), "user", id)
	f.expect("ticket", id, "version", int64(23))
}
