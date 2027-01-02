# When does behavior need a Business Operation and Handler?

A Business Operation is a named command implemented by one generated Handler. Runtime owns transport, authentication, authorization, idempotency, transaction control, and persistence capabilities.

## Check a project operation before release

For a record Action, set `HandlerDescriptor.OptimisticConcurrency` to require a caller token. With an empty `ConcurrencyField` or `updated_at`, send `expected_updated_at`. To compare an integer column such as `revision`, set `ConcurrencyField` to that field and send `expected_version`. The project check rejects missing and non-integer columns. Updates, deletes and restores compare the declared column in the write statement. A separate business field named `version` can hold an edition label.

The project owns changes to its integer revision. Advance it in the same mutation when the old token should expire. Soft deletion and restoration preserve business fields. Use `updated_at` when every write must invalidate the previous token. A direct record update with `expected_version` or a `recordop.Guard.ExpectedVersion` specifically targets the integer field `version`. See the [SQLite tests for concurrent edits, deletion and restoration](../../runtime/bootstrap/integrationtest/project_record_revision_test.go).

In this Runtime tree, an Action needs both the appropriate object effect and its specific registered operation. A create grant does not authorize a conditional update. A list grant does not authorize locking a record. Declare each operation in `HandlerDescriptor.ObjectCapabilities`. Access to individual records and fields remains subject to Runtime policy.

For a purchase budget, register `budget.spend` on a budget record. Grant `ObjectCapabilityConditionalUpdate` on the budget and `ObjectCapabilityCreate` on the expense. Use a positive, verified charge in the budget currency. The [budget handler and model](../../runtime/bootstrap/integrationtest/project_conditional_update_test.go) stage an expense and submit one `MutationConditionalUpdate` with the same decimal amount in a `gte` predicate and a `decrement` operation. Propagate the business error if the budget is insufficient. Return the expense ID after successful staging. A retry with the original Action key must return the original receipt.

The [public project checks](../../runtime/bootstrap/integrationtest/project_entrypoints_test.go) exercise the same inputs as the SQLite tests for [purchase approvals](project-record-policies.md), [wallet ledgers](project-ledger.md), [translated records](project-localized-content.md), [dictionary selections](project-dictionary-options.md), [supplier and purchase checks](project-related-constraints.md), [contract retention](project-record-retention.md), [ticket assignment](project-ordered-claim.md), [quote expiry](project-record-timer.md) and conditional spending. Run these commands from the Runtime repository.

```sh
export GOWORK=off
go test -count=1 -run '^TestProject(BusinessEntrypoints|RecordPolicies|Ledger|OrderedClaim|RecordTimer|ConditionalUpdate|Localized|Dictionary|ImportColumn)' ./runtime/bootstrap/integrationtest
go test -count=25 -timeout=5m -run '^TestProject(LedgerConcurrent|ConditionalUpdate)' ./runtime/bootstrap/integrationtest
go test -count=1 -run '^Test(CheckProjectValidatesActionConcurrencyField|Project(ConcurrentRevisionWriters|ActionUsesDeclaredRevision|SoftDeleteAndRestoreCheckDeclaredRevision|LifecyclePreservesBusinessVersion))$' ./pkg/runtimehost ./runtime/bootstrap/integrationtest
```

A published dependency may expose the conditional mutation types while lacking the record policies or ledger operations. Inspect the selected version and rerun the behavioral tests before release. A successful model check alone cannot verify transaction and permission behavior.

## Problems solved

- Gives named business commands one atomic, least-privilege boundary for validation, coordinated writes, concurrency control, and stable refusals.

## Business scenarios

- Activating an account only from an eligible state and returning a stable conflict when the record changed concurrently.
- Issuing an invoice, reserving inventory, or submitting a case when several records must succeed or roll back together.
- Recording a local settlement intent atomically, then letting Integration perform the irreversible provider call after commit.

## Use when

- Use a Business Operation when plain CRUD cannot truthfully express the command.
- Declare only the Object capabilities the Handler algorithm actually needs.

## Do not use when

- Do not wrap ordinary create/update/delete merely to rename it.
- Do not open SQL, a database handle, a generic Runtime client, or direct network access from the Handler.

## How to use

Choose `object`, `record`, or `bulk` scope. Declare typed input/output, stable business errors, and the least-privilege capability operations. Use `get_for_update` or `conditional_update` for state-dependent writes.

## Adaptation cookbook

| Business requirement | Adapt with | Concrete implementation | Wrong adaptation |
| --- | --- | --- | --- |
| Activate an account only when it is pending. | Record-scoped Business Operation | Declare `account.activate`, request `get_for_update` or `conditional_update`, publish stable refusal codes, and grant the exact Operation permission. | Exposing unrestricted status update or checking the state only in the browser. |
| Issue an invoice and persist its issuance receipt together. | One atomic Handler with both Object capabilities | Read the invoice under concurrency control, update it, create the receipt, and return an error so Runtime rolls back both on failure. | Two HTTP calls, direct SQL, or committing the invoice before receipt creation. |
| Settle an invoice and charge a payment Provider. | Atomic local Operation plus governed post-commit Integration invocation | Commit the settlement intent and stable provider idempotency identity locally; dispatch the typed Provider operation after commit and reconcile its receipt. | Holding the database transaction open during the network call or retrying with a fresh provider identity. |
| Rename ordinary customer update to “save customer”. | Runtime CRUD | Keep ordinary field persistence on the generated update capability. | Creating a Business Operation that adds no business rule, transaction, or stable command meaning. |

## Example

Product request: “Activate an account only when it is pending, and return a stable conflict when another actor changed it.”

```json
{
  "schema_version": "domainry.model/v3",
  "operations": [
    {
      "key": "account.activate",
      "name": "Activate account",
      "object_key": "account",
      "owner": "business",
      "scope": "record",
      "input": [{"key": "expected_version", "name": "Expected version", "type": "integer", "required": true}],
      "output": [{"key": "status", "name": "Status", "type": "select", "options": ["active"]}],
      "errors": [
        {"code": "account.not_pending", "message": "Only a pending account can be activated"},
        {"code": "account.activation_conflict", "message": "Account changed before activation"}
      ],
      "capabilities": [
        {"object_key": "account", "operations": ["get_for_update", "conditional_update"]}
      ]
    }
  ]
}
```

The Handler reads the routed record under lock, compares `expected_version`, verifies `status == pending`, performs the conditional update, records actor/time, and returns errors unchanged so Runtime rolls back the complete command. Use the Operation invocation identity as the idempotency key: a replay returns the prior result, while a stale version returns `account.activation_conflict`; neither repeats side effects.

## Permissions and scope

Grant the exact `account.activate` permission to allowed Roles. The Operation’s data scope controls its generated Object access; Object CRUD permissions do not imply the named command.

An internal `record_operation` queued by `RunBusinessJob` can set `HandlerDescriptor.RecordTimerReplaySafe` when every effect can run again after a partial attempt. A retry uses the same target and idempotency key. The Action lease and fencing token govern who may complete the receipt. A completed receipt replays its result. Use a durable intent for external writes. Replay-safe timers reject synchronous Connector write and reserve calls.

An operator can inspect a timer with a durable failure event after retrying or resolving it. Repeating a successful dead-letter command with the same idempotency key returns the original receipt and the timer's current state. Recovery actions are available while the timer is failed.

When a transaction commits a timer that is already due, Runtime signals its local record timer worker. The worker claims the timer from storage. Periodic scans recover future timers, work committed by other processes and missed signals. A persisted failure or scheduled retry counts as worker progress, so the worker checks other due timers at its active interval. Each timer retains its own retry schedule.

## Boundaries

Waiting, approval tasks, recurrence, analytical reports, notification policy, and provider protocol belong to their own owners. If the required typed capability is absent, implement the smallest source-owned contract extension and its Deck schema, semantic validation, lowering/codegen, generated authority, and acceptance tests; do not weaken or abandon the business command.
