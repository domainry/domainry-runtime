# Move or cancel a quote deadline

Use a record timer when a particular quote needs an independently editable expiry. Use a workflow wait for a suspended process or approval deadline, `RunBusinessJob` for immediate queued work, and Scheduler for recurring schedules. A record timer uses the existing Runtime worker and storage. The worker must be enabled for automatic dispatch.

This example targets the unpublished Runtime workspace contract `runtimeext-v75`. Plane currently resolves Runtime `v0.1.389` with `runtimeext-v69`. That module lacks these entry points. Check the selected package with `GOWORK=off go list -m github.com/domainry/domainry-runtime`.

## Model the quote

The project stores the current timer reference along with the business status and deadline. Runtime owns the timer and event tables. Keep them out of the project model. This [quote project](../../testsupport/quoteproject/quote.go) includes the complete registration below.

```json
{
 "schema_version":"1",
 "project":{"key":"sales","name":"Sales","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"quote":{"name":"Quote","fields":{
    "status":"select![draft|open|withdrawn|expired]=draft","timer_ref":"text","revision":"integer","expires":"datetime"}}},
 "roles":{"admin":{"name":"Admin","permissions":[]}}
}
```

## Register three record Actions

Import `context`, `encoding/json`, `time` and `github.com/domainry/domainry-runtime/pkg/runtimeext`. Register the returned extensions during project composition. Grant the operator `quote.read` and the appropriate `quote.schedule` or `quote.cancel` permission with data policies. Keep `quote.fire` internal. Independently restrict ordinary edits to the status, expiry and reference fields in a deployed project.

```go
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
```

## Change the deadline

| Intent | Input to the quote Action | Result on commit |
|---|---|---|
| Schedule | Call `quote.schedule` on a quote with a future `due` in RFC 3339 format. Omit both reference fields. | The Action stores a new `timer_id` and `revision` 1. A second create while a timer is active conflicts. |
| Reschedule | Pass the existing `timer_id` and `revision` with a new `due`. | The old timer becomes `superseded` and the replacement advances the revision. The quote and both timers change together. |
| Withdraw | Pass both reference fields to `quote.cancel` on the same record. | Only a scheduled revision can be cancelled. A leased, fired, replaced or cancelled revision returns a conflict. |
| Retry | Use the same Action idempotency key and payload. | A completed Action replays its original receipt subject to current authorization. That receipt describes the original change. Read the quote for current state. |

For each new intent generate a new idempotency key. Stage exactly one authorized change per schedule or cancel Handler. Returning success after ignoring an error, omitting the call, or staging twice aborts the transaction. Instants are stored in UTC and rounded up to the next millisecond if needed. The public API accepts an absolute instant only. Business-calendar calculations on workflow waits remain with Workflow.

## Execute and recover

A timer purpose maps to a single internal, replay-safe target on the same independently authorized object. Runtime supplies the tenant, record, lease and worker identity. Only the leased dispatch can call this Action. Its idempotency key is the timer ID. The example compares that ID and the live quote status before expiring it. A target must update exactly that record. It cannot declare another queue, file job, connector or notification operation through its timer grant.

The worker checks lease ownership before acquiring an Action receipt. The Action runs with the lease deadline, checks the current owner and token again, and commits the single record update, timer state, success event and Action receipt in one transaction. Old workers cannot commit after a new lease wins. A failed attempt follows the existing retry and dead-letter policy. A terminal Action rejection may be replayed on later attempts, so resolve the underlying business issue before relying on retries.

## Reproduce the checks

Run from the Runtime repository. The [race and restart cases](../../runtime/bootstrap/integrationtest/project_record_timer_guards_test.go) also cover a failure before commit. The [permission cases](../../runtime/bootstrap/integrationtest/project_record_timer_access_test.go) exercise revocation and calls without a lease. The [deterministic restart case](../../runtime/bootstrap/integrationtest/project_record_timer_test.go) closes and reopens the same SQLite file and drives due processing explicitly. The [host worker test](../../runtime/bootstrap/runtime/project_record_timer_worker_test.go) reopens the file and starts one real timer loop. It waits for a due quote without explicitly invoking due processing and checks that it fired on its first attempt at or after the requested time. No external database, hosted HTTP authentication or separate Scheduler deployment was used.

```sh
export GOWORK=off
go test -count=1 -run 'ProjectRecordTimer|ProjectTimer|BusinessEntrypoints/record_timer' ./runtime/bootstrap/runtime ./runtime/bootstrap/integrationtest ./runtime/application/recordtimer ./pkg/runtimehost
go test -count=50 -timeout=5m -run '^TestProjectRecordTimerConcurrent' ./runtime/bootstrap/integrationtest
```
