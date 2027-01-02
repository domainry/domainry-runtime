# Post and verify a wallet ledger

The ledger API was introduced in the working tree at `runtimeext-v72` and is included in the current `runtimeext-v77` contract. Plane versions checked against Runtime `v0.1.385` through `v0.1.390` use an older contract and lack the public ledger API. Check your selected module with `GOWORK=off go list -m github.com/domainry/domainry-runtime`. Use a published module containing the new contract before adopting this guide in a generated project.

## Define the account and journal

The model below comes from the SQLite integration tests. It declares storage only. Register [business handlers](business-operations.md) and assign Action permissions and data scopes separately. The empty role permissions do not grant wallet operations.

```json
{
  "schema_version": "1",
  "project": {
    "key": "payments",
    "name": "Payments",
    "time_zone": "UTC",
    "initial_tenant_administrator_role": "admin"
  },
  "objects": {
    "wallet": {
      "name": "Wallet",
      "fields": {
        "name": "text!",
        "note": "text"
      }
    },
    "journal": {
      "name": "Journal",
      "fields": {
        "amount": "currency!"
      },
      "capabilities": {},
      "lifecycle_policy": {
        "mode": "append_only"
      },
      "ledger_policy": {
        "account_object": "wallet",
        "integrity": "sha256_chain",
        "signature": "hmac_sha256"
      },
      "field_policies": {
        "amount": {
          "numeric": {
            "precision": 21,
            "scale": 2,
            "currency_code": "CNY"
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

- Keep the account readable. Explicitly disable ordinary journal operations with `"capabilities": {}`. The journal accepts only the required currency amount and its precision policy. Runtime supplies the other columns, sequence and evidence. Do not attach ordinary record policies, relations, report sources or public resources to a journal.
- If the project defaults subject erasure to delete or anonymize, explicitly declare `currency!;lifecycle_erase=retain` for the journal amount. A monetary entry cannot be a subject identity.
- With `hmac_sha256`, the operator supplies at least 32 bytes through `RUNTIME_LEDGER_SIGNING_KEY` or its `_FILE` setting. Project files cannot set the secret. Keep the same key for verification on restart. The explicit `none` option omits signatures and retains the digest chain. There is no key rotation flow here.
- Run `runtimehost.CheckModel` and `runtimehost.CheckProject` before initialization. A signed project also checks the key on startup. Only a ledger project needs the stream head table.

## Register the minimum grant for each Action

Every handler below targets `wallet`. Put the grant in `HandlerDescriptor.ObjectCapabilities` on object `journal`. Use separate roles for posting, reversal and full reconciliation.

| Action | Handler kind | Operation constant in runtimeext | Call |
|---|---|---|---|
| wallet.post | HandlerKindRecordOperation | ObjectCapabilityLedgerPost | StageLedgerEntry |
| wallet.reverse | HandlerKindRecordOperation | ObjectCapabilityLedgerReverse | StageLedgerReversal |
| wallet.balance | HandlerKindRecordOperation | ObjectCapabilityLedgerBalance | ReadLedgerBalance |
| wallet.replay | HandlerKindObjectOperation | ObjectCapabilityLedgerReplay | ReplayLedger |

The caller needs the Action permission and its data scope. Record operations require read access to the current wallet. Runtime locks and checks that wallet and supplies its ID and the authenticated actor. Full replay requires unrestricted scope on the replay Action. Cached Action results are subject to fresh permission and scope checks.

## Post a verified payment

Use this descriptor and helper in a wallet handler registered in `ProjectExtensions.BusinessHandlers`. Supply the verified payment ID, decimal text and business timestamp from project logic. The example needs only the post grant. Declare any additional record mutations separately.

```go
func paymentDescriptor() runtimeext.HandlerDescriptor {
	return runtimeext.HandlerDescriptor{
		ActionKey: "wallet.post", ObjectKey: "wallet",
		Kind: runtimeext.HandlerKindRecordOperation, HandlerRevision: "1",
		InputType: "example.com/wallet.Request", OutputType: "example.com/wallet.Response",
		ObjectCapabilities: []runtimeext.ActionObjectCapability{{
			ObjectKey:  "journal",
			Operations: []string{runtimeext.ObjectCapabilityLedgerPost},
		}},
	}
}

func postPayment(ctx context.Context, execution runtimeext.ActionExecution,
	paymentID, amount string, businessAt time.Time,
) (runtimeext.LedgerReceipt, error) {
	return runtimeext.StageLedgerEntry(ctx, execution, runtimeext.LedgerEntryRequest{
		LedgerKey: "journal", SourceReference: paymentID, BusinessKey: "principal",
		EntryKind: "payment", Direction: "increase", BalanceBucket: "cash",
		Amount: amount, Currency: "CNY", RuleVersion: "payment-v1", BusinessAt: businessAt,
	})
}
```

Import `context`, `time` and `github.com/domainry/domainry-runtime/pkg/runtimeext`. Use a positive decimal such as `"17.20"` and select `increase` or `decrease`. A value requiring rounding, an exponent, a negative amount or a currency that conflicts with this model fails. The project determines when to post, which source is authentic and whether the business permits a debit.

The working tree checks the resulting balance before appending each line, including reversals. The same precision and scale apply to the running balance of each account, currency and bucket. For example, with precision 3 and scale 2, adding `0.01` to `9.99` returns HTTP 409 (`backend.ledger.balance_invalid`) and rolls back the entire Action. A retry of an already committed line returns its original receipt without adding the amount again. Negative balances are representable. The project decides when to refuse a debit.

Runtime stores the exact `balance_after` with each immutable entry. Replay independently recalculates balances from the movements and checks them against these values. The [external module test](../../pkg/runtimehost/testdata/consumer/ledger_test.go) uses public HTTP routes and reopens the same SQLite file. Run it with `GOWORK=off go test -count=1 -run '^TestDevelopmentHTTPExternalProject$' ./pkg/runtimehost`.

1. Use the Action idempotency key for a transport retry. A staged `EntryID` becomes durable only when the Action commits. Propagate errors. A posting failure prevents commit even if the handler ignores it.
2. Keep `SourceReference` and `BusinessKey` stable across retries. Together they identify one line per tenant, application and journal. Different lines from one payment need distinct business keys. Runtime compares the account, actor, amount, currency, direction, bucket, kind, reversal reference, rule version and business time at millisecond precision.
3. With a fresh Action key, an identical committed line returns the original ID and `Replayed == true`. Return that ID immediately. Mixing a replay of an already committed line with new mutations fails. Conflicting facts return `backend.ledger.source_conflict`.
4. For a full reversal, pass a new source and business key, `OriginalEntryID`, `LedgerKey`, `RuleVersion` and `BusinessAt` in `LedgerReversalRequest`. Runtime derives the opposite direction and original amount, currency and bucket. Only one full reversal of an original entry in the same wallet is allowed.

## Read and reconcile

Use a separate Action after commit. Pass `runtimeext.LedgerReadRequest{LedgerKey: "journal"}` for the latest balance or set `AsOf` to an inclusive posting-time cutoff. A new read needs a fresh Action key. The stored `BusinessAt` timestamp is independent of the posting order.

Each tenant, application and journal has one stream. All writers serialize on its head. Verification reads 256 entries per page and checks the entire chain through that head, including rows outside the selected wallet or cutoff. A broken chain fails the read. Account reads return only that wallet's balances by currency and bucket. Full replay also returns the selected entry count and last selected hash.

Above 10,000 stream entries a synchronous request returns `backend.ledger.scheduled_replay_required` with no partial result. Configure a Scheduler business Action for the full replay with its own permitted identity. Only a Scheduler invocation of the full replay qualifies. Runtime does not automatically enqueue it. The large replay test uses a simulated journal cursor. The SQLite project test crosses a real page boundary with 257 lines. These tests do not measure deployment throughput or run an external scheduler.

## Verify in the Runtime repository

```sh
export GOWORK=off
go test -count=1 -run '^Test(CheckProjectLedger|ProjectLedger|RecordLedger|LedgerScheduledReplay|Gym.*Ledger)' ./pkg/runtimehost ./runtime/bootstrap/runtime ./runtime/domain/record/service ./runtime/bootstrap/integrationtest
go test -count=25 -timeout=4m -run '^TestProjectLedgerConcurrent' ./runtime/bootstrap/integrationtest
```

See [the registered handlers](../../runtime/bootstrap/integrationtest/project_ledger_test.go) and [rollback, access and corruption cases](../../runtime/bootstrap/integrationtest/project_ledger_guards_test.go). Tests invoke the Action service with a test principal. They cover local SQLite persistence and reopening the database. HTTP authentication, external databases and live Scheduler delivery need separate deployment tests.
