// Package quoteproject is a complete project-side record timer example.
// Both public project checks and the real host worker exercise this code.
package quoteproject

import (
	"context"
	"encoding/json"
	"time"

	"github.com/domainry/domainry-runtime/pkg/runtimeext"
)

const Model = `{
 "schema_version":"1",
 "project":{"key":"sales","name":"Sales","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"quote":{"name":"Quote","fields":{
    "status":"select![draft|open|withdrawn|expired]=draft","timer_ref":"text","revision":"integer","expires":"datetime"}}},
 "roles":{"admin":{"name":"Admin","permissions":[]}}
}`

type quoteDeadline struct{ operation string }

type quoteRequest struct {
	Due      string `json:"due"`
	TimerID  string `json:"timer_id,omitempty"`
	Revision int    `json:"revision,omitempty"`
}

func (h quoteDeadline) Descriptor() runtimeext.HandlerDescriptor {
	d := runtimeext.HandlerDescriptor{
		ActionKey: "quote." + h.operation, ObjectKey: "quote", Kind: runtimeext.HandlerKindRecordOperation, HandlerRevision: "1",
		InputType: "example.com/sales.QuoteRequest", OutputType: "example.com/sales.QuoteResult",
		RecordTimer:        &runtimeext.RecordTimerCapability{Purpose: "expiry", Operation: h.operation, TargetAction: "quote.fire"},
		ObjectCapabilities: []runtimeext.ActionObjectCapability{{ObjectKey: "quote", Operations: []string{runtimeext.ObjectCapabilityUpdate}}},
	}
	if h.operation == runtimeext.RecordTimerFire {
		d.PermissionGrantMode = runtimeext.PermissionGrantInternal
		d.RecordTimerReplaySafe = true
		d.InputType = "example.com/sales.Empty"
		d.ObjectCapabilities[0].Operations = []string{runtimeext.ObjectCapabilityConditionalUpdate}
	} else if h.operation == runtimeext.RecordTimerCancel {
		d.InputType = "example.com/sales.Cancel"
		d.PayloadFields = runtimeext.TypedPayloadFields[runtimeext.RecordTimerReference]()
	} else {
		d.PayloadFields = runtimeext.TypedPayloadFields[quoteRequest]()
	}
	return d
}

func (h quoteDeadline) Invoke(ctx context.Context, exec runtimeext.ActionExecution, raw json.RawMessage) (json.RawMessage, error) {
	var in quoteRequest
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	ref := runtimeext.RecordTimerReference{TimerID: in.TimerID, Revision: in.Revision}
	mutation := runtimeext.RecordMutation{ObjectKey: "quote", RecordID: exec.Identity().RecordID, Operation: runtimeext.MutationUpdate}
	switch h.operation {
	case runtimeext.RecordTimerSchedule:
		due, err := time.Parse(time.RFC3339Nano, in.Due)
		if err != nil {
			return nil, err
		}
		ref, err = runtimeext.StageRecordTimer(ctx, exec, due, ref)
		if err != nil {
			return nil, err
		}
		mutation.Fields = map[string]any{"status": "open", "expires": in.Due, "timer_ref": ref.TimerID, "revision": ref.Revision}
	case runtimeext.RecordTimerCancel:
		if err := runtimeext.CancelRecordTimer(ctx, exec, ref); err != nil {
			return nil, err
		}
		mutation.Fields = map[string]any{"status": "withdrawn"}
	case runtimeext.RecordTimerFire:
		mutation.Operation = runtimeext.MutationConditionalUpdate
		mutation.Predicates = []runtimeext.Predicate{
			{Field: "status", Operator: "eq", Value: "open", ErrorCode: "quote.not_open"},
			{Field: "timer_ref", Operator: "eq", Value: exec.Identity().IdempotencyKey, ErrorCode: "quote.expiry_changed"},
		}
		mutation.Fields = map[string]any{"status": "expired"}
	}
	_, err := exec.ApplyRecordMutation(ctx, mutation)
	if err != nil {
		return nil, err
	}
	return json.Marshal(ref)
}

func Extensions() runtimeext.ProjectExtensions {
	return runtimeext.ProjectExtensions{BusinessHandlers: []runtimeext.BusinessHandler{
		quoteDeadline{runtimeext.RecordTimerSchedule}, quoteDeadline{runtimeext.RecordTimerCancel}, quoteDeadline{runtimeext.RecordTimerFire},
	}}
}
