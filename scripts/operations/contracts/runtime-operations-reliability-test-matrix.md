# Runtime Operations Reliability Test Matrix

This matrix is the release evidence contract for the Runtime Operations control
plane. A green unit test alone is not production acceptance: the `ci` profile
must pass on a clean commit with real PostgreSQL and MySQL services, and the
`drill` profile must produce validated recovery evidence through the
infrastructure-owned executable configured by `RUNTIME_DRILL_DRIVER`.

## Gate profiles

| Profile | Required environment | Evidence | Release meaning |
| --- | --- | --- | --- |
| `deterministic` | local Go toolchain and SQLite | correctness, worker recovery, HTTP route/handler contracts, Runbook, migration and bounded-capacity logs | deterministic mock and local database contract |
| `race` | race-capable Go platform | worker, metrics/capacity/cache, lifecycle, Operations and Runtime drain logs | no detected shared-memory race in the reviewed operational paths |
| `real-dialects` | real PostgreSQL and MySQL DSNs; SQLite is created locally | serialized cross-package logs; concurrent tests still run inside packages | the same idempotency, fencing, migration and tenant contracts hold on all three SQL dialects |
| `sqlite-load` | local Go toolchain, SQLite | tenant contention, long export, killed worker, real lease expiry, per-message reconciliation | local process recovery with an idempotent test receiver |
| `load` | real PostgreSQL DSN plus SQLite | `sqlite-load` and PostgreSQL pool soak | local recovery and an independent pool exercise |
| `drill` | absolute executable `RUNTIME_DRILL_DRIVER`, real PostgreSQL and MySQL DSNs | per-engine restore JSON with actual RPO/RTO plus lifecycle-retention logs | backup/restore remains infrastructure-owned while Runtime verifies migrations and restored module state |
| `ci` | release workflow PostgreSQL 16 and MySQL 8.4 services | one versioned gate summary and all logs | mandatory precondition of Runtime release artifact construction |

`RUNTIME_REQUIRE_REAL_DIALECTS=1` converts a missing external DSN from a test
skip into a failure. Real-dialect packages are serialized because they share
one schema and contain destructive migration/retirement contracts; concurrency
inside each package remains enabled.

## Reproducing the SQLite run

From Runtime run `./scripts/operations/verify_runtime_operations_reliability.sh sqlite-load`.
Plane delegates this through `make runtime-sqlite-load`. The scheduled Runtime
workflow archives `.artifacts/runtime-operations-reliability/sqlite-load/`.
Allow over five minutes. Read `gate-summary.json` and its Go JSON logs together.

* Nine concurrent producers submit 384 orders from one tenant and four from
  each of eight others. They share business keys across tenants. Each producer
  also resubmits one order with a fresh transport ID. The enqueue percentiles
  cover all 425 calls to the application service, measured in nanoseconds.
* A single-slot child worker must serve every tenant in the first nine slots.
  The parent kills only that child, after its thirteenth local receiver write
  has synced and before Runtime stores the receipt. A fresh eight-slot worker
  reopens the same SQLite file. Timings start at the kill request. Runnable
  backlog drain excludes the leased row. Recovery includes the real remaining
  lease and polling delay. Total duration includes enqueue and reconciliation.
* The independent journal implements tenant-scoped delivery deduplication.
  Expect one repeated delivery, 416 distinct effects and no missing rows,
  duplicate writes or successful foreign reads. A stale lease must fail.
  The ordinary Go and race tests advance only the recovery clock. The profile
  rejects clock-advanced evidence, missing metrics and inconsistent counts.
* The separate Data Exchange test streams 128 pages through the module, fails
  page 65 once, then verifies 16,384 ordered CSV rows and a single retry.
  The module's own expired cursor and partial chunk tests run separately.

The measurements apply to this workload on the recorded machine. External
providers, sustained production capacity, PostgreSQL/MySQL recovery and
backup restore RPO/RTO require their own runs.

## Requirement mapping

| Requirement | Primary executable evidence |
| --- | --- |
| replay, fingerprint conflict, crash/reclaim | Operations store/application tests; record idempotency crash-window tests |
| cross-owner rollback and recovery | transaction fault injection, action atomic rollback, workflow/integration worker tests |
| Tenant A/B and explicit system scope | Operations store/application scope tests and tenant owner dialect matrix |
| fencing, retry, DLQ, cancel and drain | worker testkit scenarios, owner DLQ adapters, lease release and two-instance rolling drain tests |
| three SQL dialects and two Runtime instances | `TestOperationsContractAcrossRealDialects` plus existing dialect lock/lease suites |
| migration, checksum, lock and restore | Runtime migration tests plus the infrastructure-owned `RUNTIME_DRILL_DRIVER` receipt contract |
| HTTP route/handler contracts and Runbook | HTTP and Operations boundary tests |
| load, soak, retry storm, backlog recovery | Foundation capacity/rate-limit soak, PostgreSQL pool soak, publication outbox restart, Data Exchange worker batch, expired lease and partial export recovery tests |
| rolling deployment and restart | controlled two-instance drain and bounded Runtime shutdown tests |
| telemetry, alert and audit | diagnostics/readiness, break-glass audit alert and mandatory-audit tests |

## External dependency levels

- `deterministic_mock`: scripted clocks, IDs, randomness, faults and provider
  outcomes; no network dependency.
- `sandbox`: disposable local SQLite files and Docker databases; real protocol
  and database engine, no production data or provider account.
- `real_provider`: an explicitly provisioned provider account/endpoint. These
  tests must declare their credential source and must never silently fall back
  to a mock. The Operations release gate currently requires real database
  engines but no external SaaS provider.

## Evidence governance

The gate summary records commit, dirty-worktree state, runtime/schema/config
identity, contract hashes, toolchain/OS, external dependency availability and
the exact log set. Flaky exemptions live only in
`runtime-reliability-flaky-tests.json`; every entry requires owner, reason and
expiry, and an expired entry fails the gate. An empty list means there is no
approved flaky exemption.

Failures from unrelated repository baselines are recorded separately from a
gate regression; neither category permits deleting or weakening a test. Drill
JSON is the source of actual RPO/RTO, data-count comparison and reconciliation
actions. Evidence artifacts are uploaded even when the release workflow fails.

## Evidence boundaries

Run `GOWORK=off scripts/operations/verify_runtime_operations_reliability.sh deterministic`
from the Runtime repository. The script resolves each Go test selection before
executing the profile. An empty selection, a missing exact alternative or a
package without a passing top-level test fails the gate. Each execution pairs
the selected package and test names with the top-level results. An exclusion
such as `GOFLAGS=-skip=TestSecond` can leave no event for the excluded test.
That missing result fails every profile. Filtered suites also reject explicit
skip events. The v2 summary records per-suite counts.
Repeated tests across suites count as separate executions. Counts exclude
subtests. JSON logs retain the underlying Go events.

Schema identity comes from the rendered DDL for a particular dialect and set
of capabilities. The suite has no global checksum. Its summary leaves the
checksum null. Only drill and all profiles count restore receipts. Both
require current SQLite, PostgreSQL and MySQL receipts with positive RTO,
non-negative RPO and successful reconciliation checks. A deterministic run
makes no claim about recovery times, throughput or external databases.

Plane separately runs `scripts/quality/verify_published_runtime.sh` against
its resolved package versions. That run cannot validate unpublished changes
in this repository.
