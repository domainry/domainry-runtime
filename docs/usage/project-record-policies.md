# Project field settings and record policies

These examples target this Runtime source tree with `runtimeext-v75`. The `runtimeext-v69` dependency in Plane lacks these entries. Upgrade only after publication. Keep the dependency pinned to a published module. Check the selected version with `GOWORK=off go list -m github.com/domainry/domainry-runtime`.

For an editable quote expiry, see [record deadlines and cancellation](project-record-timer.md).

For a support queue, see [claiming the next authorized ticket](project-ordered-claim.md).

For deletion under a published retention policy or legal hold, see [contract retention](project-record-retention.md).

See [purchase and supplier constraints](project-related-constraints.md) for direct relation checks, per-purchase limits and blocking changes to the parent.

See [dictionary options and import columns](project-dictionary-options.md) for single and multiple selections, retired codes and column mapping.

See [translated record fields](project-localized-content.md) for language fallback, permissions, imports and Action examples.

Use the [wallet ledger guide](project-ledger.md) for dedicated posting, reversal and reconciliation Actions.

## Declare the stored fields

Place these objects under `objects` in the application model. Run `runtimehost.CheckModel` on the complete model before initialization.

```json
{
  "purchase": {
    "name": "Purchase",
    "fields": {
      "reference": "text!;unique;max_length=28",
      "status": "select![draft|submitted|approved]=draft",
      "supplier": "text",
      "amount": "currency!;exclusive_min=0",
      "ceiling": "currency!;exclusive_min=0",
      "accepted": "boolean",
      "tags": "multi_select[urgent|repair|delivery];max_items=2",
      "department": "relation->department",
      "cost_center": "relation->cost_center",
      "rate": "percent=1.225",
      "note": "text",
      "free": "boolean",
      "units": "integer"
    },
    "field_policies": {
      "reference": {"generated_code": {"prefix": "PO"}},
      "supplier": {"indexed": true},
      "amount": {"numeric": {"precision": 22, "scale": 3, "rounding": "half_even", "currency_code": "CNY"}},
      "ceiling": {"numeric": {"precision": 22, "scale": 2, "currency_code": "CNY"}},
      "rate": {"numeric": {"precision": 6, "scale": 2, "rounding": "half_up"}}
    }
  },
  "department": {"name": "Department", "fields": {"name": "text!"}},
  "cost_center": {"name": "Cost center", "fields": {"name": "text!"}}
}
```

- `numeric` applies to `currency` and `percent`. Specify precision from 1 through 38 and scale from 0 through precision. Rounding defaults to `half_even`. Other modes are `half_up`, `down`, `up`, `floor` and `ceiling`. The three-letter currency code is optional for currency and defaults to `XXX`. Currency conversion belongs to the application.
- Send exact amounts as decimal strings. Runtime normalizes before checking bounds and precision. The rate above defaults to `1.23`. Changing scale, precision, currency or the meaning of a populated exact field fails with `backend.metadata.decimal_storage_conflict`. No values are converted. Rounding changes affect future inputs.
- `min` and `max` include the endpoint. `exclusive_min` and `exclusive_max` exclude it. Choose one spelling per side. An integer strictly between zero and one has no representable value, so the model check rejects it. It also checks defaults after rounding.
- For `multi_select`, list stable keys in brackets. The optional `!` precedes the brackets and requires a nonempty set. `max_items` counts distinct keys after trimming and deduplication. The default is 100 and the maximum is 1000. An input of `["urgent", "repair", "urgent"]` stores `["repair", "urgent"]`. A third distinct key, an unknown key or a scalar default fails. In CSV supply a quoted JSON array. This syntax does not enable JSON business fields in Plane.
- `indexed: true` creates an ordinary, nonunique index. Use it for text, email, phone, select, integer, number, currency, percent, date, datetime or boolean. Relations and unique fields already have indexes. Omit the setting to remove a managed ordinary index. The query planner still chooses the actual plan.

## Generate a purchase reference

The purchase example gives Runtime ownership of `reference`. Omit it from create and update payloads, Action mutations and CSV headers. A caller-supplied value, including null or an empty cell, is rejected with `backend.validation.generated_code_read_only`. The preview does not allocate a number. A before-write hook cannot change the generated value.

- Use required unique text without a default, pattern or second field policy. The prefix has 1 to 12 uppercase ASCII letters or digits and starts with a letter. Allow exactly the prefix length plus 26 characters when setting length bounds.
- Runtime uses the creation instant in the project time zone (UTC when omitted) and 16 Base32 characters derived from the entire record ID. An example is `PO-20270101-JRWK7PAKM4NH5V2C`. The suffix is stable and has no ordering semantics.
- The unique index covers one tenant and field. A collision rolls back the transaction. Retrying a successful operation with the same idempotency key and payload returns its original identity and code. A new operation gets its own identity. Changing the prefix affects later creates only.
- Use this for display references. Periodic counters, gap-free invoice sequences and regulatory numbering need separate allocation rules. Development samples reuse the code policy. The generator skips objects with aggregate or interval constraints that require coordinated writes.

## Keep one live code per tenant and region

This independent example uses `constraints` on a different object. Each constraint has a stable project key. Runtime includes the object and constraint type in the stored rule identity.

```json
{
  "reservation": {
    "name": "Reservation",
    "fields": {
      "region": "text!",
      "code": "text",
      "status": "select![pending|active|closed]=pending"
    },
    "constraints": {
      "live_code": {
        "conditional_unique": {
          "fields": ["region", "code"],
          "condition_field": "status",
          "condition_values": ["pending", "active"]
        }
      }
    }
  }
}
```

The discriminator must be a required select. Every participating key must be present while the rule matches. Pending and active share one unique key. Closing a reservation releases it. An update or restore that re-enters the live set must compete for the same key. Runtime supplies the tenant automatically. A precheck reports conflicts early and the database index arbitrates concurrent changes.

The compiler rejects unknown fields, duplicated options, the discriminator as part of the key and redundant unconditional uniqueness. Reordering the set of active states preserves the model identity. Reordering key fields changes the index access path. SQLite tests verify that if replacement index creation fails, the previous index remains in force. This test covers a single table.

## Restrict file claims

```json
{
  "agreement": {
    "name": "Agreement",
    "fields": {"contract": "file", "evidence": "file_list"},
    "field_policies": {
      "contract": {"file": {"max_size_bytes": 5242880, "allowed_mime_types": ["application/pdf"]}},
      "evidence": {"file": {"max_files": 3, "allowed_mime_types": ["image/jpeg", "image/png"]}}
    }
  }
}
```

- A file defaults to 5 MiB and is capped at 128 MiB. Lists default to 10 files with a ceiling of 100. Only lists accept `max_files`. A project may restrict the [host media types](../../runtime/domain/record/model/record_file_media.go). It cannot supply `scan_required` or issue its own receipt.
- Upload against the exact object and field. Wait for the host's clean scan before binding. Provide the stored filename, file ID, type, byte size, SHA-256 digest and scan receipt. CSV imports take a JSON object or list in a properly quoted cell. Preview and apply check changed claims against the original uploader, tenant, field, scan and stored blob. Removing a claim or changing an unrelated field does not require the uploader's credentials.
- A derived file requires the Action's file operation grant and write authority for the target object. The scanner is the same host adapter as for uploads. Retrying a pending scan must retain its original subject. A quarantined result cannot turn into a clean receipt by retrying. The built-in scanner checks signatures and content types. Deployment-specific scanning requires its own adapter and verification.
- A record download must pass current record access and binding checks. The [integration test](../../runtime/bootstrap/integrationtest/project_file_policy_test.go) uses a local blob store and Lifecycle with SQLite. It supplies the principal in process. Real login, remote storage and an external scanner require separate verification.

## Reserve a time interval on SQLite

```json
{
  "booking": {
    "name": "Booking",
    "lifecycle_policy": {"mode": "soft_delete_only", "restore_status": "confirmed"},
    "fields": {
      "building": "text!", "room": "text!",
      "start_at": "datetime!", "end_at": "datetime!",
      "deleted_at": "datetime", "deleted_by": "text",
      "status": "select![confirmed|cancelled|deleted]=confirmed"
    },
    "constraints": {
      "room_slot": {
        "temporal_exclusion": {
          "scope_fields": ["building", "room"],
          "start_field": "start_at", "end_field": "end_at",
          "status_field": "status", "excluded_statuses": ["cancelled", "deleted"]
        }
      }
    }
  }
}
```

All scope fields must match within a tenant for a conflict. Use distinct, required resource identifiers and two required datetimes. Supply RFC 3339 instants with at most millisecond precision. Start must precede end, including cancelled slots. The interval includes its start and excludes its end, so 09:00–10:00 and 10:00–11:00 can coexist. Offsets are compared as instants. Omit both status settings to include every record. Otherwise use a required select and exclude a nonempty proper subset of its options.

The precheck reports `backend.policy.temporal_exclusion` without revealing an inaccessible booking ID. The commit checks occupancy again under the SQLite writer reservation, including empty slots. An owned transaction makes up to three reservation attempts before any business changes. An enclosing Action or Workflow owns rollback and retry. Set-based conditional updates are blocked. The model cannot be installed on a database without a temporal write reservation implementation. This contract checks new writes and does not repair pre-existing overlaps.

### Restore a deleted record

With `soft_delete_only`, use a required `status` select containing `deleted` and a live restore target. Omit `restore_status` only if `active` is an option. Runtime writes and clears the optional `deleted_at` datetime and `deleted_by` text markers. An ordinary status edit cannot delete or recover a row.

If a project state machine governs `status`, declare the allowed transitions into and out of `deleted`. The respective Handlers must declare `ObjectCapabilityDelete` or `ObjectCapabilityRestore` and invoke that mutation. A restore can only transition to the configured target. The original actor still needs permission to execute the Action. An occupied slot or a conflicting conditional unique key aborts the restore. After a terminal Action conflict, use a fresh key once the conflict is resolved. See the [SQLite restore tests](../../runtime/bootstrap/integrationtest/project_restore_test.go).

A registered restore Handler can restore a readable record within the caller's Action scope without general update permission. For example, a supplier manager may read all suppliers but restore only their own. The internal write checks the owner and organization recorded on the row. Direct record updates still require their own authorization. See the [supplier entry point tests](../../runtime/bootstrap/transport/project_restore_entrypoints_test.go).

## Delete a referenced record

Deleting a department normally fails while any live purchase refers to it. This covers both hard and soft deletion. To allow a purchase to survive without its department, add `"department": {"on_delete": "set_null"}` to the existing `purchase.field_policies` map. Leave `cost_center` unchanged for the default `restrict` behavior. With the `AtLeastOneOf` rule below, every affected purchase must retain a readable cost center. One violation prevents the entire deletion.

- Declare this only on an optional relation between project objects. The source must support independent updates. The model rejects defaults, lifecycle subject links, append-only objects, module targets and `cascade`.
- The caller needs delete access on the parent and update access within the scope of each child. A business Handler must also declare the child’s `ObjectCapabilityUpdate`. Granting the parent operation or child creation alone cannot authorize a clear. A custom Action with an earlier pending change to the same child must resolve that conflict before requesting a clear.
- Runtime combines matching fields into one update per child. Each update runs the normal workflow, state, field lock and validation checks. It records one update audit and checks both the record version and the original relation values at write time. The batch checks for live references again before commit. A conflict rolls back the child changes and the deletion together.

The [SQLite tests](../../runtime/bootstrap/integrationtest/project_relation_delete_test.go) use a support note that can refer to either a customer or a supplier. The [Action suite](../../runtime/bootstrap/integrationtest/project_relation_delete_action_test.go) covers missing grants, row scope, a new reference staged in the same transaction and recovery from an injected commit failure.

## Limit total refunds on SQLite

Place these two entries under `objects`. Each live refund in a counted status consumes a slot and contributes its exact amount to the payment total.

```json
{
  "payment": {
    "name": "Payment",
    "fields": {
      "paid": "currency!;min=0",
      "capacity": "integer!=10;min=0"
    },
    "field_policies": {
      "paid": {"numeric": {"precision": 22, "scale": 2, "currency_code": "CNY"}}
    }
  },
  "refund": {
    "name": "Refund",
    "fields": {
      "payment": "relation!->payment",
      "amount": "currency!;min=0",
      "status": "select![pending|posted|void]=pending"
    },
    "field_policies": {
      "amount": {"numeric": {"precision": 23, "scale": 3, "currency_code": "CNY"}}
    },
    "constraints": {
      "paid_limit": {
        "related_aggregate": {
          "relation_field": "payment",
          "aggregate": "sum",
          "value_field": "amount",
          "limit_field": "paid",
          "status_field": "status",
          "included_statuses": ["pending", "posted"]
        }
      },
      "count_limit": {
        "related_aggregate": {
          "relation_field": "payment",
          "aggregate": "count",
          "limit_field": "capacity",
          "status_field": "status",
          "included_statuses": ["pending", "posted"]
        }
      }
    }
  }
}
```

- Use one required direct relation to a different project object. The rule always enforces `total <= limit`. Omit both status settings to include all live children. Otherwise, use a required select and a nonempty subset of its options.
- For `sum`, require both operands. Use the same explicit currency code or the same integer unit on both fields, such as `integer!;unit=piece`. Each amount retains its own precision and scale. There is no currency conversion. Set `min=0` to exclude signed adjustments. For `count`, omit `value_field` and use a required integer limit without units.
- A change to a limit rechecks its children. A move rechecks both parents. A deleted child releases its share and a restore checks capacity again. A parent cannot disappear while any live child still references it, even in an excluded status.
- Authorization still applies to each write. Totals include hidden rows in the same tenant. Exceeding a limit returns `backend.policy.related_aggregate_invariant` with the rule key and omits private record IDs and amounts. A missing parent returns `backend.policy.related_record_missing` at commit.
- Record and Action service errors carry `object` and `policy`. For example, `refund.related_aggregate.paid_limit` identifies the child rule even when a payment update triggered it. A terminal rejection replays that rule for the same request and key after capacity becomes available. Use a new key to try again. Reusing a failed import key with changed input raises an idempotency conflict.
- Record batches, Actions and Workflow decisions check the final state inside the transaction before success. Starting at 90 of 100, releasing 30 and adding 40 succeeds in either order. Adding 40.001 instead rolls back all staged records and side effects. Use an idempotency key when retrying. Set-based `conditional_update_many` is rejected for both objects.
- For either object in this rule, one import apply call or one Data Exchange batch commits together with its optional receipt. A multi-batch file has separate transactions. Preview alone cannot guarantee available capacity. Other objects retain per-row import behavior.
- SQLite reserves the writer and indexes the tenant, relation, deletion flag and optional status. Each affected rule and parent is checked once. Exact sums stream the matching rows, so budget for the largest parent. Installing this policy requires a database with the write reservation capability. Existing data is checked when touched. There is no automatic repair.

## Register the business rules

Use this function in the project's composition package alongside the two business handlers. Register it through the project's extension recipe. The handler for each action must target `purchase`, declare update or conditional update authority and submit the state change through the Runtime mutation API.

```go
func registerPurchaseRules(project *runtimeext.ProjectExtensions) {
    paid := false
    project.Definitions.RecordPolicies = append(project.Definitions.RecordPolicies, runtimeext.RecordPolicySet{
        ObjectKey: "purchase",
        AtLeastOneOf: []runtimeext.AtLeastOneOf{{
            Key: "charging", Fields: []string{"department", "cost_center"},
        }},
        CompareFields: []runtimeext.CompareFields{{
            Key: "budget", Left: "amount", Operator: runtimeext.CompareLTE, Right: "ceiling",
        }},
        RequireTrue: []runtimeext.RequireTrue{{
            Key: "terms", Field: "accepted",
        }},
        ThresholdPermissions: []runtimeext.ThresholdPermission{{
            Key: "large_order", Field: "amount", Operator: runtimeext.CompareGT,
            Threshold: "5000.00", Permission: "purchase.approve",
        }},
        RequireWhen: []runtimeext.RequireWhen{{
            Key: "paid_quantity", Field: "free", EqualsBool: &paid,
            RequiredFields: []string{"units"},
        }},
        StateMachine: &runtimeext.StateMachine{
            Key: "purchase_flow", Field: "status", Initial: "draft",
            Transitions: []runtimeext.Transition{
                {From: "draft", To: "submitted", ActionKey: "purchase.submit",
                    RequiredFields: []string{"supplier"}},
                {From: "submitted", To: "approved", ActionKey: "purchase.approve",
                    UnchangedFields: []string{"amount", "supplier"}},
            },
        },
        FieldLocks: []runtimeext.FieldLock{{
            Key: "approved_terms", StateField: "status",
            States: []string{"approved"}, Fields: []string{"supplier", "amount"},
        }},
    })
}
```

Run `runtimehost.CheckProject` with the actual extension factory. It checks field and handler references against the project model. A missing handler fails the check. Each object has one policy set and at most one state machine. Rule keys are unique within the set. A policy-only change updates the project release identity and Action revision independently of the storage model hash.

- `AtLeastOneOf` accepts one or more of at least two optional project relations. Each populated relation must resolve in the current tenant and pass the existing relation authorization check. After access is revoked the caller can replace or remove a stale reference if another valid one remains. Updating an unrelated field while retaining the stale reference fails.
- `CompareFields` compares integers and numbers, percentages, dates, instants, or amounts with the same explicit currency code. Each amount uses its own rounding and scale. Text supports only literal inequality with `CompareNE`. If either operand is optional, set `Missing` to `runtimeext.CompareRequireBoth` or `runtimeext.CompareSkipMissing`. The first rejects even two absent operands. The second skips a comparison whenever either operand is absent.
- `RequireTrue` requires a boolean with no default. Send JSON `true` or the CSV cell `true`. A string in JSON, the number 1 and a CSV cell containing `yes` all fail. A partial update can retain an existing true value.
- `ThresholdPermission` checks the amount before and after a write. Here an amount above 5000 requires the original actor to hold `purchase.approve` for both applicable record scopes. This applies to drafts, lowering the amount, note edits, submission, deletion and restore. A Handler's write grant alone is insufficient. This rule authorizes writes and does not start a workflow. Choose it only if large drafts should also be restricted.
- Thresholds accept `CompareGT` or `CompareGTE` for a single integer, currency or percent field. Supply a decimal string that fits without rounding. The permission must be registered for the same object. Omit `Operations` for all writes or list specific operations from `create`, `update`, `delete` and `restore`. CSV imports use `create`. System tasks require an explicit matching capability.
- Pick one predicate per requirement. Use `OneOf` for select values, `EqualsBool` for a boolean or `Missing` for absence. An explicit false value or zero satisfies presence. The rule sees the merged candidate.
- An omitted state on create starts at `draft`. Explicit clearing, creating an approved purchase, jumping over submission and editing a state through ordinary update are rejected. The authenticated actor must hold the declared Action permission. The project and Workflow still own assignee selection, routing and separation of duties.
- `UnchangedFields` protects the approval request itself. A lock uses the previous state to protect later writes, including automation changes. A user who passes all other write rules can still edit a note. Use the same idempotency key for retries of an accepted Action.
- CSV preview applies the same static project policies. Preview cannot guarantee atomic delivery across jobs or external systems.

### Match approval rules and stage a notification

Use the same state field in the registered state machine and the automation rule. For a transition trigger, `FromState` and `ToState` both refer to the registered field, even when the object also has a separate `status` select. Omit either endpoint to match any value at that endpoint. A transition still requires a change. A `ChangedFields` filter must also match. Without a machine, give the state field a conventional name such as `status` or `state`. A priority select alone does not define a state machine.

The [approval Action](../../runtime/bootstrap/runtime/approval_notification_test.go) protects the amount on approval and stages the notification only after the record mutation succeeds. Read notification variables from the returned record. Give each logical event a stable `SourceEventID` within its tenant and application. Retry the Action with the original idempotency key. A conflicting event insert rolls back the purchase update.

`NotificationReceipt.ID` identifies the embedded event or the application's queued SaaS publication. It is a staging receipt. After commit, the relay records the remote event ID only when the acknowledgement matches the tenant, source event ID and event type. A lost response can result in several requests. The receiver must deduplicate them by the same source identity.

## Reproduce the evidence

Run in the Runtime repository.

```sh
GOWORK=off go test -count=1 -run '^Test(CheckModelRelationDelete|ProjectRelationDelete|ProjectRelationBatch)' ./pkg/runtimehost ./runtime/bootstrap/integrationtest ./runtime/infrastructure/persistence/database/record
GOWORK=off go test -count=1 ./pkg/runtimehost -run 'TestCheck(ModelGeneratedCode|ModelRelatedAggregate|ProjectRejectsSetUpdates|ModelOpenNumericEndpoints|ModelMultiSelect|ModelValidatesRestore|ProjectMatchesRestore|ProjectValidates|ModelClosedFieldPolicies|ModelFilePolicy|ModelTemporalExclusion|ModelConditionalUnique|Project.*RecordPolic|ProjectClosesPolicy)'
GOWORK=off go test -count=1 ./runtime/bootstrap/integrationtest -run '^TestProject(GeneratedCode|Aggregate|Restore|MultiSelect|Comparison|Threshold|AtLeastOneOf|ExactFieldPolicies|RecordPolicies|File|TemporalExclusion|ConditionalUnique)'
GOWORK=off go test -count=1 ./runtime/infrastructure/persistence/database/appschema -run '^Test(ProjectAggregate|ProjectFieldPoliciesOnInstalled|ProjectTemporalExclusion|FailedConditionalIndexChange)'
GOWORK=off go test -count=1 ./runtime/infrastructure/persistence/database/record ./runtime/infrastructure/persistence/database/workflow -run '^Test(Temporal|ProjectAggregate|ProjectGeneratedCode)'
GOWORK=off go test -count=1 ./runtime/application/upload ./runtime/transport/http/uploads
GOWORK=off go test -count=1 ./runtime/bootstrap/runtime -run '^TestApprovalNotification'
GOWORK=off go test -count=1 ./runtime/application/automation -run '^TestAutomationAfterOutbox'
GOWORK=off go test -count=1 ./runtime/application/record -run '^TestProject(GeneratedCode|FieldLockAfterAutomation|AssertionsRecheck)'
GOWORK=off go test -count=1 ./runtime/application/devdata ./runtime/domain/record/policy -run '^TestGenerated'
GOWORK=off go test -count=1 ./runtime/domain/record/validation ./runtime/domain/record/service -run '^Test(ProjectComparison|ProjectThreshold|SystemThreshold|AuthorizedRelation)'
```

The [purchase integration test](../../runtime/bootstrap/integrationtest/project_record_policy_test.go) includes executable handler descriptors, grants, a second object's approval log and competing callers. It invokes the Action service in process against SQLite. The log verifies transactional rollback and replay. The [HTTP relay test](../../runtime/bootstrap/runtime/approval_notification_http_test.go) uses the remote SDK over loopback, a controlled identity directory and a real Notification module with SQLite. It injects three acknowledgement failures after the receiver commits. Four requests produce one inbox item. This covers worker replacement against the same store. A deployed SaaS environment, provider delivery and process restarts require separate tests.
