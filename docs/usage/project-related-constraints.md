# Check purchases against a supplier

R20, R21 and R22 share two project declarations. An open purchase requires an approved or trial supplier. Its amount may not exceed that supplier's per-purchase ceiling. When someone disables the supplier or lowers its ceiling, Runtime checks open purchases again, including purchases that person cannot see.

This guide targets the local Runtime working tree. Plane's selected release `v0.1.389` lacks these declarations. Check the version selected by your project with `GOWORK=off go list -m github.com/domainry/domainry-runtime`. Use a published package containing these changes before adopting the example.

## Declare both rules on the child

This is the complete [SQLite fixture](../../runtime/bootstrap/integrationtest/project_relation_guard_test.go). Its role intentionally starts with no permissions. Tests attach explicit permissions to individual actors. Configure the actual roles and data scopes in your project before making requests.

```json
{
  "schema_version": "1",
  "project": {
    "key": "buying",
    "name": "Buying",
    "time_zone": "UTC",
    "initial_tenant_administrator_role": "admin"
  },
  "objects": {
    "supplier": {
      "name": "Supplier",
      "fields": {
        "name": "text!",
        "status": "select![approved|trial|disabled]=approved",
        "ceiling": "currency!;min=0"
      },
      "field_policies": {
        "ceiling": {
          "numeric": {
            "precision": 22,
            "scale": 2,
            "currency_code": "CNY"
          }
        }
      }
    },
    "purchase": {
      "name": "Purchase",
      "fields": {
        "supplier": "relation!->supplier",
        "amount": "currency!;min=0",
        "status": "select![open|closed|deleted]=open",
        "note": "text",
        "deleted_at": "datetime",
        "deleted_by": "text"
      },
      "lifecycle_policy": {
        "mode": "soft_delete_only",
        "restore_status": "open"
      },
      "field_policies": {
        "amount": {
          "numeric": {
            "precision": 23,
            "scale": 3,
            "currency_code": "CNY"
          }
        }
      },
      "constraints": {
        "approved_supplier": {
          "related_state": {
            "relation_field": "supplier",
            "target_field": "status",
            "allowed_values": [
              "approved",
              "trial"
            ],
            "status_field": "status",
            "included_statuses": [
              "open"
            ]
          }
        },
        "per_purchase": {
          "related_limit": {
            "relation_field": "supplier",
            "value_field": "amount",
            "limit_field": "ceiling",
            "status_field": "status",
            "included_statuses": [
              "open"
            ]
          }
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

`related_state` selects a required static `select` on the parent. Supply a nonempty set of allowed codes. `related_limit` compares the normalized child value with the parent ceiling. Both operands must be required integers with the same explicit unit or currencies with the same explicit currency code. Each currency keeps its own precision and scale. Each declaration uses one required direct relation to another project object.

Omit both `status_field` and `included_statuses` to check every live child. Otherwise use a required static child `select` and a nonempty subset of its codes. The [model compiler](../../runtime/domain/project/model/relation_guard.go) rejects unknown codes, duplicates, nested paths, arbitrary queries and lookup overrides. It [registers reverse checks](../../runtime/domain/project/model/relation_constraint.go) on the parent automatically. The project supplies no reverse query or privileged read.

## Exercise the contract

1. Create an approved supplier with `name` set to `A` and `ceiling` set to `"10.00"`. Use its returned ID as `supplier` on each purchase. The default status is `open`.
2. Create purchases of `"6.000"` and `"10.000"`. Both succeed. Another purchase of `"10.001"` fails. Use [related_aggregate](project-record-policies.md) to cap the total across purchases. Use a conditional update to debit a balance.
3. Try setting the supplier's `status` to `disabled` or its `ceiling` to `"9.99"`. Each fails. Close both purchases, then disable the supplier. Reopening a purchase now fails. A soft-deleted purchase is excluded until restored, when the same rules apply again.

The actor needs the operation grant and row scope for the requested write, independent read access to the target row, and clear read access to each participating field on both objects. A masked field or one requiring record-dependent read policy evaluation fails closed. These checks also apply to unchanged references, import rows and earlier writes staged by the same Action. The [validator](../../runtime/domain/record/service/relation_guard.go) authorizes all operands before checking any value.

| Outcome | Public response |
|---|---|
| Target missing, deleted, in another tenant, outside the read scope, or a protected operand | `backend.relation.unavailable` |
| Invalid state, exceeded ceiling, changed target version, or a blocking purchase | `backend.policy.related_conflict` |

The transaction reads the target revision captured during planning. Changing the supplier name alone can invalidate an outstanding plan. Submit a fresh request after re-reading relevant data. The [commit check](../../runtime/infrastructure/persistence/database/record/relation_guard.go) verifies prior staged writes separately, then checks the final rows of the complete batch. For a disallowed state it only tests for a live matching child. For a ceiling it compares the largest applicable single amount. Neither path reports a hidden identifier, count, status or amount.

SQLite reserves the write before checking the transaction image. An engine without the required reservation capability rejects the model. Direct store writes and `conditional_update_many` on either endpoint are blocked. Imports on these objects apply one submitted batch atomically. A preview reserves nothing. Separate requests and file batches have independent transaction boundaries.

## Reproduce

The [Action test](../../runtime/bootstrap/integrationtest/project_relation_guard_action_test.go) raises the ceiling and submits a purchase in one transaction. It also covers rollback, retry and masked access to a staged parent. [Host checks](../../pkg/runtimehost/project_relation_guard_test.go) validate declarations and [project checks](../../runtime/bootstrap/integrationtest/project_entrypoints_test.go) register the same Handler with the model.

```sh
GOWORK=off go test -count=1 ./pkg/runtimehost -run '^TestCheck(ModelRelatedGuards|ProjectRejectsSetUpdatesOnGuardEndpoints)$'
GOWORK=off go test -count=1 ./runtime/bootstrap/integrationtest -run '^TestProject(RelationGuard|BusinessEntrypoints)'
GOWORK=off go test -count=50 ./runtime/bootstrap/integrationtest -run '^TestProjectRelationGuardConcurrentInsertAndDisable$'
```
