# Retain a contract during a legal hold

A contract is due for deletion. Legal places a hold after the clerk opens the form. At commit time Runtime asks embedded Lifecycle about that contract in the same tenant and transaction. The request fails even if the previous plan passed. Releasing a hold authorizes no deletion by itself. The clerk submits an independently authorized operation and the retention period must also have expired.

**Release status.** This requires the local Runtime changes and a Lifecycle module implementing the transactional [record retention port](../../runtime/infrastructure/persistence/database/record_retention.go). The selected Lifecycle `v0.1.52` lacks it. Plane's Runtime `v0.1.389` also lacks the declaration. Use both published packages containing the feature before enabling this in a generated project. Current validation covers embedded SQLite.

## Choose a policy for each protected object

Use this [test model](../../runtime/bootstrap/integrationtest/project_retention_test.go) to compare physical and soft deletion. The empty role is deliberate. The tests attach explicit actors. Grant your actual role the object operation, row scope, relevant field access and any required Action permission.

```json
{
  "schema_version": "1",
  "project": {
    "key": "agreements",
    "name": "Agreements",
    "time_zone": "UTC",
    "initial_tenant_administrator_role": "admin"
  },
  "objects": {
    "contract": {
      "name": "Contract",
      "fields": {
        "subject": "text!;lifecycle_subject_identity;lifecycle_erase=retain",
        "contact": "text;lifecycle_erase=delete"
      },
      "lifecycle_policy": {
        "mode": "mutable",
        "retention": {
          "policy_key": "record.contract.v1"
        }
      }
    },
    "notice": {
      "name": "Notice",
      "fields": {
        "title": "text!",
        "status": "select![active|deleted]=active",
        "deleted_by": "text",
        "deleted_at": "datetime"
      },
      "lifecycle_policy": {
        "mode": "soft_delete_only",
        "retention": {
          "policy_key": "record.contract.v1"
        }
      }
    }
  },
  "roles": {
    "admin": {
      "name": "Admin",
      "permissions": []
    }
  }
}
```

1. Have an authorized governor publish `record.contract.v1` for owner `record`. The policy must allow legal holds, use product or legal-audit retention and provide a valid default duration and minimum. Status-dependent retention and extra policy-specific reference checks are unsupported. The deployment may use the existing `record.object.default.v1` if it meets the requirement. The tenant's published policy takes precedence over the installation default.
2. Bind only `lifecycle_policy.retention.policy_key`. The [project checker](../../runtime/domain/project/model/record_retention.go) accepts `mutable`, `immutable_after_state` and `soft_delete_only`. Existing immutable states still apply. A project cannot supply hold flags, deadlines, an override duration or the decision clock. Soft deletion markers must survive subject erasure. Set `lifecycle_erase=retain` on each marker if the project default would erase it.
3. For a record-specific hold, use the tenant, owner `record`, object key and the public record ID. An empty resource selector widens the hold. Use the separate Lifecycle release operation with the applicable data scope, authority and evidence. The business Handler has no release operation. Lifecycle rejects release inside a host transaction. Report a decision time after the hold began and no later than the server clock. The host stamps the actual release once.
4. Delete through the normal record API or a Handler granted delete on the target. See [retireContract](../../runtime/bootstrap/integrationtest/project_retention_module_test.go) for the full descriptor and invocation. No new Handler capability is required. Direct store writes and `conditional_update_many` are disallowed on protected objects.

## What the transaction checks

| Operation | Retention starts at | Additional checks |
|---|---|---|
| Physical delete or soft delete | Stored `created_at` | Live row authorization and the existing relation rules apply. A denied parent deletion rolls back any staged reference clearing. |
| Subject erasure | Stored `created_at` | The current policy must allow anonymization or erasure. Preparation grants no permission. Each affected record is checked when the owner applies the plan. |
| Final purge of a soft-deleted row | Stored `deleted_at` | The row must still be marked deleted. The owner checks workflow references and the latest policy and holds before archiving and purging in the same SQL transaction. |

The earliest eligible time is the applicable timestamp plus the policy's default retention. An active hold still blocks the write at and after that time. A protected request fails if the policy or transactional port is unavailable. A hold or unexpired period returns `backend.policy.retention_guard` to the record caller without the reason, hold ID or deadline. The worker skips blocked candidates. The audit event `lifecycle.record.destruction_authorized` records a successful decision with its intent and policy revision. An injected failure before commit rolls it back with the record and receipt.

The guard applies to destructive operations. It does not freeze ordinary edits or introduce automatic cascades. Go through the [related record rules](project-related-constraints.md) and existing delete permissions independently. Archiving without purging, separate file storage and cross-service coordination have their own owner boundaries.

## Verify the selected packages

```sh
GOWORK=off go list -m github.com/domainry/domainry-lifecycle
GOWORK=off go test -count=1 ./pkg/runtimehost ./runtime/domain/record/validation ./runtime/bootstrap/runtime ./runtime/bootstrap/integrationtest -run 'Retention|BusinessEntrypoints/retention'
```

With the pinned module the [module test](../../runtime/bootstrap/integrationtest/project_retention_module_test.go) verifies refusal. To require a real published policy, hold, release, rollback, replay, erase, purge and four audit decisions, run this gate against the candidate package. It fails if the port is missing.

```sh
GOWORK=off RUNTIME_REQUIRE_RECORD_RETENTION=1 go test -race -count=1 ./runtime/bootstrap/integrationtest -run '^TestProjectRetentionModule$' -v
```
