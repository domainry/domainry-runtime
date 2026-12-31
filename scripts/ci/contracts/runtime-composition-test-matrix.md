# Runtime composition checks

`scripts/ci/verify_runtime_composition.sh pr` runs with `GOWORK=off`. It verifies
the downloaded packages and checks `go mod tidy -diff`. The module graph used
by the build is recorded in `.artifacts/runtime-composition/pr/modules.txt`.
Go selects the tests under the actual build flags before each suite. Every
selected package must have at least one passing top-level test. The JSON event
logs distinguish passes, skips and failures. A filtered suite rejects skips.

| Suite | PR evidence | Additional heavy evidence |
|---|---|---|
| Host | Runtime composition, capability selection, application services, project writes, workflow decisions, business events, report export and approval notifications with a real embedded inbox and loopback HTTP acknowledgement faults. Public model and handler checks reuse the SQLite projects for approval, ledger, budget debits, ticket assignment and quote expiry. Quote tests cover concurrent cancellation and rescheduling, lease recovery, rollback, SQLite reopen and delivery through the host timer loop. Ledger tests cover account scope, reversal races, rollback and SQLite reopen | The same packages run under the race detector with external database settings |
| External project | Compile generated composition and Runtimehost for module and SaaS factory use. Check project models, handler bindings and invalid declarations | Same prerequisite |
| Project policies | Registry snapshots, policy compilation, frozen aggregate dependencies, generated codes, development data, decimal bounds, write validation, Action identity, per-operation read and mutation grants, transition filters, notification receipt scope, ledger replay budgets, signing key redaction, record timer storage, lease expiry and dispatch identity, and physical schema checks | Same prerequisite |
| Transaction | Final batch limits and rollback, tenant-scoped unique codes, Action receipts, notification relay, transaction cancellation and workflow execution persistence | Concurrent receipt claims, relay fencing and cancellation under the race detector |
| Tenant owners and recovery | SQLite checks in the selected packages | Tenant isolation across owner tables, Lifecycle persistence, real locks, failures and operations recovery |

The heavy profile requires `RUNTIME_POSTGRES_TEST_DSN` and
`RUNTIME_MYSQL_TEST_DSN`. Its external-database packages run serially because
they share schemas. The first four PR suites always clear opt-in DSNs.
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

## Outstanding evidence

The earlier selectors named tests absent from the current source. In
particular the entire cross-module integration filter could match zero
tests. Package suites now exercise the available code. They do not establish
the following release claims, which still require dedicated fixtures.

- All eleven bindings in one host, stable owner migration receipts after a
  restart, and the aggregate live capability digest. The repository's
  `config/runtime-module-set.lock.json` includes versions different from
  `go.mod` and cannot establish these claims.
- Complete identity-to-action-to-notification-to-audit and
  identity-to-action-to-workflow-to-record journeys through a deployed project.
- Live stream replay across isolated tenants and multi-owner permission
  compensation after a partial failure.

Plane runs its own published-package and Admin checks. Do not combine those
results with local Runtime evidence without matching the selected version.
