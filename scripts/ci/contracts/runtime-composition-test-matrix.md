# Runtime composition checks

`scripts/ci/verify_runtime_composition.sh pr` runs with `GOWORK=off`. It verifies
the downloaded packages and checks `go mod tidy -diff`. The module graph used
by the build is recorded in `.artifacts/runtime-composition/pr/modules.txt`.
Go selects the tests under the actual build flags before each suite. Every
selected package must have at least one passing top-level test. The JSON event
logs distinguish passes, skips and failures. A filtered suite rejects skips.

| Suite | PR evidence | Additional heavy evidence |
|---|---|---|
| Composition | Eight named tests for a full SQLite host, permission compensation, saved Agent tool results, callback replay and tenant-scoped SSE replay | The same tests run with the race detector and external DSNs cleared |
| Host | Runtime composition, capability selection, application services, project writes, workflow decisions, business events, report export and approval notifications with a real embedded inbox and loopback HTTP acknowledgement faults. Public model and handler checks reuse the SQLite projects for approval, ledger, budget debits, ticket assignment and quote expiry. Quote tests cover concurrent cancellation and rescheduling, lease recovery, rollback, SQLite reopen and delivery through the host timer loop. Ledger tests cover account scope, reversal races, rollback and SQLite reopen | The same packages run under the race detector with external database settings |
| External project | Compile module and SaaS consumers against a local Go module archive. Exercise authenticated procurement requests, SQLite reopen, shutdown failures, project models and handler bindings | Same prerequisite |
| Procurement and trade examples | Check both project models, purchase policies, trade handlers and offline data ownership. Exercise draft edits, rule history, quote ownership, contract scope and authorized participant names through the project and its domain, HTTP and Runtime bindings. Reopen SQLite and verify replay headers and row counts. Reject a changed amount under the same key. Build both frontend archives and verify their files, digests and script order. The [named cases](../verify_runtime_composition.sh#L61) must all run. The Go results are in `trade-examples.log`. The browser and independent business review run separately. | Same prerequisite |
| Project policies | Registry snapshots, policy compilation, frozen aggregate dependencies, generated codes, development data, decimal bounds, write validation, Action identity, per-operation read and mutation grants, transition filters, notification receipt scope, ledger replay budgets, signing key redaction, record timer storage, lease expiry and dispatch identity, and physical schema checks | Same prerequisite |
| Transaction | Final batch limits and rollback, tenant-scoped unique codes, Action receipts, notification relay, transaction cancellation and workflow execution persistence | Concurrent receipt claims, relay fencing and cancellation under the race detector |
| SQLite writers | Reserve the Lifecycle writer before the policy read. Check cancelled claims, fencing, tenant rotation, refill and process recovery for 416 messages in `sqlite-writers.log`. The default run advances the worker clock for the interrupted lease and keeps the 25-second backlog deadline. | Repeat under the race detector in `race-sqlite-writers.log` |
| Tenant owners and recovery | SQLite checks in the selected packages | Tenant isolation across owner tables, Lifecycle persistence, real locks, failures and operations recovery |

The heavy profile requires `RUNTIME_POSTGRES_TEST_DSN` and
`RUNTIME_MYSQL_TEST_DSN`. Its external-database packages run serially because
they share schemas. All local suites clear the external database DSNs.
Real-engine tests skipped in those suites supply no external-database evidence.
Use the Operations gate separately for deterministic recovery, load and
infrastructure-owned restore drills.

## Public project capability evidence

`TestProjectCapabilityAudit` in `runtime/bootstrap/integrationtest` checks R01–R31
and a separate budget debit with `runtimehost.CheckModel` and
`runtimehost.CheckProject`. Each pair has a valid control and a rejected
input. JSON failures must be caught by both checks. Registration failures
must pass the model check and fail at the expected project diagnostic.
The five intentionally closed cases use ordinary controls. Their tests
prove rejection of the requested raw input only.

The CI script creates `authoring.json` from the public checks and matches the
actual package and test names against the same run's host and policy logs.
Missing, skipped or failed evidence blocks the final `project-capabilities.json`.
This also checks the physical SQLite index, the failing transition and
concurrent approval, guarded parent changes, ledger rollback and competing
postings or reversals, and the competing budget debits. The workflow keeps
the verified report for PRs, main, scheduled runs and `v*` tags. Tag runs
record the source commit and module version and run the PR suite.

The Plane release check reads a reviewed copy as data, reconstructs only
public registration descriptors, and tests them with the package selected
by Plane. It does not execute business handlers. Use the original Runtime
tests for execution evidence. A source checkout is not required by a
generated business project.

## Project entry points

`project-entrypoints.json` records 18 required passes under `consumer_tests`.
Four check the public `recordop` package. The external suite checks three
independent Go consumers, two development HTTP tests and nine configuration
rejections. Each consumer downloads a content-versioned Runtime archive from
a temporary file proxy. The test compares its checksum to the archive, checks
the version Go selected and rejects a replacement. The synthetic version
identifies a local build. Plane checks its published dependency separately.

The [procurement consumer](../../../pkg/runtimehost/testdata/consumer/purchase_test.go)
authenticates through the public handler without binding a socket. It reopens
one SQLite database, replays creation and amendment, rejects a stale write and
reads back one order with two lines. A separate consumer test declares a
first-revision condition on the edit Handler, replays the successful edit and
checks that a new edit is refused without changing the order. The default
project has no such condition. The suite also injects a Lifecycle close error.
Normal completion, callback failure and route mount failure must each close
the binding once and return the close error alongside any earlier failure.

The [input tests](../../../runtime/bootstrap/integrationtest/project_action_payload_test.go)
check project declarations, error locations and rejection before Handler
effects. The separate HTTP consumer submits four undeclared fields one at a
time, then retries a valid edit on the same key. Workflow bindings, automation,
Agent discovery and execution share the selected concurrency input. Batch
tests cover missing, conflicting and unrelated per-record versions.

The [record guard tests](../../../runtime/bootstrap/integrationtest/project_action_guard_test.go)
check invalid declarations, concurrent requests, current scope on receipt
reads and a verified grant bound to the declared maker field. The policy
suite covers missing fields, precise comparisons and project-local dates.
The approval provider is a fixture. Grant persistence uses SQLite.

The host suite runs `runtime/bootstrap/transport` alongside the integration
tests. `project-entrypoints.json` requires a passing event for each of the
48 expense checks, the competition and restore cases, the three constrained
import variants, the parent tests, the structured preview and procurement
adapter checks. Three registration cases bind the invocation to the declared
object, reject an effect-only object and reject a record action on a schedule.
The supplier project checks R20–R22 through four adapters, eight service and
storage tests, and a failed Action replay after the blocking order closes.
Three additional checks cover the failure receipt, Agent adapter and tool
gateway. A rejected commit cannot return proposed business data or mark
the tool invocation as executed.
The `transaction_tests` section requires 13 ledger tests (R27), 14 ordered
claim tests (R28) and 15 record timer tests (R30). These
include checks for revoked access to receipts, concurrent writes, rollback
and the real host timer worker. The report is separate from the versioned
authoring matrix. Some tests are shared, so the counts are not additive.

The R12 `aggregate_tests` section binds 15 host tests, three project policy
tests and six transaction tests to their own suite logs. Two open purchases
can consume the full supplier budget. A third zero-value order must still
obey the count limit. HTTP and Agent compete for the same budget, and
hidden orders count against a manager's proposed reduction. A failed
import must replay the original rule for the same payload and reject a
different payload under that key. The database tests cover final-state
checks, tenant isolation, approval rollback and write reservation.

The R04/R05 `supplier_lifecycle_tests` section checks 25 host results,
13 public project checks, three service results and a transaction check.
Retirement requires permission to clear each affected contact. Restoration
uses the scope of the declared Action and must not grant general edit access.
The owner
test allows an actor to read both suppliers but restore only their own.
The scheduler rejects both record operations without a bound target.

The R06 `localized_tests` section checks 12 host results, 11 public model
cases, the HTTP locale parser and five persistence tests. The SQLite HTTP
test reuses a replayed version in the next conditional write. The four Action
adapters reject oversized translations and replay a single localized product.

The R07 `file_tests` section checks four host results, 17 public model
results and 16 policy checks. A real upload, scan and soft deletion exercise
ordinary downloads and Agent attachment reads. Action tests reject opening a
file or issuing a new ticket after deletion or a staged unlink. A previously
issued ticket retains its own short expiry and exact binding.

The R08/R09 `choice_tests` section binds 23 host checks, 16 public model
checks and five policy checks. HTTP, Agent, Workflow and Scheduler submit
the same ticket with static and dictionary-backed choices. A retired code
must survive restoration and successful replay, but cannot be selected
again after removal. CSV and structured chunk tests cover malformed arrays,
late dictionary retirement, duplicate isolation and permission revocation.

R03 `index_tests` checks six public model results and six schema results.
The installed SQLite schema must reconcile single and compound indexes.
The compound index must include tenant scope and serve the filtered query.
There is no separate record operation for declaring an index.

R11/R23 `booking_tests` requires 15 host, 17 public model, one schema and
three transaction results. The same booking Action runs through HTTP, Agent,
Workflow and Scheduler. Missing or unreadable references, an overlapping
millisecond, replay after release and restoration into an occupied slot are
checked against persisted records. Import accepts adjacent slots and rejects
a second invalid reference without leaving the first row behind.

R17/R19 `approval_tests` requires seven host, ten public project and one
policy result. Quote approval rejects changing the amount during or after
approval, but permits subsequent notes. Replaying approval must preserve the
new note. The scheduler rejects these record operations. The purchase Action
also checks rollback of an approval log and competing decisions.

The six paths are the authenticated records HTTP handler, Action service,
Agent tool adapter, Scheduler target executor, manual Workflow graph and CSV
import. The first five stage a journal row before the expense mutation.
Rejection must leave neither row. Replay must retain the original generated
number and actor without invoking the handler again. CSV bypasses the handler.
It checks preview diagnostics, batch rollback and replay via the import
service. Identity and SQLite run in process. These checks do not exercise a
network gateway, an external agent or a running scheduler daemon.

Each transaction group also checks the HTTP handler, Agent adapter, manual
Workflow node and Scheduler dispatch. The collection project publishes
`invoice.take` and `invoice.reconcile` as scheduled object operations.
Posting to a particular invoice and setting a deadline on a quote require a
record. Tests inject these two invalid targets below registration to verify
that runtime dispatch still rejects them. The timer worker must hold a lease
to execute the expiry action.

The scope tests distinguish an invalid owner policy without a predicate
from a valid owner policy that filters out every invoice. The latter
cannot reveal a prior claim or payment. A fresh claim returns an empty
queue and leaves assignments unchanged.

### Record retention

`record_retention` in the entry point report binds R25 to the Lifecycle
version and module sum observed during composition. Both outcomes require
the model selection, installation, storage and scheduler refusal tests.
The host and transport suites must agree on one outcome.

- `missing_port` records 11 checks. The selected owner cannot enforce
  retention. Startup refuses the project and an unbound store cannot delete
  the protected contract. This result cannot certify a working hold.
- `transactional_owner` records 14 checks. The host must reopen the same
  SQLite database with a live hold. HTTP DELETE, the HTTP retire action,
  Agent and Workflow must reject held requests, preserve that rejection on
  replay after release, and authorize the fresh request exactly once.

Use the [strict candidate check](../../../docs/usage/project-record-retention.md#verify-the-selected-packages)
to require the transactional owner. The regular PR gate still checks the
selected versions against the module lock.

## Embedded composition

The exact selector in [the CI script](../verify_runtime_composition.sh) must
find every named test. The runner checks the actual top-level results against
each package and test reported by `go test -list`. A test excluded by `-skip`
can disappear without a skip event. A subtest or a pass in a different package
does not satisfy that requirement. The workflow retains the Go JSON events in
`composition.log` and `sqlite-writers.log` and the observed module contract
in `module-set.json`. The heavy job also retains `race-composition.log` and
`race-sqlite-writers.log`.

- [The test host](../../../runtime/bootstrap/runtime/full_composition_test.go)
  opens the published Identity, Audit, Metadata, Lifecycle, Agent, Integration,
  Data Exchange, Notification, Scheduler, Monitoring and Report implementations
  through the Runtime startup path. The project declares a file field so
  Lifecycle is selected. An offline model advertises tool support and fails on
  any inference request. No external provider, listener or Knowledge binding
  is required.
- [The contract check](../../../runtime/bootstrap/runtime/module_contract_test.go)
  reads the actual bindings and the test package dependency graph from
  `go list -mod=readonly -deps -test -json=Module .`. Go 1.26 can omit
  all dependency records in a test binary. When records are present, every
  required implementation and SDK must also match the binary's version
  and checksum. Missing pins and replacements fail the check. Each digest
  covers a module descriptor with sorted capabilities,
  HTTP adapters, routes and persistence ownership. The aggregate digest covers
  the sorted pins including those digests. Ten owners must have clean entries
  in the host migration ledger. Monitoring has no schema. The first host,
  Identity binding and database close before the same file is reopened. Both
  observations must have identical digests and identical ordered receipt IDs,
  timestamps, paths and checksums.
- [The permission test](../../../runtime/bootstrap/runtime/permission_compensation_test.go)
  changes Audit, Data Exchange and Report through embedded Identity. It checks
  cancellation before the third write, an invalid receipt after that write
  and an identical snapshot already applied by another publisher. The fixture
  reads actual hashes before and after compensation and checks reverse order.
  The retry test creates a real SQLite writer conflict and feeds that driver
  error through the SDK wrapper. Only a typed SQLITE_BUSY can retry the same
  snapshot with its original expected hash, for at most five attempts. A
  message that merely contains the same text must fail immediately.
- [Agent result reuse](../../../runtime/application/agenthost/conversation_source_policy.go)
  requires a current principal, the selected tool contract and the owner's
  result authorization. Tests cover revoked access, invalid batches and mixed
  tenants. No model quality claim follows from these checks.
- [HTTP replay](../../../runtime/transport/http/http_tenant_event_replay_test.go)
  runs the SSE handler with test principals. It verifies replay within each
  tenant, no duplicate tail and resync for a foreign cursor or a new in-memory
  backplane. Refresh signals are ephemeral. The separate
  [Integration tests](../../../runtime/bootstrap/runtime/project_integration_callback_test.go)
  exercise durable Action and Workflow replay after reopening SQLite at the
  authenticated trigger boundary.

To review a package upgrade, run the following from Runtime. A lock mismatch
fails the test after writing the candidate. Review package changes and
capability differences before updating the checked-in lock. CI never rewrites
the expected file.

```sh
mkdir -p .artifacts/runtime-composition
GOWORK=off RUNTIME_OBSERVED_MODULE_SET="$PWD/.artifacts/runtime-composition/candidate.json" \
  go test -mod=readonly -count=1 ./runtime/bootstrap/runtime -run '^TestFullModuleComposition$'
diff -u config/runtime-module-set.lock.json .artifacts/runtime-composition/candidate.json
```

## Outstanding evidence

A local reopen does not prove crash recovery, external database recovery,
sustained capacity, or end-to-end delivery through deployed Identity,
Workflow, Notification and Audit services. Plane runs its own published-package
and Admin checks. Match the selected version before combining evidence.
