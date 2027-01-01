#!/usr/bin/env bash

set -euo pipefail
export GOWORK=off

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
profile="${1:-deterministic}"
default_evidence="${repo_root}/.artifacts/runtime-operations-reliability"
if [[ "${profile}" == sqlite-load ]]; then
  default_evidence+="/sqlite-load"
  unset RUNTIME_POSTGRES_TEST_DSN RUNTIME_MYSQL_TEST_DSN RUNTIME_REQUIRE_REAL_DIALECTS
fi
evidence_dir="${RUNTIME_OPERATIONS_EVIDENCE_DIR:-${default_evidence}}"
run_started="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
case "${profile}" in
  deterministic|race|real-dialects|sqlite-load|load|drill|ci|all) ;;
  *)
    printf 'unknown profile %q; use deterministic, race, real-dialects, sqlite-load, load, drill, ci, or all\n' "${profile}" >&2
    exit 2
    ;;
esac
mkdir -p "${evidence_dir}"
cd "${repo_root}"

# Preflight external requirements before touching previously captured evidence.
case "${profile}" in
  real-dialects|load|ci|all)
    : "${RUNTIME_POSTGRES_TEST_DSN:?RUNTIME_POSTGRES_TEST_DSN is required}"
    ;;
esac
case "${profile}" in
  real-dialects|ci|all)
    : "${RUNTIME_MYSQL_TEST_DSN:?RUNTIME_MYSQL_TEST_DSN is required}"
    ;;
esac
case "${profile}" in
  drill)
    : "${RUNTIME_POSTGRES_TEST_DSN:?RUNTIME_POSTGRES_TEST_DSN is required}"
    : "${RUNTIME_MYSQL_TEST_DSN:?RUNTIME_MYSQL_TEST_DSN is required}"
    ;;
esac
case "${profile}" in
  drill|all)
	: "${RUNTIME_DRILL_DRIVER:?RUNTIME_DRILL_DRIVER must name the executable infrastructure-owned backup/restore drill driver}"
	if [[ "${RUNTIME_DRILL_DRIVER}" != /* || ! -x "${RUNTIME_DRILL_DRIVER}" ]]; then
		printf 'RUNTIME_DRILL_DRIVER must be an absolute executable path: %q\n' "${RUNTIME_DRILL_DRIVER}" >&2
		exit 2
	fi
    ;;
esac

run_test() {
  local name="$1"
  shift
  local log="${evidence_dir}/${name}.log"
  printf '==> %s %s\n' "${phase}" "${name}"
  if [[ "${phase}" == preflight ]]; then
    python3 -B scripts/operations/reliability_checks.py preflight "$@"
    return
  fi
  python3 -B scripts/operations/reliability_checks.py execute "${log}" "$@"
}

deterministic_gate() {
  run_test correctness -count=1 -timeout=5m \
    ./runtime/domain/operations/policy ./runtime/domain/operations/projection \
    ./runtime/application/operations \
    ./runtime/infrastructure/persistence/database/operations
  run_test foundation-worker -count=1 -timeout=5m github.com/domainry/domainry-foundation/worker/...
  run_test worker-recovery -count=1 -timeout=5m \
    ./runtime/application/publicationhandoff \
    ./runtime/infrastructure/persistence/database/publicationhandoff
  run_test runtime-worker-recovery -count=1 -timeout=5m \
    -run '^(TestControlledWorkers|TestControlledInstance|TestRuntimeStopWorkers|TestRuntimeCloseStopsWorkers|TestRuntimeCloseLeavesStoreOpenWhenWorkerShutdownTimesOut|TestControlledWorker)' \
    ./runtime/bootstrap/runtime
  run_test integration-owner-workers -count=1 -timeout=5m \
    github.com/domainry/domainry-integration/internal/infrastructure/persistence/database/integration \
    -run '^TestLocalWorkersPersistProviderStateBeforeDispatchingEvent$'
  run_test protocol-observability -count=1 -timeout=5m \
    ./runtime/transport/http
  run_test operations-boundaries -count=1 -timeout=5m \
    ./runtime/application/operations \
    ./runtime/transport/http/operations \
    ./runtime/boundary
  run_test migration-recovery -count=1 -timeout=5m \
    ./runtime/infrastructure/persistence/database/migration
  run_test capacity -count=1 -timeout=5m \
    github.com/domainry/domainry-foundation/capacity \
    github.com/domainry/domainry-foundation/ratelimit
}

race_gate() {
  run_test race-foundation-worker -race -count=1 -timeout=20m github.com/domainry/domainry-foundation/worker/...
  run_test race-foundation-controls -race -count=1 -timeout=20m \
    github.com/domainry/domainry-foundation/capacity \
    github.com/domainry/domainry-foundation/ratelimit
  run_test race-core -race -count=1 -timeout=20m \
    ./runtime/application/operations \
    ./runtime/application/publicationhandoff \
    ./runtime/infrastructure/persistence/database/operations \
    ./runtime/infrastructure/persistence/database/publicationhandoff
  run_test race-publication-recovery -race -count=1 -timeout=5m \
    ./runtime/bootstrap/integrationtest/publication -run '^TestSQLitePublicationRecovery$'
  run_test race-runtime-lifecycle -race -count=1 -timeout=5m \
    -run 'TestRuntimeStopWorkers|TestControlledWorkers|TestControlledInstance' \
    ./runtime/bootstrap/runtime
}

real_dialect_gate() {
  : "${RUNTIME_POSTGRES_TEST_DSN:?RUNTIME_POSTGRES_TEST_DSN is required}"
  : "${RUNTIME_MYSQL_TEST_DSN:?RUNTIME_MYSQL_TEST_DSN is required}"
  local -x RUNTIME_REQUIRE_REAL_DIALECTS=1
  # All packages intentionally target one shared external schema. Serialize
  # packages so destructive migration/retirement contracts cannot delete a
  # fixture owned by another package while tests inside each package still
  # exercise real database concurrency.
  run_test real-dialects -p=1 -count=1 -timeout=10m \
    ./runtime/infrastructure/persistence/database \
    ./runtime/infrastructure/persistence/database/operations \
    ./runtime/infrastructure/persistence/database/dialecttest \
    ./runtime/infrastructure/persistence/database/automation \
    ./runtime/infrastructure/persistence/database/record
}

sqlite_load_gate() {
  run_test publication-queue -count=1 -timeout=2m \
    ./runtime/application/publicationhandoff \
    ./runtime/infrastructure/persistence/database/publicationhandoff \
    -run '^(TestRecoveryRefillsOnlyAfterProgressAndDoesNotSpin|TestOutboxRollsBackWhenScopeRegistrationFails|TestOutboxRecoveryRotatesTenantsAcrossFullBatches)$'
  run_test state-soak -count=1 -timeout=5m \
    github.com/domainry/domainry-foundation/capacity \
    -run '^TestBoundedFoundationStateSoakDoesNotGrow$'
  run_test publication-recovery -count=1 -timeout=5m \
    ./runtime/infrastructure/persistence/database/publicationhandoff \
    -run '^TestOutboxCrashAfterCommitIsRecoveredByReopenedWorkerProcess$'
  run_test data-exchange-recovery -count=1 -timeout=5m \
    github.com/domainry/domainry-data-exchange/module \
    -run '^(TestWorkerBatchSizeClaimsMultipleJobsPerPoll|TestExpiredLeaseResumesCanonicalArtifactFromByteCursor|TestWorkerRecoversPartialExportWithoutDuplicatingCommittedChunks)$'
  run_test long-batch -count=1 -timeout=2m \
    ./runtime/bootstrap/runtime -run '^TestDataExchangeLongBatchResumesCommittedPages$'
  RUNTIME_SQLITE_REAL_LEASE=1 run_test sqlite-publication -count=1 -timeout=8m \
    ./runtime/bootstrap/integrationtest/publication -run '^TestSQLitePublicationRecovery$'
}

load_soak_gate() {
  : "${RUNTIME_POSTGRES_TEST_DSN:?RUNTIME_POSTGRES_TEST_DSN is required}"
  sqlite_load_gate
  RUNTIME_REQUIRE_REAL_DIALECTS=1 run_test postgres-pool-soak -count=1 -timeout=10m \
    ./runtime/infrastructure/persistence/database/dialecttest \
    -run '^TestPostgresPoolSoakHasNoLeakIdleTransactionsOrRetryStorm$'
}

recovery_drill_gate() {
  if [[ "${phase}" == execute ]]; then
    "${RUNTIME_DRILL_DRIVER}" "${evidence_dir}/disaster-recovery"
  fi
  RUNTIME_REQUIRE_REAL_DIALECTS=1 run_test migration-retirement -count=1 -timeout=10m \
    ./runtime/infrastructure/persistence/database/migration \
    ./runtime/infrastructure/persistence/database/record \
    ./runtime/infrastructure/persistence/database/operations \
    -run '^(TestFreshRuntimeSchemaRecordsContentAddressedReceipt|TestPendingMigrationCreatesSQLiteBackupWhenDataExists|TestRuntimeSchemaMigrationFailureLeavesDirtyLedger|TestDatabaseRetirementWriteProtectionAndQuarantineAcrossExternalDialects)$'
  run_test lifecycle-retention -count=1 -timeout=5m \
    github.com/domainry/domainry-lifecycle/internal/infrastructure/persistence/database/lifecycle \
    ./runtime/infrastructure/persistence/database \
    ./runtime/bootstrap/runtime \
    -run '^(TestLifecycleStorePersistsOwnedAggregate|TestLifecycleModuleAloneAppliesOwnedMigrationToHostLedger|TestLifecycleModuleReopenKeepsDirectOwnedSchemaOnce|TestNotificationSystemRetentionProjectsRuntimeLifecycleWithoutSQL)$'
}

run_profile() {
  case "${profile}" in
    deterministic)
      deterministic_gate
      ;;
    race)
      race_gate
      ;;
    real-dialects)
      real_dialect_gate
      ;;
    sqlite-load)
      sqlite_load_gate
      ;;
    load)
      load_soak_gate
      ;;
    drill)
      recovery_drill_gate
      ;;
    ci)
      deterministic_gate
      race_gate
      real_dialect_gate
      ;;
    all)
      deterministic_gate
      race_gate
      real_dialect_gate
      load_soak_gate
      recovery_drill_gate
      ;;
  esac
}

# Resolve the complete profile before clearing evidence or calling a drill driver.
initial_revision="$(PYTHONPATH=scripts/operations python3 -B -c 'import json; from pathlib import Path; from reliability_checks import runtime_revision; print(json.dumps(runtime_revision(Path.cwd())))')"
export RUNTIME_OPERATIONS_INITIAL_REVISION="${initial_revision}"
phase=preflight
run_profile
rm -f "${evidence_dir}"/*.log "${evidence_dir}/gate-summary-${profile}.json" "${evidence_dir}/gate-summary.json"
case "${profile}" in
  drill|all) rm -f "${evidence_dir}"/disaster-recovery/runtime-dr-*.json ;;
esac
phase=execute
run_profile

run_completed="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
export RUNTIME_OPERATIONS_GATE_PROFILE="${profile}"
export RUNTIME_OPERATIONS_GATE_STARTED="${run_started}"
export RUNTIME_OPERATIONS_GATE_COMPLETED="${run_completed}"
export RUNTIME_OPERATIONS_GATE_EVIDENCE="${evidence_dir}"
PYTHONPATH=scripts/operations python3 -B - <<'PY'
import hashlib
import json
import os
import platform
import subprocess
from datetime import date
from pathlib import Path
from reliability_checks import check_results, recovery_drills, runtime_revision, sqlite_load

root = Path.cwd()
evidence = Path(os.environ["RUNTIME_OPERATIONS_GATE_EVIDENCE"])

def output(*command):
    return subprocess.check_output(command, cwd=root, text=True).strip()

def digest(path):
    return hashlib.sha256((root / path).read_bytes()).hexdigest()

def digest_tree(path):
    sha = hashlib.sha256()
    for item in sorted((root / path).rglob("*.go")):
        sha.update(item.relative_to(root).as_posix().encode())
        sha.update(item.read_bytes())
    return sha.hexdigest()

flaky_path = root / "scripts/operations/contracts/runtime-reliability-flaky-tests.json"
flaky = json.loads(flaky_path.read_text())
if flaky.get("version") != "runtime.reliability.flaky.v1" or not isinstance(flaky.get("entries"), list):
    raise SystemExit("invalid flaky-test registry contract")
for entry in flaky["entries"]:
    missing = [field for field in ("test", "owner", "reason", "expires_on") if not str(entry.get(field, "")).strip()]
    if missing:
        raise SystemExit(f"flaky-test registry entry is missing {missing}")
    if date.fromisoformat(entry["expires_on"]) < date.today():
        raise SystemExit(f"flaky-test registry entry expired: {entry['test']}")

initial = json.loads(os.environ["RUNTIME_OPERATIONS_INITIAL_REVISION"])
final = runtime_revision(root)
if initial != final:
    raise SystemExit(f"Runtime source changed during verification: {initial} -> {final}")
drills = recovery_drills(evidence, os.environ["RUNTIME_OPERATIONS_GATE_PROFILE"])

summary = {
    "evidence_version": "runtime.operations.reliability.v2",
    "profile": os.environ["RUNTIME_OPERATIONS_GATE_PROFILE"],
    "status": "passed",
    "started_at": os.environ["RUNTIME_OPERATIONS_GATE_STARTED"],
    "completed_at": os.environ["RUNTIME_OPERATIONS_GATE_COMPLETED"],
    "commit": initial["commit"],
    "source": {"started": initial, "completed": final},
    "runtime_version": output("git", "describe", "--always", "--dirty"),
    "dirty_worktree": bool(output("git", "status", "--porcelain")),
    "schema_identity": {"source": "rendered_ddl_by_dialect_and_capability", "checksum": None},
    "test_counts": {path.stem: check_results(path) for path in sorted(evidence.glob("*.log"))},
    "contracts": {
		"runtime_endpoint_contract_sha256": digest_tree("runtime/domain/endpoint"),
        "operations_inventory_sha256": digest("docs/architecture/runtime-operations-inventory.md"),
        "test_matrix_sha256": digest("scripts/operations/contracts/runtime-operations-reliability-test-matrix.md"),
        "config_contract_sha256": digest_tree("runtime/platform/config"),
    },
    "environment": {
        "go": output("go", "version"),
        "os": platform.platform(),
        "postgres_real": bool(os.environ.get("RUNTIME_POSTGRES_TEST_DSN")),
        "mysql_real": bool(os.environ.get("RUNTIME_MYSQL_TEST_DSN")),
    },
    "external_dependency_levels": {
        "deterministic_mock": "scripted clock, identifiers, randomness, faults, and provider outcomes",
        "sandbox": "disposable SQLite and Docker database engines",
        "real_provider": "not required by the Operations release gate",
    },
    "test_logs": sorted(path.name for path in evidence.glob("*.log")),
    "flaky_registry": str(flaky_path.relative_to(root)),
    "flaky_tests": flaky["entries"],
    "baseline_policy": "scripts/operations/contracts/runtime-operations-reliability-baseline.md",
    "recovery_drills": drills,
    "sqlite_load": sqlite_load(evidence, os.environ["RUNTIME_OPERATIONS_GATE_PROFILE"]),
}
serialized = json.dumps(summary, indent=2, sort_keys=True) + "\n"
(evidence / f"gate-summary-{summary['profile']}.json").write_text(serialized)
(evidence / "gate-summary.json").write_text(serialized)
PY

printf 'Runtime operations reliability gate passed (%s). Evidence: %s\n' "${profile}" "${evidence_dir}/gate-summary.json"
