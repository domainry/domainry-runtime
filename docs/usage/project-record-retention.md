# Retain a contract during a legal hold

A contract is due for deletion. Legal places a hold after the clerk opens the form. At commit time Runtime asks embedded Lifecycle about that contract in the same tenant and transaction. The request fails even if the previous plan passed. Releasing a hold authorizes no deletion by itself. The clerk submits an independently authorized operation and the retention period must also have expired.

**Release status.** This requires the local Runtime changes and a Lifecycle module implementing the transactional [record retention port](../../runtime/infrastructure/persistence/database/record_retention.go). The selected Lifecycle `v0.1.52` lacks it. Plane's Runtime `v0.1.392` accepts the model declaration. With the pinned Lifecycle version, the protected project cannot start. The Runtime workspace now selects Lifecycle directly from the retention declaration, even without file fields or governance roles. Use both published packages containing the feature before enabling this in a generated project. Current validation covers embedded SQLite.

## Choose a policy for each protected object

The [contract project](../../testsupport/contractproject/contract.go) compares physical and soft deletion using explicit test identities. For a running host, use a project-owned role such as `custodian`. Identity already owns `admin`. The sample below grants permission to work with contracts. Only a separately authorized governor can publish policies or release holds.

```json
{
  "schema_version": "1",
  "project": {
    "key": "agreements",
    "name": "Agreements",
    "time_zone": "UTC",
    "initial_tenant_administrator_role": "custodian"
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
    "custodian": {
      "name": "Custodian",
      "permissions": ["contract.read;all", "contract.create;all", "contract.delete;all"]
    }
  }
}
```

1. Have an authorized governor publish `record.contract.v1` for owner `record`. The policy must allow legal holds, use product or legal-audit retention and provide a valid default duration and minimum. Status-dependent retention and extra policy-specific reference checks are unsupported. The deployment may use the existing `record.object.default.v1` if it meets the requirement. The tenant's published policy takes precedence over the installation default.
2. Bind only `lifecycle_policy.retention.policy_key`. The [project checker](../../runtime/domain/project/model/record_retention.go) accepts `mutable`, `immutable_after_state` and `soft_delete_only`. Existing immutable states still apply. A project cannot supply hold flags, deadlines, an override duration or the decision clock. Soft deletion markers must survive subject erasure. Set `lifecycle_erase=retain` on each marker if the project default would erase it.
3. For a record-specific hold, use the tenant, owner `record`, object key and the public record ID. An empty resource selector widens the hold. Use the separate Lifecycle release operation with the applicable data scope, authority and evidence. The business Handler has no release operation. Lifecycle rejects release inside a host transaction. Report a decision time after the hold began and no later than the server clock. The host stamps the actual release once.
4. Delete through the normal record API or a Handler granted delete on the target. See [retireContract](../../testsupport/contractproject/contract.go) for the descriptor and [the transport tests](../../runtime/bootstrap/transport/project_retention_entrypoints_test.go) for invocations. No new Handler capability is required. Direct store writes and `conditional_update_many` are disallowed on protected objects.

## What the transaction checks

| Operation | Retention starts at | Additional checks |
|---|---|---|
| Physical delete or soft delete | Stored `created_at` | Live row authorization and the existing relation rules apply. A denied parent deletion rolls back any staged reference clearing. |
| Subject erasure | Stored `created_at` | The current policy must allow anonymization or erasure. Preparation grants no permission. Each affected record is checked when the owner applies the plan. |
| Final purge of a soft-deleted row | Stored `deleted_at` | The row must still be marked deleted. The owner checks workflow references and the latest policy and holds before archiving and purging in the same SQL transaction. |

The earliest eligible time is the applicable timestamp plus the policy's default retention. An active hold still blocks the write at and after that time. A protected request fails if the policy or transactional port is unavailable. A hold or unexpired period returns `backend.policy.retention_guard` to the record caller without the reason, hold ID or deadline. The worker skips blocked candidates. The audit event `lifecycle.record.destruction_authorized` records a successful decision with its intent and policy revision. An injected failure before commit rolls it back with the record and receipt.

The guard applies to destructive operations. It does not freeze ordinary edits or introduce automatic cascades. Go through the [related record rules](project-related-constraints.md) and existing delete permissions independently. Archiving without purging, separate file storage and cross-service coordination have their own owner boundaries.

## Replay and restart

A failed deletion keeps its original decision for the same idempotency key. After release, submit a newly authorized request with a fresh key. Replaying a successful request must leave exactly one `lifecycle.record.destruction_authorized` event. HTTP DELETE, HTTP Action, Agent and Workflow use this rule. A Scheduler payload cannot supply a trusted record ID for `contract.retire`.

The [startup test](../../runtime/bootstrap/runtime/record_retention_test.go) opens a minimal project with no attachment, Workflow or governance permission. The host and database both select Lifecycle. The test creates a hold, closes the host, reopens the same SQLite database and checks rejection followed by an authorized release and deletion. The [external tenant installation test](../../runtime/infrastructure/persistence/database/tenantprovision/runtime_installation_test.go) also checks that installation preserves the selected schema.

## Verify the selected packages

```sh
GOWORK=off go list -m github.com/domainry/domainry-lifecycle
GOWORK=off bash scripts/ci/verify_runtime_composition.sh pr
```

Inspect `record_retention` in `.artifacts/runtime-composition/pr/project-entrypoints.json`. The pinned package reports `missing_port`. The [module test](../../runtime/bootstrap/integrationtest/project_retention_module_test.go) only verifies refusal in that mode. To require `transactional_owner`, run the following against the selected candidate. This includes hold enforcement after restart, the five transport checks, rollback, replay, erasure, purge and the four audit decisions in the module test. It fails if the port is missing.

```sh
GOWORK=off RUNTIME_REQUIRE_RECORD_RETENTION=1 go test -mod=readonly -p=1 -race -count=4 \
  -run '^Test(ProjectRetention.*|ExternalInstallationPreservesProjectCapabilities|InitializeExternalInstallationUsesConfiguredTenantAuthority|RecordRetentionEntryPoints|ProjectRecordRetentionAdmission|Check(Model|Project)RecordRetention.*)$' \
  ./runtime/bootstrap/integrationtest ./runtime/bootstrap/transport ./runtime/bootstrap/runtime \
  ./pkg/runtimehost ./runtime/infrastructure/persistence/database/tenantprovision
```
