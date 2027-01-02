# Claim the next authorized ticket

Use an object Action when an operator should receive the next eligible item without choosing its ID. This example uses the unpublished `runtimeext-v75` workspace contract. Plane's selected Runtime `v0.1.389` uses `runtimeext-v69` and lacks this API. Check the actual dependency with `GOWORK=off go list -m github.com/domainry/domainry-runtime`.

## Declare the queue

The [integration fixture](../../runtime/bootstrap/integrationtest/project_ordered_claim_test.go) defines two queues. Only the returns queue is eligible for this Action.

```json
{
 "schema_version":"1",
 "project":{"key":"support","name":"Support","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"ticket":{"name":"Ticket","fields":{
    "queue":"select![returns|billing]","status":"select![waiting|reopened|claimed]=waiting",
    "priority":"integer!","sequence":"integer!","assignee":"text","private_note":"text"}}},
 "roles":{"admin":{"name":"Admin","permissions":[]}}
}
```

Use an independently authorized object that allows updates. Choose distinct fields. Queue and status use required static selects. Omit both `QueueField` and `QueueValue` for a single queue covering the object. Priority and sequence are required integers. The assignee is an optional, non-unique `text` or `user` field without a default or generated code. The claim writes the declared status and assignee. A field named `version` has no special role and must meet the same type and distinctness checks as any other field.

## Register a single assignment

Import `context`, `encoding/json` and `github.com/domainry/domainry-runtime/pkg/runtimeext`. Pass the returned extensions to the host's project checks and registration. Grant the operator `ticket.read` and `ticket.take` with explicit data policies. The sample model supplies the schema. The test fixture supplies the user permissions separately.

```go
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
```

Use the object Action without a record ID. Its input cannot override the queue, claimant, ordering or patch. Call `ClaimNext` exactly once during the Handler and propagate errors. A missing call, a second call or an ignored denial aborts the Action. Do not grant another object capability on this queue to the same Handler. If the Action publishes a narrower write set, include both `status` and `assignee`. If a state machine protects `status`, register every eligible transition to `claimed` under `ticket.take`. Restrict ordinary edits separately if they should never change assignment.

Runtime intersects the caller's read and Action scopes within the tenant before ranking. The caller must be able to read all queue fields used by the assignment. The highest priority wins. Ties use the lowest sequence, earliest creation time and lowest physical row ID, in order. The client receives `claimed` and, on success, `record_id`. No candidate rows or private fields leave Runtime through this operation.

## Retry a request

Use one idempotency key per operator intent. The selected row is locked in the Action transaction. The update planner checks the observed status, queue where present and record revision. The assignment and receipt commit together. Request a new key to take another ticket. An empty result (`{"claimed":false}`) is also a completed receipt. If a duplicate is still in progress, retry it with the same key and payload. Changing the operator or queue declaration does not grant the old success. Receipt reads check current access again.

## Verify locally

Run from the Runtime repository. The tests exercise public project checks, SQLite contention, rollback, revoked access and cross-tenant isolation. External database behavior requires separate acceptance.

```sh
export GOWORK=off
go test -race -count=1 -run 'OrderedClaim|BusinessEntrypoints/ordered_claim' ./runtime/application/action ./runtime/bootstrap/integrationtest ./pkg/runtimehost ./runtime/infrastructure/persistence/database/record ./runtime/domain/record/service
go test -count=50 -timeout=5m -run '^TestProjectOrderedClaimConcurrent' ./runtime/bootstrap/integrationtest
```
