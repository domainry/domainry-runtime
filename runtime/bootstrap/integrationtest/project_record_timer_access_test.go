package integrationtest

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	accessfixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"
	"github.com/domainry/domainry-runtime/testsupport/quoteproject"
)

func quoteAgent(tenant string, read, write identitysdk.DataScope) principalmodel.Principal {
	b := accessfixture.Bundle{Key: "agent"}
	for _, op := range []string{"quote.read", "quote.schedule", "quote.cancel", "action.receipt.quote.schedule.read"} {
		scope := write
		if op == "quote.read" {
			scope = read
		}
		if op == "action.receipt.quote.schedule.read" {
			scope = "all"
		}
		if scope != "" {
			b.Permissions = append(b.Permissions, op)
			b.DataPolicies = append(b.DataPolicies, accessfixture.DataPoliciesForPermissions([]string{op}, scope)...)
		}
	}
	for _, key := range []string{"status", "timer_ref", "revision", "expires"} {
		b.FieldPolicies = append(b.FieldPolicies, accessfixture.FieldPolicyFixture{ObjectKey: "quote", FieldKey: key, Read: true, Write: true})
	}
	return accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, TenantID: tenant, UserID: "agent-1", RoleKey: b.Key, OrgID: "sales"}}, b)
}

func TestProjectRecordTimerAccessAndRevocation(t *testing.T) {
	f := openQuotes(t, filepath.Join(t.TempDir(), "quotes.db"), quoteproject.Extensions())
	id := f.create("quote", map[string]any{"status": "draft"})
	tenant := f.user.TenantID
	due := time.Now().UTC().Truncate(time.Second).Add(time.Hour)
	f.user = quoteAgent(tenant, "all", "all")
	ref := f.must(id, "set", due, runtimeext.RecordTimerReference{})
	in := actionmodel.ActionInvocation{ActionKey: "quote.schedule", ObjectKey: "quote", RecordID: id, IdempotencyKey: "set", Principal: f.user, Source: actionmodel.ActionSourceHTTP,
		Input: map[string]any{"timer_id": "", "revision": 0, "due": due.Format(time.RFC3339Nano)}}
	if out, err := f.app.Actions.ReadInvocationReceipt(t.Context(), in); err != nil || !out.Found {
		t.Fatalf("receipt %+v %v", out, err)
	}
	for i, u := range []principalmodel.Principal{
		quoteAgent(tenant, "owner", "all"), quoteAgent(tenant, "all", "owner"), quoteAgent(tenant, "all", ""), quoteAgent(tenant, "", "all"), quoteAgent("tenant-b", "all", "all"),
	} {
		in.Principal = u
		if out, err := f.app.Actions.Invoke(t.Context(), actionmodel.ActionSourceHTTP, in); err == nil || out.Record != nil {
			t.Fatalf("revoked replay %d: %+v %v", i, out, err)
		}
		if out, err := f.app.Actions.InspectInvocation(t.Context(), in); err == nil && out.Found {
			t.Fatalf("inspection %d: %+v", i, out)
		}
		if out, err := f.app.Actions.ReadInvocationReceipt(t.Context(), in); err == nil && out.Found {
			t.Fatalf("receipt %d: %+v", i, out)
		}
		denied := *f
		denied.user = u
		if _, err := denied.invoke(t.Context(), id, fmt.Sprint("cancel", i), time.Time{}, ref); err == nil {
			t.Fatalf("cancel allowed %d", i)
		}
		f.timer(ref, "scheduled")
	}
	f.process(due, 1)
	f.expect("quote", id, "status", "expired")
}

func TestProjectRecordTimerRejectsUnleasedAction(t *testing.T) {
	f, id, due, ref := timerCase(t)
	for _, source := range []actionmodel.ActionSource{actionmodel.ActionSourceHTTP, actionmodel.ActionSourceRecordTimer} {
		in := actionmodel.ActionInvocation{ObjectKey: "quote", ActionKey: "quote.fire", RecordID: id, Principal: f.user, IdempotencyKey: ref.TimerID}
		if _, err := f.app.Actions.Invoke(t.Context(), source, in); apperror.CodeOf(err) != "backend.record_timer.denied" {
			t.Fatalf("%s fired without a lease: %v", source, err)
		}
	}
	f.timer(ref, "scheduled")
	f.process(due, 1)
}

type badQuoteTimer struct {
	runtimeext.BusinessHandler
	mode string
}

func (h badQuoteTimer) Descriptor() runtimeext.HandlerDescriptor {
	d := h.BusinessHandler.Descriptor()
	if h.mode == "unregistered" {
		d.RecordTimer = nil
	}
	return d
}

func (h badQuoteTimer) Invoke(ctx context.Context, exec runtimeext.ActionExecution, _ json.RawMessage) (json.RawMessage, error) {
	if h.mode == "twice" {
		_, _ = runtimeext.StageRecordTimer(ctx, exec, time.Now().Add(time.Hour), runtimeext.RecordTimerReference{})
	}
	switch h.mode {
	case "twice", "unregistered":
		_, _ = runtimeext.StageRecordTimer(ctx, exec, time.Now().Add(time.Hour), runtimeext.RecordTimerReference{})
	case "wrong_operation":
		_ = runtimeext.CancelRecordTimer(ctx, exec, runtimeext.RecordTimerReference{})
	case "past":
		_, _ = runtimeext.StageRecordTimer(ctx, exec, time.Now().Add(-time.Hour), runtimeext.RecordTimerReference{})
	}
	return json.RawMessage("{}"), nil
}

func TestProjectRecordTimerNoPartialSchedule(t *testing.T) {
	for mode, code := range map[string]string{"twice": "backend.record_timer.denied", "skip": "backend.record_timer.required", "unregistered": "backend.record_timer.denied", "wrong_operation": "backend.record_timer.denied", "past": "backend.record_timer.schedule_invalid"} {
		t.Run(mode, func(t *testing.T) {
			ext := quoteproject.Extensions()
			ext.BusinessHandlers[0] = badQuoteTimer{ext.BusinessHandlers[0], mode}
			if mode == "unregistered" {
				ext.BusinessHandlers = ext.BusinessHandlers[:1]
			}
			f := openQuotes(t, filepath.Join(t.TempDir(), "quotes.db"), ext)
			id := f.create("quote", map[string]any{"status": "draft"})
			if _, err := f.invoke(t.Context(), id, "set", time.Now().Add(time.Hour), runtimeext.RecordTimerReference{}); apperror.CodeOf(err) != code {
				t.Fatalf("want %s: %v", code, err)
			}
			f.process(time.Now().Add(2*time.Hour), 0)
			f.expect("quote", id, "status", "draft")
		})
	}
}
